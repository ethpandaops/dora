package rpc

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/clients/consensus/rpc/eventstream"
)

const (
	StreamBlockEvent               uint16 = 0x01
	StreamHeadEvent                uint16 = 0x02
	StreamFinalizedEvent           uint16 = 0x04
	StreamExecutionPayloadEvent    uint16 = 0x08
	StreamExecutionPayloadBidEvent uint16 = 0x10
	StreamInclusionListEvent       uint16 = 0x20
	StreamFastConfirmationEvent    uint16 = 0x40
	StreamExecutionProofEvent      uint16 = 0x80
	StreamSingleAttestationEvent   uint16 = 0x100
)

type BeaconStreamEvent struct {
	Event uint16
	Data  interface{}
}

// FastConfirmationEvent is the payload of the fast_confirmation event stream topic.
// Slot/Block identify the most recent fast confirmed (safe) block, CurrentSlot is the
// wall-clock slot at which the fast confirmation rule was executed (optional, added
// by ethereum/beacon-APIs#616).
type FastConfirmationEvent struct {
	Slot        phase0.Slot
	Block       phase0.Root
	CurrentSlot phase0.Slot
}

func (e *FastConfirmationEvent) UnmarshalJSON(input []byte) error {
	var data struct {
		Slot        string `json:"slot"`
		Block       string `json:"block"`
		CurrentSlot string `json:"current_slot"`
	}

	if err := json.Unmarshal(input, &data); err != nil {
		return err
	}

	slot, err := strconv.ParseUint(data.Slot, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid value for slot: %w", err)
	}

	e.Slot = phase0.Slot(slot)

	block, err := hex.DecodeString(strings.TrimPrefix(data.Block, "0x"))
	if err != nil {
		return fmt.Errorf("invalid value for block: %w", err)
	}

	if len(block) != len(e.Block) {
		return fmt.Errorf("incorrect length %d for block", len(block))
	}

	copy(e.Block[:], block)

	if data.CurrentSlot != "" {
		currentSlot, err := strconv.ParseUint(data.CurrentSlot, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid value for current_slot: %w", err)
		}

		e.CurrentSlot = phase0.Slot(currentSlot)
	}

	return nil
}

type SingleAttestationEvent struct {
	Slot            phase0.Slot
	AttesterIndex   phase0.ValidatorIndex
	BeaconBlockRoot phase0.Root
	Seen            time.Time
}

func (e *SingleAttestationEvent) UnmarshalJSON(input []byte) error {
	var data struct {
		AttesterIndex string `json:"attester_index"`
		Data          struct {
			Slot            string `json:"slot"`
			BeaconBlockRoot string `json:"beacon_block_root"`
		} `json:"data"`
	}

	if err := json.Unmarshal(input, &data); err != nil {
		return err
	}

	attester, err := strconv.ParseUint(data.AttesterIndex, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid value for attester_index: %w", err)
	}

	e.AttesterIndex = phase0.ValidatorIndex(attester)

	slot, err := strconv.ParseUint(data.Data.Slot, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid value for slot: %w", err)
	}

	e.Slot = phase0.Slot(slot)

	root, err := hex.DecodeString(strings.TrimPrefix(data.Data.BeaconBlockRoot, "0x"))
	if err != nil {
		return fmt.Errorf("invalid value for beacon_block_root: %w", err)
	}

	if len(root) != len(e.BeaconBlockRoot) {
		return fmt.Errorf("incorrect length %d for beacon_block_root", len(root))
	}

	copy(e.BeaconBlockRoot[:], root)

	return nil
}

type BeaconStreamStatus struct {
	Ready bool
	Error error
}

type BeaconStream struct {
	ctx              context.Context
	ctxCancel        context.CancelFunc
	logger           logrus.FieldLogger
	running          bool
	events           uint16
	client           *BeaconClient
	ReadyChan        chan *BeaconStreamStatus
	EventChan        chan *BeaconStreamEvent
	lastHeadSeen     time.Time
	ancillaryLock    sync.Mutex
	ancillaryStarted uint16
}

func (bc *BeaconClient) NewBlockStream(ctx context.Context, logger logrus.FieldLogger, events uint16) *BeaconStream {
	streamCtx, ctxCancel := context.WithCancel(ctx)

	blockStream := BeaconStream{
		ctx:       streamCtx,
		ctxCancel: ctxCancel,
		logger:    logger,
		running:   true,
		events:    events,
		client:    bc,
		ReadyChan: make(chan *BeaconStreamStatus, 10),
		EventChan: make(chan *BeaconStreamEvent, 10),
	}
	go blockStream.startStream()

	return &blockStream
}

func (bs *BeaconStream) Close() {
	bs.ctxCancel()
}

func (bs *BeaconStream) startStream() {
	defer func() {
		bs.running = false
	}()

	basicEvents := bs.events & (StreamBlockEvent | StreamHeadEvent | StreamFinalizedEvent)
	basicStream := bs.subscribeStream(bs.client.endpoint, basicEvents, false)
	if basicStream == nil {
		return
	}
	defer basicStream.Close()

	bs.ensureAncillaryStreams(bs.events)

	for {
		select {
		case <-bs.ctx.Done():
			return
		case evt := <-basicStream.Events:
			switch evt.Event() {
			case "block":
				bs.processBlockEvent(evt)
			case "head":
				bs.processHeadEvent(evt)
			case "finalized_checkpoint":
				bs.processFinalizedEvent(evt)
			}
		case <-basicStream.Ready:
			bs.ReadyChan <- &BeaconStreamStatus{
				Ready: true,
			}
		case err := <-basicStream.Errors:
			bs.handleStreamError(basicStream, err)
		}
	}
}

// UpdateEvents opens SSE requests for any new event bits without restarting
// already-running streams. Additive only.
func (bs *BeaconStream) UpdateEvents(events uint16) {
	bs.ancillaryLock.Lock()
	bs.events |= events
	bs.ancillaryLock.Unlock()

	bs.ensureAncillaryStreams(events)
}

func (bs *BeaconStream) ensureAncillaryStreams(events uint16) {
	gloasEvents := events & (StreamExecutionPayloadEvent | StreamExecutionPayloadBidEvent)
	bs.startAncillaryStream(gloasEvents)

	hezeEvents := events & StreamInclusionListEvent
	bs.startAncillaryStream(hezeEvents)

	// fast confirmation is an optional node feature (not fork gated), so it gets its
	// own stream that silently gives up if the node rejects the topic
	fastConfirmationEvents := events & StreamFastConfirmationEvent
	bs.startAncillaryStream(fastConfirmationEvents)

	// the execution_proof topic is only known to nodes that collect EIP-8025 proofs,
	// so it gets its own stream as well
	proofEvents := events & StreamExecutionProofEvent
	bs.startAncillaryStream(proofEvents)

	attestationEvents := events & StreamSingleAttestationEvent
	bs.startAncillaryStream(attestationEvents)
}

func (bs *BeaconStream) startAncillaryStream(events uint16) {
	if events == 0 {
		return
	}

	bs.ancillaryLock.Lock()
	if bs.ancillaryStarted&events == events {
		bs.ancillaryLock.Unlock()
		return
	}
	bs.ancillaryStarted |= events
	bs.ancillaryLock.Unlock()

	go bs.runAncillaryStream(events)
}

func (bs *BeaconStream) runAncillaryStream(events uint16) {
	// streams carrying only optional topics give up when the node rejects the topic
	optional := events&^(StreamFastConfirmationEvent|StreamExecutionProofEvent|StreamSingleAttestationEvent) == 0

	stream := bs.subscribeStream(bs.client.endpoint, events, optional)
	if stream == nil {
		return
	}
	defer stream.Close()

	for {
		select {
		case <-bs.ctx.Done():
			return
		case evt := <-stream.Events:
			switch evt.Event() {
			case "execution_payload_available":
				bs.processExecutionPayloadAvailableEvent(evt)
			case "execution_payload_bid":
				bs.processExecutionPayloadBidEvent(evt)
			case "inclusion_list":
				bs.processInclusionListEvent(evt)
			case "fast_confirmation":
				bs.processFastConfirmationEvent(evt)
			case "execution_proof":
				bs.processExecutionProofEvent(evt)
			case "single_attestation":
				bs.processSingleAttestationEvent(evt)
			}
		case <-stream.Ready:
		case err := <-stream.Errors:
			if optional && isUnsupportedTopicError(err) {
				bs.logger.Debugf("optional beacon event stream not supported by node (events: 0x%x): %v", events, err)
				return
			}

			time.Sleep(10 * time.Millisecond)
			stream.RetryNow()
		}
	}
}

// isUnsupportedTopicError checks if the given stream error indicates that the node
// rejected the event subscription (4xx response, eg. unsupported topics).
func isUnsupportedTopicError(err error) bool {
	var subErr eventstream.SubscriptionError
	if errors.As(err, &subErr) {
		return subErr.Code >= 400 && subErr.Code < 500
	}

	return false
}

// handleStreamError handles stream errors and forwards them to the ReadyChan.
func (bs *BeaconStream) handleStreamError(stream *eventstream.Stream, err error) {
	if strings.Contains(err.Error(), "INTERNAL_ERROR; received from peer") {
		// this seems to be a go bug, silently reconnect to the stream
		time.Sleep(10 * time.Millisecond)
		stream.RetryNow()
	} else {
		bs.logger.Warnf("beacon block stream error: %v", err)
	}

	select {
	case bs.ReadyChan <- &BeaconStreamStatus{
		Ready: false,
		Error: err,
	}:
	case <-bs.ctx.Done():
	}
}

func (bs *BeaconStream) subscribeStream(endpoint string, events uint16, optional bool) *eventstream.Stream {
	var topics strings.Builder

	topicsCount := 0

	if events&StreamBlockEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "block")

		topicsCount++
	}

	if events&StreamHeadEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "head")

		topicsCount++
	}

	if events&StreamFinalizedEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "finalized_checkpoint")

		topicsCount++
	}

	if events&StreamExecutionPayloadEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "execution_payload_available")

		topicsCount++
	}

	if events&StreamExecutionPayloadBidEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "execution_payload_bid")

		topicsCount++
	}

	if events&StreamInclusionListEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "inclusion_list")

		topicsCount++
	}

	if events&StreamFastConfirmationEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "fast_confirmation")

		topicsCount++
	}

	if events&StreamExecutionProofEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "execution_proof")

		topicsCount++
	}

	if events&StreamSingleAttestationEvent > 0 {
		if topicsCount > 0 {
			fmt.Fprintf(&topics, ",")
		}

		fmt.Fprintf(&topics, "single_attestation")

		topicsCount++
	}

	if topicsCount == 0 {
		return nil
	}

	for {
		var stream *eventstream.Stream

		streamURL := fmt.Sprintf("%s/eth/v1/events?topics=%v", endpoint, topics.String())
		req, err := http.NewRequestWithContext(bs.ctx, "GET", streamURL, http.NoBody)

		if err == nil {
			for headerKey, headerVal := range bs.client.headers {
				req.Header.Set(headerKey, headerVal)
			}

			stream, err = eventstream.SubscribeWithRequest("", req)
		}

		if err != nil {
			if optional && isUnsupportedTopicError(err) {
				bs.logger.Debugf("optional beacon event stream %v not supported by node: %v", getRedactedURL(streamURL), err)
				return nil
			}

			bs.logger.Warnf("Error while subscribing beacon event stream %v: %v", getRedactedURL(streamURL), err)
			select {
			case <-bs.ctx.Done():
				return nil
			case <-time.After(10 * time.Second):
			}
		} else {
			return stream
		}
	}
}

func (bs *BeaconStream) processBlockEvent(evt eventstream.StreamEvent) {
	var parsed v1.BlockEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)

	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode block event: %v", err)
		return
	}
	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamBlockEvent,
		Data:  &parsed,
	}
}

func (bs *BeaconStream) processHeadEvent(evt eventstream.StreamEvent) {
	var parsed v1.HeadEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode head event: %v", err)
		return
	}

	bs.lastHeadSeen = time.Now()
	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamHeadEvent,
		Data:  &parsed,
	}
}

func (bs *BeaconStream) processFinalizedEvent(evt eventstream.StreamEvent) {
	var parsed v1.FinalizedCheckpointEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode finalized_checkpoint event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamFinalizedEvent,
		Data:  &parsed,
	}
}

func (bs *BeaconStream) processExecutionPayloadAvailableEvent(evt eventstream.StreamEvent) {
	var parsed v1.ExecutionPayloadAvailableEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode execution_payload event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamExecutionPayloadEvent,
		Data:  &parsed,
	}
}

// parseExecutionPayloadBidEvent decodes an execution_payload_bid stream event, with or
// without the versioned envelope.
func parseExecutionPayloadBidEvent(data []byte) (*all.SignedExecutionPayloadBid, error) {
	parsed := &all.SignedExecutionPayloadBid{}

	versioned := &spec.VersionedSignedExecutionPayloadBid{}
	if err := json.Unmarshal(data, versioned); err == nil {
		if err := parsed.FromVersioned(versioned); err == nil {
			return parsed, nil
		}
	}

	// envelope without a usable version: read the bid as a Gloas one
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &envelope); err == nil && len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		data = envelope.Data
	}

	bid := &gloas.SignedExecutionPayloadBid{}
	if err := json.Unmarshal(data, bid); err != nil {
		return nil, err
	}

	if err := parsed.FromView(bid); err != nil {
		return nil, err
	}

	return parsed, nil
}

func (bs *BeaconStream) processExecutionPayloadBidEvent(evt eventstream.StreamEvent) {
	parsed, err := parseExecutionPayloadBidEvent([]byte(evt.Data()))
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode execution_payload_bid event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamExecutionPayloadBidEvent,
		Data:  parsed,
	}
}

func (bs *BeaconStream) processFastConfirmationEvent(evt eventstream.StreamEvent) {
	var parsed FastConfirmationEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode fast_confirmation event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamFastConfirmationEvent,
		Data:  &parsed,
	}
}

func (bs *BeaconStream) processInclusionListEvent(evt eventstream.StreamEvent) {
	var parsed v1.InclusionListEvent

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode inclusion_list event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamInclusionListEvent,
		Data:  &parsed,
	}
}

func (bs *BeaconStream) processSingleAttestationEvent(evt eventstream.StreamEvent) {
	parsed := SingleAttestationEvent{Seen: time.Now()}

	err := json.Unmarshal([]byte(evt.Data()), &parsed)
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode single_attestation event: %v", err)
		return
	}

	select {
	case bs.EventChan <- &BeaconStreamEvent{
		Event: StreamSingleAttestationEvent,
		Data:  &parsed,
	}:
	case <-bs.ctx.Done():
	}
}

func getRedactedURL(requrl string) string {
	var logurl string

	urlData, _ := url.Parse(requrl)
	if urlData != nil {
		logurl = urlData.Redacted()
	} else {
		logurl = requrl
	}

	return logurl
}

func (bs *BeaconStream) processExecutionProofEvent(evt eventstream.StreamEvent) {
	parsed, err := parseExecutionProofEvent([]byte(evt.Data()))
	if err != nil {
		bs.logger.Warnf("beacon block stream failed to decode execution_proof event: %v", err)
		return
	}

	bs.EventChan <- &BeaconStreamEvent{
		Event: StreamExecutionProofEvent,
		Data:  parsed,
	}
}

// parseExecutionProofEvent decodes the execution_proof event: a signed proof envelope,
// wrapped in {"version", "data"} (https://github.com/ethereum/beacon-APIs/pull/665) or bare.
func parseExecutionProofEvent(data []byte) (*ExecutionProof, error) {
	var versioned struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &versioned) == nil && len(versioned.Data) > 0 {
		data = versioned.Data
	}

	var envelope executionProofEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}

	return decodeExecutionProofEnvelope(&envelope)
}
