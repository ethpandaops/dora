package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/clients/xatu"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/types/models"
	cbtch "github.com/ethpandaops/xatu-cbt/pkg/proto/clickhouse"
)

// maxWaveRoots caps how many voted block roots the attestation wave reports
// individually. A contested slot rarely splits across more than two or three
// roots; anything beyond the cap is merged into one unnamed entry so a chain
// spam incident cannot inflate the payload.
const maxWaveRoots = 4

// SlotWaves returns the xatu-cbt backed slot panels as JSON for the lazy
// propagation tab on the slot page: the attestation first-seen wave and the
// data column propagation strip.
func SlotWaves(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if xatu.GlobalCbtClient == nil {
		http.Error(w, "Xatu cbt is not configured", http.StatusNotFound)
		return
	}

	vars := mux.Vars(r)
	slot, err := strconv.ParseUint(vars["slotOrHash"], 10, 64)
	if err != nil {
		http.Error(w, "Invalid slot", http.StatusBadRequest)
		return
	}

	// Scope to the block being viewed, so a slot with competing blocks reports
	// each block's own wave rather than merging them. Requests without a
	// usable root fall back to the whole slot.
	blockRoot := normalizeBlockRoot(r.URL.Query().Get("root"))

	// the execution block identity comes from the page, like on the arrival
	// endpoint; a bad value only misses the executed series
	execHash := normalizeBlockRoot(r.URL.Query().Get("exec"))
	execNumber, _ := strconv.ParseUint(r.URL.Query().Get("num"), 10, 64)

	cacheKey := fmt.Sprintf("slotwaves:%d:%s:%s:%d", slot, blockRoot, execHash, execNumber)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(cacheKey, true, &models.SlotWavesResponse{}, func(pageCall *services.FrontendCacheProcessingPage) any {
		data, cacheTimeout, buildErr := buildSlotWavesData(pageCall.CallCtx, phase0.Slot(slot), blockRoot, execHash, execNumber)
		if buildErr != nil {
			logrus.WithError(buildErr).Error("error loading slot waves data from xatu-cbt")
			pageCall.CacheTimeout = -1

			return &models.SlotWavesResponse{Slot: slot}
		}

		pageCall.CacheTimeout = cacheTimeout

		return data
	})
	if pageErr != nil {
		logrus.WithError(pageErr).Error("error building slot waves data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}

	result, ok := pageRes.(*models.SlotWavesResponse)
	if !ok {
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}

	if err := json.NewEncoder(w).Encode(result); err != nil {
		logrus.WithError(err).Error("error encoding slot waves data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
	}
}

// buildSlotWavesData queries xatu-cbt for the slot's attestation wave and
// data column measurements. It returns the response and the cache timeout,
// following the same ladder as the arrival endpoint: one slot while the cbt
// transformations may still rewrite the slot's rows, then short, then long.
func buildSlotWavesData(ctx context.Context, slot phase0.Slot, blockRoot, execHash string, execNumber uint64) (*models.SlotWavesResponse, time.Duration, error) {
	client := xatu.GlobalCbtClient
	chainState := services.GlobalBeaconService.GetChainState()
	slotTime := chainState.SlotToTime(slot)

	settled := time.Now().After(slotTime.Add(client.SettleDelay()))

	queryCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	attestations, err := loadAttestationWave(queryCtx, client, slot, slotTime, settled, blockRoot)
	if err != nil {
		return nil, -1, err
	}

	if attestations != nil {
		attestations.DeadlineMs = attestationDeadlineMs(chainState, slot)
		attestations.ExpectedCount = expectedAttesters(queryCtx, chainState, slot)
		attestations.ThresholdCount = voteThreshold(chainState, attestations.ExpectedCount)

	}

	columns, err := loadColumnWave(queryCtx, client, slot, slotTime, settled, blockRoot)
	if err != nil {
		return nil, -1, err
	}

	var ptc *models.SlotPtcWave

	var aggregates *models.SlotAggregateWave

	var payload, head, executed *models.SlotSeenWave

	if xatu.GlobalClient != nil {
		slotMs := lateThreshold(chainState)

		ptc, err = loadPtcWave(queryCtx, xatu.GlobalClient, slot, slotTime, settled, blockRoot)
		if err != nil {
			// the raw-backed series must not take the cbt panels down
			logrus.WithError(err).Warn("error loading ptc wave from xatu")

			ptc = nil
		}

		if ptc != nil {
			// votes are due within PAYLOAD_ATTESTATION_DUE_BPS of the slot
			ptc.DeadlineMs = bpsOfSlot(chainState, chainState.GetSpecs().PayloadAttestationDueBps, 7500)
			ptc.ExpectedCount = expectedPtcVoters(queryCtx, chainState, slot)
		}

		aggregates, err = loadAggregateWave(queryCtx, xatu.GlobalClient, slot, slotTime, settled, blockRoot, slotMs)
		if err != nil {
			logrus.WithError(err).Warn("error loading aggregate wave from xatu")

			aggregates = nil
		}

		if aggregates != nil {
			aggregates.DeadlineMs = aggregateDeadlineMs(chainState, slot)
			aggregates.SendMs, _ = aggregatorSchedule(chainState, slot)
		}

		payload, err = loadSeenWave(queryCtx, xatu.GlobalClient, "beacon_api_eth_v1_events_execution_payload_gossip", "block_root", slot, slotTime, settled, blockRoot, slotMs)
		if err != nil {
			logrus.WithError(err).Warn("error loading payload wave from xatu")

			payload = nil
		}

		head, err = loadSeenWave(queryCtx, xatu.GlobalClient, "beacon_api_eth_v1_events_head", "block", slot, slotTime, settled, blockRoot, slotMs)
		if err != nil {
			logrus.WithError(err).Warn("error loading head wave from xatu")

			head = nil
		}

		executed, err = loadExecutedWave(queryCtx, xatu.GlobalClient, execHash, execNumber, slotTime, settled, slotMs)
		if err != nil {
			logrus.WithError(err).Warn("error loading executed wave from xatu")

			executed = nil
		}
	}

	response := &models.SlotWavesResponse{
		Slot:         uint64(slot),
		Settled:      settled,
		SlotMs:       lateThreshold(chainState),
		Attestations: attestations,
		Ptc:          ptc,
		Aggregates:   aggregates,
		Payload:      payload,
		Head:         head,
		Executed:     executed,
		Columns:      columns,
	}

	cacheTimeout := time.Duration(-1)

	switch {
	case !settled:
		cacheTimeout = unsettledCacheTimeout(chainState)
	case time.Since(slotTime) < 30*time.Minute:
		cacheTimeout = 30 * time.Second
	default:
		cacheTimeout = time.Hour
	}

	return response, cacheTimeout, nil
}

// gloasActive reports whether the slot is past the gloas fork.
func gloasActive(chainState *consensus.ChainState, slot phase0.Slot) bool {
	specs := chainState.GetSpecs()

	return specs.GloasForkEpoch != nil && chainState.EpochOfSlot(slot) >= phase0.Epoch(*specs.GloasForkEpoch)
}

// bpsOfSlot resolves a basis-points spec value against the slot duration,
// with the spec's own default for nodes that do not serve the key yet.
func bpsOfSlot(chainState *consensus.ChainState, bps, defaultBps uint64) uint32 {
	if bps == 0 {
		bps = defaultBps
	}

	return uint32(uint64(lateThreshold(chainState)) * bps / 10000) //nolint:gosec // bounded by the slot length
}

// attestationDeadlineMs is the point where validators attest without a block
// in hand: ATTESTATION_DUE_BPS of the slot, moved earlier by gloas.
func attestationDeadlineMs(chainState *consensus.ChainState, slot phase0.Slot) uint32 {
	specs := chainState.GetSpecs()

	if gloasActive(chainState, slot) {
		return bpsOfSlot(chainState, specs.AttestationDueBpsGloas, 2500)
	}

	return bpsOfSlot(chainState, specs.AttestationDueBps, 3333)
}

// aggregateDeadlineMs is when aggregates are due: AGGREGATE_DUE_BPS of the
// slot, moved earlier by gloas.
func aggregateDeadlineMs(chainState *consensus.ChainState, slot phase0.Slot) uint32 {
	return aggregatorDueMs(chainState, slot, 0)
}

const pqAggregatorsPerCommittee = 4

func aggregatorCutoffMs(chainState *consensus.ChainState, slot phase0.Slot, position int) uint32 {
	specs := chainState.GetSpecs()

	if staggeredAggregation(chainState) {
		return bpsOfSlot(chainState, specs.AggregationCutoffBps+uint64(position)*specs.AggregatorDelayBps, 4000)
	}

	return aggregatorDueMs(chainState, slot, position)
}

// lateAttestationMs is when a single attestation can no longer make it into
// any aggregate: the last aggregator's cutoff when aggregation is staggered,
// the aggregate deadline otherwise.
func lateAttestationMs(chainState *consensus.ChainState, slot phase0.Slot) uint32 {
	if staggeredAggregation(chainState) {
		return aggregatorCutoffMs(chainState, slot, pqAggregatorsPerCommittee-1)
	}

	return aggregateDeadlineMs(chainState, slot)
}

func aggregatorSchedule(chainState *consensus.ChainState, slot phase0.Slot) (sendMs, cutoffMs []uint32) {
	if !staggeredAggregation(chainState) {
		return nil, nil
	}

	for position := 0; position < pqAggregatorsPerCommittee; position++ {
		sendMs = append(sendMs, aggregatorDueMs(chainState, slot, position))
		cutoffMs = append(cutoffMs, aggregatorCutoffMs(chainState, slot, position))
	}

	return sendMs, cutoffMs
}

func staggeredAggregation(chainState *consensus.ChainState) bool {
	return chainState.GetSpecs().AggregatorDelayBps > 0
}

func aggregatorDueMs(chainState *consensus.ChainState, slot phase0.Slot, position int) uint32 {
	specs := chainState.GetSpecs()

	if staggeredAggregation(chainState) {
		return bpsOfSlot(chainState, specs.AggregateDueBpsPq+uint64(position)*specs.AggregatorDelayBps, 6000)
	}

	if gloasActive(chainState, slot) {
		return bpsOfSlot(chainState, specs.AggregateDueBpsGloas, 5000)
	}

	return bpsOfSlot(chainState, specs.AggregateDueBps, 6667)
}

// voteThreshold is the vote count where the block clears the gloas builder
// payment quorum: BUILDER_PAYMENT_THRESHOLD (6/10 by default) of the slot's
// expected attesters. Pre-gloas networks do not serve the keys, so the
// gloas default doubles as a plain supermajority reference there.
func voteThreshold(chainState *consensus.ChainState, expected uint64) uint64 {
	specs := chainState.GetSpecs()

	numerator := specs.BuilderPaymentThresholdNumerator
	denominator := specs.BuilderPaymentThresholdDenominator

	if numerator == 0 || denominator == 0 {
		numerator, denominator = 6, 10
	}

	return expected * numerator / denominator
}

// executedWaveQuery buckets when each node's execution client finished
// importing the payload: the newPayload call start plus its duration, taken
// from the execution-side captures, which are keyed by block rather than
// slot. Bounded to the slot like the other waves.
const executedWaveQuery = `SELECT toUInt32(intDiv(first_ms, 50) * 50) AS chunk, count() AS nodes
FROM (
    SELECT meta_client_name,
           min(toUnixTimestamp64Milli(requested_date_time) + toInt64(duration_ms)) - ? AS first_ms
    FROM execution_engine_new_payload
    WHERE meta_network_name = ? AND block_number = ? AND block_hash = ?
    GROUP BY meta_client_name
    HAVING first_ms BETWEEN 0 AND ?
)
GROUP BY chunk
ORDER BY chunk`

// loadExecutedWave loads the per-node payload execution wave, or nil when the
// page provided no execution block or the network lacks the capture table.
func loadExecutedWave(ctx context.Context, client *xatu.Client, execHash string, execNumber uint64, slotTime time.Time, settled bool, slotMs uint32) (*models.SlotSeenWave, error) {
	if execHash == "" || execNumber == 0 {
		return nil, nil
	}

	args := []any{slotTime.UnixMilli(), client.Network(), execNumber, execHash, slotMs}

	rows, err := client.Query(ctx, settled, executedWaveQuery, args...)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("executed wave query: %w", err)
	}
	defer rows.Close()

	wave := &models.SlotSeenWave{}

	for rows.Next() {
		var chunk uint32

		var nodes uint64

		if err := rows.Scan(&chunk, &nodes); err != nil {
			return nil, fmt.Errorf("executed wave scan: %w", err)
		}

		count := nodes
		wave.TotalCount += count
		wave.Buckets = append(wave.Buckets, &models.SlotAttestationBucket{Ms: chunk, Count: count})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("executed wave query: %w", err)
	}

	if wave.TotalCount == 0 {
		return nil, nil
	}

	return wave, nil
}

// expectedPtcVoters returns the number of distinct validators in the slot's
// PTC. The wave counts one vote per validator, while PTC_SIZE counts seats and
// a validator can hold several seats when the committee is sampled by
// effective balance, so the seat count overstates the denominator. Falls back
// to PTC_SIZE when the committee cannot be resolved.
func expectedPtcVoters(ctx context.Context, chainState *consensus.ChainState, slot phase0.Slot) uint64 {
	members := services.GlobalBeaconService.GetSlotPtc(ctx, slot)
	if len(members) == 0 {
		return uint64(chainState.GetSpecs().PtcSize)
	}

	unique := make(map[phase0.ValidatorIndex]struct{}, len(members))
	for _, v := range members {
		unique[v] = struct{}{}
	}

	return uint64(len(unique))
}

// expectedAttesters is how many validators were due to attest in the slot:
// the epoch's active validator count spread over its slots. Recent epochs
// come from the in-memory epoch stats; older ones fall back to the epochs
// table, which serves history but only fills when the synchronizer runs.
func expectedAttesters(ctx context.Context, chainState *consensus.ChainState, slot phase0.Slot) uint64 {
	epoch := chainState.EpochOfSlot(slot)

	slotsPerEpoch := chainState.GetSpecs().SlotsPerEpoch
	if slotsPerEpoch == 0 {
		return 0
	}

	beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
	if epochStats := beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
		if values := epochStats.GetOrLoadValues(ctx, beaconIndexer, true, false); values != nil && values.ActiveValidators > 0 {
			return uint64(values.ActiveValidators / slotsPerEpoch)
		}
	}

	rows := db.GetEpochs(ctx, uint64(epoch), 1)
	if len(rows) == 0 || rows[0].Epoch != uint64(epoch) {
		return 0
	}

	return uint64(rows[0].ValidatorCount / slotsPerEpoch)
}

// seenWaveQuery buckets when each observing node first saw one per-slot
// object, capped to the slot so an hours-late straggler cannot stretch the
// chart. Aggregated in ClickHouse because the generated builders cannot
// express GROUP BY; the object table and its block-root column are
// interpolated from constants, never from user input.
const seenWaveQuery = `SELECT toUInt32(intDiv(first_ms, 50) * 50) AS chunk, count() AS nodes
FROM (
    SELECT meta_client_name, min(propagation_slot_start_diff) AS first_ms
    FROM %s
    WHERE meta_network_name = ? AND slot_start_date_time = toDateTime(?) AND slot = ? AND propagation_slot_start_diff <= ?%s
    GROUP BY meta_client_name
)
GROUP BY chunk
ORDER BY chunk`

// loadSeenWave loads one first-seen-per-node wave, or nil on networks whose
// xatu schema lacks the table.
func loadSeenWave(ctx context.Context, client *xatu.Client, table, rootColumn string, slot phase0.Slot, slotTime time.Time, settled bool, blockRoot string, slotMs uint32) (*models.SlotSeenWave, error) {
	filter := ""
	args := []any{client.Network(), slotTime.Unix(), uint32(slot), slotMs}

	if blockRoot != "" {
		filter = " AND " + rootColumn + " = ?"

		args = append(args, blockRoot)
	}

	rows, err := client.Query(ctx, settled, fmt.Sprintf(seenWaveQuery, table, filter), args...)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("%s wave query: %w", table, err)
	}
	defer rows.Close()

	wave := &models.SlotSeenWave{}

	for rows.Next() {
		var chunk uint32

		var nodes uint64

		if err := rows.Scan(&chunk, &nodes); err != nil {
			return nil, fmt.Errorf("%s wave scan: %w", table, err)
		}

		count := nodes
		wave.TotalCount += count
		wave.Buckets = append(wave.Buckets, &models.SlotAttestationBucket{Ms: chunk, Count: count})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s wave query: %w", table, err)
	}

	if wave.TotalCount == 0 {
		return nil, nil
	}

	return wave, nil
}

// aggregateWaveQuery buckets when each observing node first saw each
// aggregate for the slot. The attestation event table also holds unaggregated
// votes, which are stored without aggregation bits. An aggregate is
// identified by its aggregation bits, the most the table keeps: committee bits
// are not stored, so equal bitfields from different committees count once per
// node. Sightings are kept up to the end of the following slot, so late
// aggregates are counted rather than dropped.
const aggregateWaveQuery = `SELECT toUInt32(intDiv(first_ms, 50) * 50) AS chunk, count() AS sightings
FROM (
    SELECT meta_client_name, aggregation_bits, min(propagation_slot_start_diff) AS first_ms
    FROM beacon_api_eth_v1_events_attestation
    WHERE meta_network_name = ? AND slot_start_date_time = toDateTime(?) AND slot = ? AND aggregation_bits != ''%s
    GROUP BY meta_client_name, aggregation_bits
    HAVING first_ms < ?
)
GROUP BY chunk
ORDER BY chunk`

// loadAggregateWave loads the aggregate sightings for the slot, or nil when
// no observing node reported an aggregate.
func loadAggregateWave(ctx context.Context, client *xatu.Client, slot phase0.Slot, slotTime time.Time, settled bool, blockRoot string, slotMs uint32) (*models.SlotAggregateWave, error) {
	filter := ""
	args := []any{client.Network(), slotTime.Unix(), uint32(slot)}

	if blockRoot != "" {
		filter = " AND beacon_block_root = ?"

		args = append(args, blockRoot)
	}

	args = append(args, 2*slotMs)

	rows, err := client.Query(ctx, settled, fmt.Sprintf(aggregateWaveQuery, filter), args...)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("aggregate wave query: %w", err)
	}
	defer rows.Close()

	wave := &models.SlotAggregateWave{}

	for rows.Next() {
		var chunk uint32

		var sightings uint64

		if err := rows.Scan(&chunk, &sightings); err != nil {
			return nil, fmt.Errorf("aggregate wave scan: %w", err)
		}

		if chunk >= slotMs {
			wave.LateCount += sightings

			continue
		}

		wave.TotalCount += sightings
		wave.Buckets = append(wave.Buckets, &models.SlotAttestationBucket{Ms: chunk, Count: sightings})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("aggregate wave query: %w", err)
	}

	if wave.TotalCount == 0 && wave.LateCount == 0 {
		return nil, nil
	}

	return wave, nil
}

// ptcWaveQuery reduces the gloas payload attestation events to 50ms chunks of
// unique PTC votes, split by the vote's payload_present verdict. Each vote is
// deduplicated to its first sighting across all observing nodes. Plain SQL
// for the same reason as payloadGossipQuery.
const ptcWaveQuery = `SELECT chunk, payload_present, count() AS votes
FROM (
    SELECT validator_index, payload_present,
           toUInt32(intDiv(min(propagation_slot_start_diff), 50) * 50) AS chunk
    FROM beacon_api_eth_v1_events_payload_attestation
    WHERE meta_network_name = ? AND slot_start_date_time = toDateTime(?) AND slot = ?%s
    GROUP BY validator_index, payload_present
)
GROUP BY chunk, payload_present
ORDER BY chunk`

// loadPtcWave loads the payload timeliness committee's voting wave, or nil on
// networks without the gloas schema.
func loadPtcWave(ctx context.Context, client *xatu.Client, slot phase0.Slot, slotTime time.Time, settled bool, blockRoot string) (*models.SlotPtcWave, error) {
	filter := ""
	args := []any{client.Network(), slotTime.Unix(), uint32(slot)}

	if blockRoot != "" {
		filter = " AND beacon_block_root = ?"

		args = append(args, blockRoot)
	}

	rows, err := client.Query(ctx, settled, fmt.Sprintf(ptcWaveQuery, filter), args...)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("ptc wave query: %w", err)
	}
	defer rows.Close()

	buckets := map[uint32]*models.SlotPtcBucket{}
	wave := &models.SlotPtcWave{}

	for rows.Next() {
		var chunk uint32

		var present bool

		var votes uint64

		if err := rows.Scan(&chunk, &present, &votes); err != nil {
			return nil, fmt.Errorf("ptc wave scan: %w", err)
		}

		bucket := buckets[chunk]
		if bucket == nil {
			bucket = &models.SlotPtcBucket{Ms: chunk}
			buckets[chunk] = bucket
			wave.Buckets = append(wave.Buckets, bucket)
		}

		count := votes
		wave.TotalCount += count

		if present {
			bucket.Present += count
			wave.PresentCount += count
		} else {
			bucket.Missing += count
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ptc wave query: %w", err)
	}

	if wave.TotalCount == 0 {
		return nil, nil
	}

	sort.Slice(wave.Buckets, func(a, b int) bool {
		return wave.Buckets[a].Ms < wave.Buckets[b].Ms
	})

	return wave, nil
}

// waveRoot accumulates one voted block root's buckets before they are sorted
// into the response.
type waveRoot struct {
	root    string
	count   uint64
	buckets map[uint32]uint64
}

// loadAttestationWave loads the 50ms attestation first-seen chunks for the
// slot, grouped by voted block root. The cbt tables hold one network per
// database, so no network filter is needed. It returns nil when the table has
// no rows for the slot.
func loadAttestationWave(ctx context.Context, client *xatu.Client, slot phase0.Slot, slotTime time.Time, settled bool, blockRoot string) (*models.SlotAttestationWave, error) {
	// Both slot and slot_start_date_time are filtered: the cbt cluster rejects
	// queries that cannot use a table's primary key, and which of the two
	// leads the key varies between tables.
	req := &cbtch.ListFctAttestationFirstSeenChunked50MsRequest{
		Slot: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{Eq: uint32(slot)}},
		SlotStartDateTime: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{
			Eq: uint32(slotTime.Unix()),
		}},
		OrderBy:  "chunk_slot_start_diff",
		PageSize: xatu.MaxQueryPageSize(),
	}

	roots := map[string]*waveRoot{}
	total := uint64(0)

	err := client.QueryPaged(ctx, settled, func(pageOffset uint32) (string, []any, error) {
		req.PageToken = cbtPageToken(pageOffset)

		query, err := cbtch.BuildListFctAttestationFirstSeenChunked50MsQuery(req)

		return query.Query, query.Args, err
	}, func(rows driver.Rows) error {
		var row cbtch.FctAttestationFirstSeenChunked50MsRow
		if err := rows.ScanStruct(&row); err != nil {
			return fmt.Errorf("attestation wave scan: %w", err)
		}

		root := roots[row.BlockRoot]
		if root == nil {
			root = &waveRoot{root: row.BlockRoot, buckets: map[uint32]uint64{}}
			roots[row.BlockRoot] = root
		}

		count := uint64(row.AttestationCount)
		root.count += count
		root.buckets[row.ChunkSlotStartDiff] += count
		total += count

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("attestation wave query: %w", err)
	}

	if total == 0 {
		return nil, nil
	}

	return assembleWaveRoots(roots, total, blockRoot), nil
}

// assembleWaveRoots orders the accumulated roots by vote count, merges the
// tail beyond maxWaveRoots into one unnamed entry and marks the viewed root.
func assembleWaveRoots(roots map[string]*waveRoot, total uint64, blockRoot string) *models.SlotAttestationWave {
	ordered := make([]*waveRoot, 0, len(roots))
	for _, root := range roots {
		ordered = append(ordered, root)
	}

	sort.Slice(ordered, func(a, b int) bool {
		return ordered[a].count > ordered[b].count
	})

	if len(ordered) > maxWaveRoots {
		rest := &waveRoot{buckets: map[uint32]uint64{}}

		for _, root := range ordered[maxWaveRoots:] {
			rest.count += root.count

			for ms, count := range root.buckets {
				rest.buckets[ms] += count
			}
		}

		ordered = append(ordered[:maxWaveRoots], rest)
	}

	wave := &models.SlotAttestationWave{TotalCount: total}

	for _, root := range ordered {
		entry := &models.SlotAttestationRoot{
			Root:    root.root,
			Viewed:  blockRoot != "" && root.root == blockRoot,
			Count:   root.count,
			Buckets: make([]*models.SlotAttestationBucket, 0, len(root.buckets)),
		}

		for ms, count := range root.buckets {
			entry.Buckets = append(entry.Buckets, &models.SlotAttestationBucket{Ms: ms, Count: count})
		}

		sort.Slice(entry.Buckets, func(a, b int) bool {
			return entry.Buckets[a].Ms < entry.Buckets[b].Ms
		})

		wave.Roots = append(wave.Roots, entry)
	}

	return wave
}

// loadColumnWave loads every node's first sighting of each data column and
// the availability probes for the slot, and reduces them into one entry per
// column index with min/p50/p90 timings. It returns nil when neither table
// has rows, and also for a blobless slot, where there are no columns to
// spread.
func loadColumnWave(ctx context.Context, client *xatu.Client, slot phase0.Slot, slotTime time.Time, settled bool, blockRoot string) (*models.SlotColumnWave, error) {
	columns := map[uint32]*models.SlotColumn{}
	sightings := map[uint32][]uint32{}

	column := func(index uint32) *models.SlotColumn {
		entry := columns[index]
		if entry == nil {
			entry = &models.SlotColumn{Index: index}
			columns[index] = entry
		}

		return entry
	}

	seenReq := &cbtch.ListFctBlockDataColumnSidecarFirstSeenByNodeRequest{
		Slot: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{Eq: uint32(slot)}},
		SlotStartDateTime: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{
			Eq: uint32(slotTime.Unix()),
		}},
		OrderBy:  "column_index",
		PageSize: xatu.MaxQueryPageSize(),
	}

	if blockRoot != "" {
		seenReq.BlockRoot = &cbtch.StringFilter{Filter: &cbtch.StringFilter_Eq{Eq: blockRoot}}
	}

	blobCount := uint64(0)

	err := client.QueryPaged(ctx, settled, func(pageOffset uint32) (string, []any, error) {
		seenReq.PageToken = cbtPageToken(pageOffset)

		query, err := cbtch.BuildListFctBlockDataColumnSidecarFirstSeenByNodeQuery(seenReq)

		return query.Query, query.Args, err
	}, func(rows driver.Rows) error {
		var row cbtch.FctBlockDataColumnSidecarFirstSeenByNodeRow
		if err := rows.ScanStruct(&row); err != nil {
			return fmt.Errorf("column sightings scan: %w", err)
		}

		entry := column(row.ColumnIndex)
		sightings[row.ColumnIndex] = append(sightings[row.ColumnIndex], row.SeenSlotStartDiff)

		if entry.FirstSeenMs == nil || row.SeenSlotStartDiff < *entry.FirstSeenMs {
			ms := row.SeenSlotStartDiff
			entry.FirstSeenMs = &ms

			_, _, display := parseSentryName(row.MetaClientName, client.Network())
			entry.FirstSeenBy = display
			entry.CountryCode = row.MetaClientGeoCountryCode

			entry.Implementation = row.MetaConsensusImplementation
			if entry.Implementation == "" {
				entry.Implementation = reduceSidecarName(row.MetaClientImplementation)
			}
		}

		if uint64(row.RowCount) > blobCount {
			blobCount = uint64(row.RowCount)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("column sightings query: %w", err)
	}

	// Availability is probed per slot and column, not per block root, so it
	// stays unfiltered even when the page views one specific block.
	availReq := &cbtch.ListFctDataColumnAvailabilityBySlotRequest{
		Slot: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{Eq: uint32(slot)}},
		SlotStartDateTime: &cbtch.UInt32Filter{Filter: &cbtch.UInt32Filter_Eq{
			Eq: uint32(slotTime.Unix()),
		}},
		OrderBy:  "column_index",
		PageSize: xatu.MaxQueryPageSize(),
	}

	err = client.QueryPaged(ctx, settled, func(pageOffset uint32) (string, []any, error) {
		availReq.PageToken = cbtPageToken(pageOffset)

		query, err := cbtch.BuildListFctDataColumnAvailabilityBySlotQuery(availReq)

		return query.Query, query.Args, err
	}, func(rows driver.Rows) error {
		var row cbtch.FctDataColumnAvailabilityBySlotRow
		if err := rows.ScanStruct(&row); err != nil {
			return fmt.Errorf("column availability scan: %w", err)
		}

		entry := column(uint32(row.ColumnIndex)) //nolint:gosec // column indexes are 0-127

		pct := row.AvailabilityPct
		entry.AvailabilityPct = &pct
		entry.Probes = uint64(row.ProbeCount)
		entry.P50ResponseMs = row.P50ResponseTimeMs

		if uint64(row.BlobCount) > blobCount {
			blobCount = uint64(row.BlobCount)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("column availability query: %w", err)
	}

	if len(columns) == 0 || blobCount == 0 {
		return nil, nil
	}

	wave := &models.SlotColumnWave{
		BlobCount:       blobCount,
		MinAvailability: 100,
		Columns:         make([]*models.SlotColumn, 0, len(columns)),
	}

	availabilitySum := float64(0)
	allSightings := []uint32{}

	for _, entry := range columns {
		wave.Columns = append(wave.Columns, entry)

		if times := sightings[entry.Index]; len(times) > 0 {
			sort.Slice(times, func(a, b int) bool { return times[a] < times[b] })
			entry.P50Ms = times[len(times)/2]
			entry.P90Ms = times[len(times)*9/10]
			entry.Observations = uint64(len(times))

			wave.Observations += uint64(len(times))
			allSightings = append(allSightings, times...)
		}

		if entry.FirstSeenMs != nil {
			wave.SeenColumns++

			if wave.FirstMs == 0 || *entry.FirstSeenMs < wave.FirstMs {
				wave.FirstMs = *entry.FirstSeenMs
			}

			if *entry.FirstSeenMs > wave.LastMs {
				wave.LastMs = *entry.FirstSeenMs
			}
		}

		if entry.AvailabilityPct != nil {
			wave.ProbedColumns++
			wave.TotalProbes += entry.Probes
			availabilitySum += *entry.AvailabilityPct

			if *entry.AvailabilityPct < wave.MinAvailability {
				wave.MinAvailability = *entry.AvailabilityPct
			}

			// p50 covers successful probes only, so a fully failed column
			// reports zero and cannot be the slowest.
			if entry.P50ResponseMs > wave.WorstP50Ms {
				wave.WorstP50Ms = entry.P50ResponseMs
			}
		}
	}

	if len(allSightings) > 0 {
		sort.Slice(allSightings, func(a, b int) bool { return allSightings[a] < allSightings[b] })
		wave.MedianMs = allSightings[len(allSightings)/2]
	}

	if wave.ProbedColumns > 0 {
		wave.AvgAvailability = availabilitySum / float64(wave.ProbedColumns)
	} else {
		wave.MinAvailability = 0
	}

	sort.Slice(wave.Columns, func(a, b int) bool {
		return wave.Columns[a].Index < wave.Columns[b].Index
	})

	return wave, nil
}
