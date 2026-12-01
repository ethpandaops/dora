package services

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/deneb"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"

	"github.com/ethpandaops/dora/blockdb"
	btypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/utils"
	"github.com/sirupsen/logrus"
)

var zeroExecHash phase0.Hash32

type CombinedBlockResponse struct {
	Root            phase0.Root
	Header          *phase0.SignedBeaconBlockHeader
	Block           *all.SignedBeaconBlock
	Payload         *all.SignedExecutionPayloadEnvelope
	BlockAccessList []byte
	Orphaned        bool
}

// ResolveExecutionPayload extracts the execution payload from a beacon block,
// reading from the separate execution payload envelope on Gloas+ (EIP-7732).
func (b *CombinedBlockResponse) ResolveExecutionPayload() (*all.ExecutionPayload, error) {
	if b == nil || b.Block == nil || b.Block.Message == nil || b.Block.Message.Body == nil {
		return nil, fmt.Errorf("block has no body")
	}

	if b.Block.Version >= spec.DataVersionGloas {
		if b.Payload == nil || b.Payload.Message == nil || b.Payload.Message.Payload == nil {
			return nil, fmt.Errorf("block has no execution payload")
		}
		return b.Payload.Message.Payload, nil
	}

	executionPayload := b.Block.Message.Body.ExecutionPayload
	if executionPayload == nil {
		return nil, fmt.Errorf("block has no execution payload")
	}
	return executionPayload, nil
}

// ResolveExecutionBlock reconstructs the slot's EL block from its execution
// payload, applying fork-aware parent beacon block root and execution requests
// selection (Gloas+ envelope vs pre-Gloas beacon block body).
func (b *CombinedBlockResponse) ResolveExecutionBlock() (*all.ExecutionPayload, *utils.ExecutionBlock, error) {
	executionPayload, err := b.ResolveExecutionPayload()
	if err != nil {
		return nil, nil, err
	}

	var parentRoot phase0.Root
	if b.Header != nil && b.Header.Message != nil {
		parentRoot = b.Header.Message.ParentRoot
	}
	requests := b.Block.Message.Body.ExecutionRequests
	if b.Block.Version >= spec.DataVersionGloas {
		// The EL payload commits to the envelope's parent root and execution requests.
		parentRoot = b.Payload.Message.ParentBeaconBlockRoot
		requests = b.Payload.Message.ExecutionRequests
	}

	return executionPayload, utils.ExecutionBlockFromPayload(executionPayload, parentRoot, requests, b.BlockAccessList), nil
}

// GetBlockBlob retrieves the blob data for a given block root and blob index.
// It uses GetBlobsByBlockroot which works for both pre-Fulu and Fulu+ blocks.
func (bs *ChainService) GetBlockBlob(ctx context.Context, blockroot phase0.Root, blobIndex uint64) (*deneb.Blob, error) {
	client := bs.beaconIndexer.GetReadyClientByBlockRoot(blockroot, true)
	if client == nil {
		client = bs.beaconIndexer.GetReadyClient(true)
	}

	if client == nil {
		return nil, fmt.Errorf("no clients available")
	}

	blobs, err := client.GetClient().GetRPCClient().GetBlobsByBlockroot(ctx, blockroot[:])
	if err != nil {
		return nil, err
	}

	if int(blobIndex) >= len(blobs) {
		return nil, nil
	}

	return blobs[blobIndex], nil
}

// clientBlockLoad is what the beacon nodes returned for a block: the block itself
// when a node served it, plus the header, root and orphaned flag even when only the
// header could be loaded (the body/payload requests failed on every node).
type clientBlockLoad struct {
	result   *CombinedBlockResponse
	header   *phase0.SignedBeaconBlockHeader
	root     phase0.Root
	orphaned bool
}

// GetSlotDetailsByBlockroot retrieves the combined block details for a given block root.
// It first checks if the block root is present in the beacon indexer's block cache.
// If found, it constructs a CombinedBlockResponse using the block information from the cache.
// If not found, it checks if the block root is present in the orphaned block database.
// If found, it constructs a CombinedBlockResponse with the orphaned block information.
// Otherwise the block is loaded from the connected beacon nodes, racing the block db
// after blockDb.parallelLoadDelay (see raceBlockLoad), and any component the nodes
// could not serve is filled from the block db.
func (bs *ChainService) GetSlotDetailsByBlockroot(ctx context.Context, blockroot phase0.Root) (*CombinedBlockResponse, error) {
	var result *CombinedBlockResponse
	var header *phase0.SignedBeaconBlockHeader

	// try loading from cache
	if blockInfo := bs.beaconIndexer.GetBlockByRoot(blockroot); blockInfo != nil {
		blockHeader := blockInfo.GetHeader()
		blockBody := blockInfo.GetBlock(ctx)
		if blockHeader != nil && blockBody != nil {
			result = &CombinedBlockResponse{
				Root:     blockInfo.Root,
				Header:   blockHeader,
				Block:    blockBody,
				Payload:  blockInfo.GetExecutionPayload(ctx),
				Orphaned: !bs.beaconIndexer.IsCanonicalBlock(blockInfo, nil),
			}
		}
	} else if blockInfo, err := bs.beaconIndexer.GetOrphanedBlockByRoot(blockroot); blockInfo != nil || err != nil {
		// try loading from orphaned block db
		if err != nil {
			return nil, err
		}

		result = &CombinedBlockResponse{
			Root:     blockInfo.Root,
			Header:   blockInfo.GetHeader(),
			Block:    blockInfo.GetBlock(ctx),
			Payload:  blockInfo.GetExecutionPayload(ctx),
			Orphaned: true,
		}
	}

	// try loading from connected clients, racing the block db after the configured
	// delay. A header-load failure here is not fatal: no connected client has the
	// block (e.g. after a checkpoint sync). We fall through to the block db below.
	// The slot needed to build the block db key is taken from our own db.
	blockSlot, haveSlot := phase0.Slot(0), false
	if result == nil {
		if blockdb.GlobalBlockDb != nil {
			if dbBlock := db.GetBlockHeadByRoot(ctx, blockroot[:]); dbBlock != nil {
				blockSlot, haveSlot = phase0.Slot(dbBlock.Slot), true
			}
		}

		var loadFromBlockDb func(ctx context.Context) (*CombinedBlockResponse, error)
		if blockdb.GlobalBlockDb != nil && haveSlot {
			loadFromBlockDb = func(ctx context.Context) (*CombinedBlockResponse, error) {
				return bs.completeBlockFromBlockDb(ctx, blockSlot, blockroot, nil, nil)
			}
		}

		var clientLoad clientBlockLoad
		var blockDbDone bool
		var err error
		result, clientLoad, blockDbDone, err = raceBlockLoad(ctx, blockroot,
			func(ctx context.Context) clientBlockLoad {
				return bs.loadBlockFromClientsByRoot(ctx, blockroot)
			}, loadFromBlockDb)
		if result == nil && blockDbDone {
			// neither the nodes nor the block db have the block
			return nil, err
		}
		header = clientLoad.header
	}

	// fill any missing components (the whole block, or just the payload/BAL) from the
	// long-term block db in a single request. This works even when no connected client
	// still has the block (e.g. after all nodes checkpoint-synced past it). The slot
	// needed to build the block db key is taken from the header when available,
	// otherwise from our own db.
	if blockdb.GlobalBlockDb != nil {
		switch {
		case header != nil:
			blockSlot, haveSlot = header.Message.Slot, true
		case result != nil && result.Header != nil:
			blockSlot, haveSlot = result.Header.Message.Slot, true
		case !haveSlot:
			if dbBlock := db.GetBlockHeadByRoot(ctx, blockroot[:]); dbBlock != nil {
				blockSlot, haveSlot = phase0.Slot(dbBlock.Slot), true
			}
		}

		if haveSlot {
			completed, err := bs.completeBlockFromBlockDb(ctx, blockSlot, blockroot, header, result)
			if err != nil {
				if result == nil {
					return nil, err
				}
				// We already have a usable block from cache/clients. A block db error
				// while fetching a supplementary (and possibly genuinely missing)
				// payload/BAL must not discard it - otherwise e.g. a Gloas block with a
				// withheld payload would surface as "not found" rather than rendering
				// with its payload marked missing/unavailable.
				logrus.WithError(err).Debugf("could not complete block for root 0x%x from blockdb", blockroot)
			} else {
				result = completed
			}
		}
	}

	bs.populateBlockAccessList(ctx, result)

	return result, nil
}

// loadBlockFromClientsByRoot loads the header, body and (Gloas+) execution payload of
// a block from the connected beacon nodes, preferring nodes known to have the block
// and retrying each request on up to three nodes. The returned load carries the
// block only when a body was served; the header is returned whenever one was.
func (bs *ChainService) loadBlockFromClientsByRoot(ctx context.Context, blockroot phase0.Root) clientBlockLoad {
	load := clientBlockLoad{root: blockroot}

	clients := bs.beaconIndexer.GetReadyClientsByBlockRoot(blockroot, false)
	if len(clients) == 0 {
		clients = bs.beaconIndexer.GetReadyClients(true)
	}
	if len(clients) == 0 {
		logrus.Debugf("could not load block header for root 0x%x from clients: no clients available", blockroot)
		return load
	}

	var err error
	for headRetry := 0; headRetry < 3; headRetry++ {
		client := clients[headRetry%len(clients)]
		load.header, err = beacon.LoadBeaconHeader(ctx, client, blockroot)
		if load.header != nil {
			break
		}
	}
	if load.header == nil {
		logrus.WithError(err).Debugf("could not load block header for root 0x%x from clients", blockroot)
		return load
	}

	var block *all.SignedBeaconBlock
	var payload *all.SignedExecutionPayloadEnvelope
	for bodyRetry := 0; bodyRetry < 3; bodyRetry++ {
		client := clients[bodyRetry%len(clients)]
		if block == nil {
			block, err = beacon.LoadBeaconBlock(ctx, client, blockroot)
			if err != nil {
				logrus.WithError(err).Debugf("could not load block body for root 0x%x from client %s", blockroot, client.GetClient().GetName())
			}
		}

		if block != nil && block.Version >= spec.DataVersionGloas {
			payload, err = beacon.LoadExecutionPayload(ctx, client, blockroot)
			if payload != nil {
				break
			} else if err != nil {
				logrus.WithError(err).Debugf("could not load block payload for root 0x%x from client %s", blockroot, client.GetClient().GetName())
			}
		} else if block != nil {
			break
		}
	}
	if err == nil && block != nil {
		load.result = &CombinedBlockResponse{
			Root:     blockroot,
			Header:   load.header,
			Block:    block,
			Payload:  payload,
			Orphaned: false,
		}
	}

	return load
}

// raceBlockLoad fetches a block that is not in the indexer cache. loadFromClients
// asks the beacon nodes, which is normally the fastest source. When loadFromBlockDb
// is given (block db configured and the block's db key known) and
// blockDb.parallelLoadDelay is set, the block db is asked for the same block in
// parallel once the delay has passed (or as soon as the nodes gave up, if that is
// earlier) and whichever source delivers a block first wins; the other request is
// cancelled. Otherwise the nodes are the only source consulted here and the caller
// falls back to the block db.
//
// It returns the winning block (nil when no source had it), what the nodes returned,
// whether the block db already gave its final answer (so the caller must not ask it
// again) and the block db error in that case.
func raceBlockLoad(
	ctx context.Context,
	blockroot phase0.Root,
	loadFromClients func(ctx context.Context) clientBlockLoad,
	loadFromBlockDb func(ctx context.Context) (*CombinedBlockResponse, error),
) (*CombinedBlockResponse, clientBlockLoad, bool, error) {
	delay := utils.Config.BlockDb.ParallelLoadDelay
	if loadFromBlockDb == nil || delay == nil || *delay < 0 {
		load := loadFromClients(ctx)
		return load.result, load, false, nil
	}

	type loadResult struct {
		clientLoad  clientBlockLoad
		blockDbRes  *CombinedBlockResponse
		blockDbErr  error
		fromBlockDb bool
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	// buffered so the losing goroutine can always deliver and exit
	results := make(chan loadResult, 2)
	// closed when the nodes gave up without a block, so the block db is asked
	// right away instead of waiting out the delay
	clientsFailed := make(chan struct{})

	go func() {
		load := loadFromClients(raceCtx)
		if load.result == nil {
			close(clientsFailed)
		}
		results <- loadResult{clientLoad: load}
	}()

	go func() {
		if *delay > 0 {
			timer := time.NewTimer(*delay)
			defer timer.Stop()

			select {
			case <-timer.C:
			case <-clientsFailed:
			case <-raceCtx.Done():
				results <- loadResult{blockDbErr: raceCtx.Err(), fromBlockDb: true}
				return
			}
		}

		res, err := loadFromBlockDb(raceCtx)
		results <- loadResult{blockDbRes: res, blockDbErr: err, fromBlockDb: true}
	}()

	var clientLoad clientBlockLoad
	var blockDbErr error
	for range 2 {
		res := <-results
		if res.fromBlockDb {
			if res.blockDbRes != nil {
				logrus.Debugf("block 0x%x served by block db before the beacon nodes answered", blockroot)
				return res.blockDbRes, clientLoad, true, nil
			}
			blockDbErr = res.blockDbErr
			continue
		}

		clientLoad = res.clientLoad
		if clientLoad.result != nil {
			return clientLoad.result, clientLoad, false, nil
		}
	}

	return nil, clientLoad, true, blockDbErr
}

// GetSlotDetailsBySlot retrieves the combined block details for a given slot.
// It first checks if there are any blocks in the beacon indexer's block cache for the given slot.
// If found, it constructs a CombinedBlockResponse using the block information from the cache.
// Otherwise the block is loaded from the connected beacon nodes, racing the block db
// after blockDb.parallelLoadDelay (see raceBlockLoad), and any component the nodes
// could not serve is filled from the block db.
func (bs *ChainService) GetSlotDetailsBySlot(ctx context.Context, slot phase0.Slot) (*CombinedBlockResponse, error) {
	var result *CombinedBlockResponse
	var header *phase0.SignedBeaconBlockHeader
	var blockRoot phase0.Root
	var orphaned bool

	// try loading from cache
	if cachedBlocks := bs.beaconIndexer.GetBlocksBySlot(slot); len(cachedBlocks) > 0 {
		var cachedBlock *beacon.Block
		isOrphaned := false
		for _, block := range cachedBlocks {
			if bs.beaconIndexer.IsCanonicalBlock(block, nil) {
				cachedBlock = block
				break
			}
		}
		if cachedBlock == nil {
			cachedBlock = cachedBlocks[0]
			isOrphaned = true
		}

		blockHeader := cachedBlock.GetHeader()
		blockBody := cachedBlock.GetBlock(ctx)
		if blockHeader != nil && blockBody != nil {
			result = &CombinedBlockResponse{
				Root:     cachedBlock.Root,
				Header:   blockHeader,
				Block:    blockBody,
				Payload:  cachedBlock.GetExecutionPayload(ctx),
				Orphaned: isOrphaned,
			}
		}
	}

	// try loading from connected clients, racing the block db after the configured
	// delay. A header-load failure here is not fatal: no connected client has the
	// block (e.g. after a checkpoint sync). We fall through to the block db below.
	// The block db key needs a root, so the canonical root for the slot is resolved
	// from our own db up front.
	if result == nil {
		if blockdb.GlobalBlockDb != nil {
			blockRoot = bs.getCanonicalDbBlockRoot(ctx, slot)
		}

		var loadFromBlockDb func(ctx context.Context) (*CombinedBlockResponse, error)
		if blockdb.GlobalBlockDb != nil && (blockRoot != phase0.Root{}) {
			dbRoot := blockRoot
			loadFromBlockDb = func(ctx context.Context) (*CombinedBlockResponse, error) {
				return bs.completeBlockFromBlockDb(ctx, slot, dbRoot, nil, nil)
			}
		}

		var clientLoad clientBlockLoad
		var blockDbDone bool
		var err error
		result, clientLoad, blockDbDone, err = raceBlockLoad(ctx, blockRoot,
			func(ctx context.Context) clientBlockLoad {
				return bs.loadBlockFromClientsBySlot(ctx, slot)
			}, loadFromBlockDb)
		if result == nil && blockDbDone {
			// neither the nodes nor the block db have the block
			return nil, err
		}
		header = clientLoad.header
		if clientLoad.header != nil {
			blockRoot = clientLoad.root
			orphaned = clientLoad.orphaned
		}
	}

	// fill any missing components (the whole block, or just the payload/BAL) from the
	// long-term block db in a single request. This works even when no connected client
	// still has the block (e.g. after all nodes checkpoint-synced past it). When no
	// client could serve the header the canonical block root is resolved from our own db.
	// Only attempt this when something is actually missing to avoid extra lookups for
	// blocks that already loaded fully from cache or clients.
	needsBlockDb := result == nil ||
		(result.Block != nil && result.Block.Version >= spec.DataVersionGloas && result.Payload == nil)
	if blockdb.GlobalBlockDb != nil && needsBlockDb {
		if (blockRoot == phase0.Root{}) {
			blockRoot = bs.getCanonicalDbBlockRoot(ctx, slot)
		}

		if (blockRoot != phase0.Root{}) {
			wasNil := result == nil
			completed, err := bs.completeBlockFromBlockDb(ctx, slot, blockRoot, header, result)
			if err != nil {
				if wasNil {
					return nil, err
				}
				// We already have a usable block from cache/clients. A block db error
				// while fetching a supplementary (and possibly genuinely missing)
				// payload/BAL must not discard it - otherwise e.g. a Gloas block with a
				// withheld payload would surface as "not found" rather than rendering
				// with its payload marked missing/unavailable.
				logrus.WithError(err).Debugf("could not complete block for slot %v from blockdb", slot)
			} else {
				if wasNil && completed != nil {
					completed.Orphaned = orphaned
				}
				result = completed
			}
		}
	}

	bs.populateBlockAccessList(ctx, result)

	return result, nil
}

// getCanonicalDbBlockRoot returns the root of the canonical block our db holds for
// the slot, or the zero root when the slot is unknown or has no canonical block.
func (bs *ChainService) getCanonicalDbBlockRoot(ctx context.Context, slot phase0.Slot) phase0.Root {
	slotNum := uint64(slot)
	for _, dbBlock := range bs.GetDbBlocksByFilter(ctx, &dbtypes.BlockFilter{Slot: &slotNum, WithOrphaned: 1}, 0, 10, 0) {
		if dbBlock.Block != nil && dbBlock.Block.Status == dbtypes.Canonical && len(dbBlock.Block.Root) == 32 {
			return phase0.Root(dbBlock.Block.Root)
		}
	}
	return phase0.Root{}
}

// loadBlockFromClientsBySlot loads the header, body and (Gloas+) execution payload of
// the block at a slot from the connected beacon nodes, retrying each request on up to
// three nodes. The header lookup also yields the block root and whether the node
// considers the block orphaned; both are returned even when no body could be served.
func (bs *ChainService) loadBlockFromClientsBySlot(ctx context.Context, slot phase0.Slot) clientBlockLoad {
	load := clientBlockLoad{}

	clients := bs.beaconIndexer.GetReadyClients(true)
	if len(clients) == 0 {
		logrus.Debugf("could not load block header for slot %v from clients: no clients available", slot)
		return load
	}

	var err error
	for headRetry := 0; headRetry < 3; headRetry++ {
		client := clients[headRetry%len(clients)]
		load.header, load.root, load.orphaned, err = beacon.LoadBeaconHeaderBySlot(ctx, client, slot)
		if load.header != nil {
			break
		}
	}
	if load.header == nil {
		logrus.WithError(err).Debugf("could not load block header for slot %v from clients", slot)
		return load
	}

	var block *all.SignedBeaconBlock
	var payload *all.SignedExecutionPayloadEnvelope
	for bodyRetry := 0; bodyRetry < 3; bodyRetry++ {
		client := clients[bodyRetry%len(clients)]
		block, err = beacon.LoadBeaconBlock(ctx, client, load.root)
		if err != nil {
			logrus.WithError(err).Debugf("could not load block body for slot %v from client %s", slot, client.GetClient().GetName())
		}

		if block != nil && block.Version >= spec.DataVersionGloas {
			payload, err = beacon.LoadExecutionPayload(ctx, client, load.root)
			if payload != nil {
				break
			} else if err != nil {
				logrus.WithError(err).Debugf("could not load block payload for slot %v from client %s", slot, client.GetClient().GetName())
			}
		} else if block != nil {
			break
		}
	}
	if err == nil && block != nil {
		load.result = &CombinedBlockResponse{
			Root:     load.root,
			Header:   load.header,
			Block:    block,
			Payload:  payload,
			Orphaned: load.orphaned,
		}
	}

	return load
}

// completeBlockFromBlockDb fills any block components still missing in result from
// the long-term block db (e.g. S3) using a single GetBlock request. When result is
// nil it builds the whole response (header, body, payload and BAL) - this works even
// when no connected client still has the block, e.g. after all nodes checkpoint-synced
// past it. When result already holds a Gloas+ block whose execution payload could not
// be loaded from any client, it fetches the payload (and BAL) in the same request.
// slot and blockroot identify the block; header is used as the response header when
// available, otherwise it is reconstructed from the header stored alongside the block.
// Returns the (possibly newly created) result; result is left unchanged when the block
// db is not configured or has nothing to add.
func (bs *ChainService) completeBlockFromBlockDb(ctx context.Context, slot phase0.Slot, blockroot phase0.Root, header *phase0.SignedBeaconBlockHeader, result *CombinedBlockResponse) (*CombinedBlockResponse, error) {
	if blockdb.GlobalBlockDb == nil {
		return result, nil
	}

	// Determine which components are still missing and request them all at once.
	var flags btypes.BlockDataFlags
	if result == nil {
		flags = btypes.BlockDataFlagHeader | btypes.BlockDataFlagBody | btypes.BlockDataFlagPayload | btypes.BlockDataFlagBal
	} else if result.Block != nil && result.Block.Version >= spec.DataVersionGloas && result.Payload == nil {
		// We have the block but its payload (and possibly the BAL stored with it)
		// couldn't be loaded from a client.
		flags = btypes.BlockDataFlagPayload | btypes.BlockDataFlagBal
	}
	if flags == 0 {
		return result, nil
	}

	blockData, err := blockdb.GlobalBlockDb.GetBlock(ctx, uint64(slot), blockroot[:], flags,
		func(version uint64, block []byte) (any, error) {
			return beacon.UnmarshalSignedBeaconBlockSSZ(bs.beaconIndexer.GetDynSSZ(), version, block)
		}, func(version uint64, payload []byte) (any, error) {
			return beacon.UnmarshalVersionedSignedExecutionPayloadEnvelopeSSZ(bs.beaconIndexer.GetDynSSZ(), version, payload)
		})
	if err != nil || blockData == nil {
		return result, err
	}

	// Build the response when no client had the block.
	if result == nil {
		if blockData.Body == nil {
			return nil, nil
		}

		block, ok := blockData.Body.(*all.SignedBeaconBlock)
		if !ok {
			return nil, fmt.Errorf("unexpected block type %T loaded from blockdb", blockData.Body)
		}

		if header == nil && len(blockData.HeaderData) > 0 {
			header = &phase0.SignedBeaconBlockHeader{}
			if err := header.UnmarshalSSZ(blockData.HeaderData); err != nil {
				return nil, fmt.Errorf("failed to decode block header from blockdb: %w", err)
			}
		}

		result = &CombinedBlockResponse{
			Root:     blockroot,
			Header:   header,
			Block:    block,
			Orphaned: false,
		}
	}

	// Fill in the payload if we received one and don't have it yet.
	if result.Payload == nil && blockData.Payload != nil {
		payload, ok := blockData.Payload.(*all.SignedExecutionPayloadEnvelope)
		if !ok {
			return result, fmt.Errorf("unexpected payload type %T loaded from blockdb", blockData.Payload)
		}
		result.Payload = payload
	}

	// Fill in the BAL if we received one and don't have it yet.
	if len(result.BlockAccessList) == 0 && blockData.BalVersion != 0 && len(blockData.BalData) > 0 {
		if bal, err := beacon.UnmarshalBlockAccessList(blockData.BalVersion, blockData.BalData); err == nil {
			result.BlockAccessList = bal
		}
	}

	return result, nil
}

// populateBlockAccessList fills result.BlockAccessList for Gloas+ blocks.
// Prefers the envelope's in-payload BAL, falling back to the BAL preserved
// in blockdb when the node has pruned it (BAL is ephemeral on nodes but
// stored forever in blockdb — see indexer/beacon/block.go writeToBlockDb).
func (bs *ChainService) populateBlockAccessList(ctx context.Context, result *CombinedBlockResponse) {
	if result == nil || result.Block == nil || result.Block.Version < spec.DataVersionGloas {
		return
	}
	if len(result.BlockAccessList) > 0 {
		return
	}

	if result.Payload != nil && result.Payload.Message != nil && result.Payload.Message.Payload != nil {
		if bal := []byte(result.Payload.Message.Payload.BlockAccessList); len(bal) > 0 {
			result.BlockAccessList = bal
			return
		}
	}

	if blockdb.GlobalBlockDb == nil || result.Header == nil {
		return
	}

	blockData, err := blockdb.GlobalBlockDb.GetBlock(ctx, uint64(result.Header.Message.Slot), result.Root[:],
		btypes.BlockDataFlagBal, nil, nil)
	if err != nil || blockData == nil || blockData.BalVersion == 0 || len(blockData.BalData) == 0 {
		return
	}

	bal, err := beacon.UnmarshalBlockAccessList(blockData.BalVersion, blockData.BalData)
	if err != nil {
		logrus.WithError(err).Debugf("failed to decode BAL from blockdb for block 0x%x", result.Root[:])
		return
	}
	result.BlockAccessList = bal
}

// GetBlobSidecarsByBlockRoot retrieves the blob sidecars for a given block root.
// It first tries to find a client that has the block root in its cache, and if not found,
// it falls back to a random ready client. It then retrieves the blob sidecars for the block root
// and returns them.
func (bs *ChainService) GetBlobSidecarsByBlockRoot(ctx context.Context, blockroot []byte) ([]*deneb.BlobSidecar, error) {
	client := bs.beaconIndexer.GetReadyClientByBlockRoot(phase0.Root(blockroot), true)
	if client == nil {
		return nil, fmt.Errorf("no clients available")
	}

	return client.GetClient().GetRPCClient().GetBlobSidecarsByBlockroot(ctx, blockroot)
}

// getPayloadStatus returns the payload status for a Gloas+ block, comparing
// the committed BlockHash (from the bid) against the next canonical child's
// bid.parent_block_hash. canonicalHead is the head as seen by the caller,
// isCanonical indicates whether the block itself is canonical relative to it.
func (bs *ChainService) getPayloadStatus(ctx context.Context, block *beacon.Block, canonicalHead *beacon.Block, isCanonical bool) dbtypes.PayloadStatus {
	chainState := bs.consensusPool.GetChainState()
	if !chainState.IsEip7732Enabled(chainState.EpochOfSlot(block.Slot)) {
		return dbtypes.PayloadStatusCanonical
	}

	blockIndex := block.GetBlockIndex(ctx)
	if blockIndex == nil || bytes.Equal(blockIndex.ExecutionHash[:], zeroExecHash[:]) {
		return dbtypes.PayloadStatusMissing
	}

	childBlocks := bs.beaconIndexer.GetBlockByParentRoot(block.Root)
	hasCanonicalChild := false
	for _, child := range childBlocks {
		childIndex := child.GetBlockIndex(ctx)
		if childIndex == nil {
			continue
		}
		if !bs.beaconIndexer.IsCanonicalBlockByHead(child, canonicalHead) {
			continue
		}
		hasCanonicalChild = true
		if bytes.Equal(childIndex.ExecutionParentHash[:], blockIndex.ExecutionHash[:]) {
			return dbtypes.PayloadStatusCanonical
		}
	}

	if !hasCanonicalChild && isCanonical {
		// chain tip: no canonical successor exists yet that could reference the
		// payload - treat a present payload as canonical (pending)
		if block.HasExecutionPayload() {
			return dbtypes.PayloadStatusCanonical
		}
		return dbtypes.PayloadStatusMissing
	}

	if block.HasExecutionPayload() {
		return dbtypes.PayloadStatusOrphaned
	}
	return dbtypes.PayloadStatusMissing
}

// GetDbBlocksForSlots retrieves blocks for a range of slots from cache & database.
// The firstSlot parameter specifies the starting slot.
// The slotLimit parameter limits the number of slots to retrieve.
// The withMissing parameter indicates whether to include missing blocks.
// The withOrphaned parameter indicates whether to include orphaned blocks.
// The returned slice contains the retrieved blocks.
func (bs *ChainService) GetDbBlocksForSlots(ctx context.Context, firstSlot uint64, slotLimit uint32, withMissing bool, withOrphaned bool) []*dbtypes.Slot {
	resBlocks := make([]*dbtypes.Slot, 0)

	chainState := bs.consensusPool.GetChainState()
	finalizedEpoch, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	prunedSlot := chainState.EpochToSlot(prunedEpoch)
	finalizedSlot := chainState.EpochToSlot(finalizedEpoch)

	var lastSlot uint64
	if firstSlot > uint64(slotLimit) {
		lastSlot = firstSlot - uint64(slotLimit)
	} else {
		lastSlot = 0
	}

	var proposerAssignments map[phase0.Slot]phase0.ValidatorIndex
	proposerAssignmentsEpoch := phase0.Epoch(math.MaxInt64)
	getCanonicalProposer := func(slot phase0.Slot) phase0.ValidatorIndex {
		epoch := chainState.EpochOfSlot(slot)
		if proposerAssignmentsEpoch != phase0.Epoch(math.MaxInt64) && epoch == proposerAssignmentsEpoch+1 && chainState.IsFuluEnabled(epoch) {
			// extended proposer lookahead in fulu, use the same proposer assignments as the previous epoch
		} else if epoch != proposerAssignmentsEpoch {
			assignmentsEpoch := epoch
			if epochStats := bs.beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
				if epochStatsValues := epochStats.GetValues(true); epochStatsValues != nil {
					proposerAssignments = map[phase0.Slot]phase0.ValidatorIndex{}
					for slotIdx, proposer := range epochStatsValues.ProposerDuties {
						slot := chainState.EpochToSlot(epoch) + phase0.Slot(slotIdx)
						proposerAssignments[slot] = proposer
					}
				}
			} else if epoch > 0 && chainState.IsFuluEnabled(epoch-1) {
				if epochStats := bs.beaconIndexer.GetEpochStats(epoch-1, nil); epochStats != nil {
					if epochStatsValues := epochStats.GetValues(true); epochStatsValues != nil {
						assignmentsEpoch = epoch - 1
						proposerAssignments = map[phase0.Slot]phase0.ValidatorIndex{}
						for slotIdx, proposer := range epochStatsValues.ProposerDuties {
							slot := chainState.EpochToSlot(assignmentsEpoch) + phase0.Slot(slotIdx)
							proposerAssignments[slot] = proposer
						}
					}
				}

			}
			proposerAssignmentsEpoch = assignmentsEpoch
		}

		proposer, ok := proposerAssignments[slot]
		if !ok {
			proposer = phase0.ValidatorIndex(math.MaxInt64)
		}

		return proposer
	}

	// get blocks from cache
	lastCanonicalBlock := bs.beaconIndexer.GetCanonicalHead(nil)
	slot := phase0.Slot(firstSlot)
	if slot >= prunedSlot {
		for slotIdx := int64(slot); slotIdx >= int64(prunedSlot) && slotIdx >= int64(lastSlot); slotIdx-- {
			slot = phase0.Slot(slotIdx)
			blocks := bs.beaconIndexer.GetBlocksBySlot(slot)
			for _, block := range blocks {
				isCanonical := bs.beaconIndexer.IsCanonicalBlockByHead(block, lastCanonicalBlock)
				payloadStatus := bs.getPayloadStatus(ctx, block, lastCanonicalBlock, isCanonical)
				if isCanonical {
					lastCanonicalBlock = block
				}
				if !withOrphaned && !isCanonical {
					continue
				}
				dbBlock := block.GetDbBlock(bs.beaconIndexer, isCanonical)
				if dbBlock != nil {
					dbBlock.PayloadStatus = payloadStatus
					resBlocks = append(resBlocks, dbBlock)
				}
			}

			if withMissing {
				hasCanonicalProposer := false
				canonicalProposer := getCanonicalProposer(slot)

				if len(blocks) > 0 {
					if proposerAssignments == nil {
						hasCanonicalProposer = true
					} else {
						for _, block := range blocks {
							header := block.GetHeader()
							if header == nil {
								continue
							}

							if header.Message.ProposerIndex == canonicalProposer {
								hasCanonicalProposer = true
								break
							}
						}
					}
				}

				if !hasCanonicalProposer && slot > 0 {
					resBlocks = append(resBlocks, &dbtypes.Slot{
						Slot:     uint64(slot),
						Proposer: uint64(canonicalProposer),
						Status:   dbtypes.Missing,
					})
				}
			}
		}
		if slot > 0 {
			slot--
		}
	}

	// get pruned blocks from cache
	if uint64(slot) > lastSlot && slot >= finalizedSlot {
		unfinalizedLastSlot := phase0.Slot(lastSlot)
		if finalizedSlot > unfinalizedLastSlot {
			unfinalizedLastSlot = finalizedSlot
		}

		// add unfinalized blocks from cache, with block stats from db
		blockRoots := make([][]byte, 0)
		blockRootsIdx := make([]int, 0)

		for slotIdx := int64(slot); slotIdx >= int64(unfinalizedLastSlot); slotIdx-- {
			slot = phase0.Slot(slotIdx)

			blocks := bs.beaconIndexer.GetBlocksBySlot(slot)
			for _, block := range blocks {
				blockHeader := block.GetHeader()
				if blockHeader == nil {
					continue
				}

				isCanonical := bs.beaconIndexer.IsCanonicalBlockByHead(block, lastCanonicalBlock)
				payloadStatus := bs.getPayloadStatus(ctx, block, lastCanonicalBlock, isCanonical)
				if isCanonical {
					lastCanonicalBlock = block
				}

				if !withOrphaned && !isCanonical {
					continue
				}

				blockStatus := dbtypes.Canonical
				if !isCanonical {
					blockStatus = dbtypes.Orphaned
				}

				blockRoots = append(blockRoots, block.Root[:])
				blockRootsIdx = append(blockRootsIdx, len(resBlocks))
				resBlocks = append(resBlocks, &dbtypes.Slot{
					Slot:          uint64(slot),
					Proposer:      uint64(blockHeader.Message.ProposerIndex),
					Status:        blockStatus,
					PayloadStatus: payloadStatus,
				})
			}

			if withMissing {
				hasCanonicalProposer := false
				canonicalProposer := getCanonicalProposer(slot)

				if len(blocks) > 0 {
					if proposerAssignments == nil {
						hasCanonicalProposer = true
					} else {
						for _, block := range blocks {
							header := block.GetHeader()
							if header == nil {
								continue
							}

							if header.Message.ProposerIndex == canonicalProposer {
								hasCanonicalProposer = true
								break
							}
						}
					}
				}

				if !hasCanonicalProposer && slot > 0 {
					resBlocks = append(resBlocks, &dbtypes.Slot{
						Slot:     uint64(slot),
						Proposer: uint64(canonicalProposer),
						Status:   dbtypes.Missing,
					})
				}
			}
		}

		// load selected blocks from db
		if len(blockRoots) > 0 {
			blockMap := db.GetSlotsByRoots(ctx, blockRoots)
			if blockMap != nil {
				for idx, blockRoot := range blockRoots {
					if dbBlock, ok := blockMap[phase0.Root(blockRoot)]; ok {
						dbBlock.Status = resBlocks[blockRootsIdx[idx]].Status
						dbBlock.PayloadStatus = resBlocks[blockRootsIdx[idx]].PayloadStatus
						resBlocks[blockRootsIdx[idx]] = dbBlock
					}
				}
			}
		}

		if slot > 0 {
			slot--
		}
	}

	// get finalized blocks from db
	if uint64(slot) > lastSlot {
		dbBlocks := db.GetSlotsRange(ctx, uint64(slot), uint64(lastSlot), withMissing, withOrphaned)
		for _, dbBlock := range dbBlocks {
			if withMissing {
				for ; uint64(slot) > dbBlock.Slot+1; slot-- {
					resBlocks = append(resBlocks, &dbtypes.Slot{
						Slot:              uint64(slot),
						Proposer:          uint64(getCanonicalProposer(slot)),
						Status:            dbtypes.Missing,
						SyncParticipation: -1,
					})
				}
			}

			if dbBlock.Block != nil {
				resBlocks = append(resBlocks, dbBlock.Block)
			} else {
				resBlocks = append(resBlocks, &dbtypes.Slot{
					Slot:     dbBlock.Slot,
					Proposer: dbBlock.Proposer,
					Status:   dbtypes.Missing,
				})
			}
			slot = phase0.Slot(dbBlock.Slot)
		}

		if withMissing {
			for ; uint64(slot) > lastSlot+1; slot-- {
				resBlocks = append(resBlocks, &dbtypes.Slot{
					Slot:              uint64(slot),
					Proposer:          uint64(getCanonicalProposer(slot)),
					Status:            dbtypes.Missing,
					SyncParticipation: -1,
				})
			}
		}
	}

	return resBlocks
}

type cachedDbBlock struct {
	slot          uint64
	proposer      uint64
	orphaned      bool
	payloadStatus dbtypes.PayloadStatus
	block         *beacon.Block
}

// GetDbBlocksByFilter retrieves a filtered range of blocks from cache & database.
// The filter parameter specifies the filter criteria.
// The pageIdx parameter specifies the page index.
// The pageSize parameter specifies the page stride; the result includes up to
// pageSize+1 blocks so callers can detect whether another page exists.
// The withScheduledCount parameter specifies the number of scheduled slots to include.
// The returned slice contains the retrieved blocks.
func (bs *ChainService) GetDbBlocksByFilter(ctx context.Context, filter *dbtypes.BlockFilter, pageIdx uint64, pageSize uint32, withScheduledCount uint64) []*dbtypes.AssignedSlot {
	cachedMatches := make([]cachedDbBlock, 0)

	chainState := bs.consensusPool.GetChainState()
	finalizedEpoch, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	prunedSlot := chainState.EpochToSlot(prunedEpoch)
	finalizedSlot := chainState.EpochToSlot(finalizedEpoch)

	currentSlot := chainState.CurrentSlot()
	startSlot := currentSlot
	if withScheduledCount > 0 {
		startSlot += phase0.Slot(withScheduledCount)
	}

	// getCanonicalProposer is a local helper function to get the canonical proposer for a given slot
	var proposerAssignments map[phase0.Slot]phase0.ValidatorIndex
	proposerAssignmentsEpoch := phase0.Epoch(math.MaxInt64)
	getCanonicalProposer := func(slot phase0.Slot) phase0.ValidatorIndex {
		epoch := chainState.EpochOfSlot(slot)
		if proposerAssignmentsEpoch != phase0.Epoch(math.MaxInt64) && epoch == proposerAssignmentsEpoch+1 && chainState.IsFuluEnabled(epoch) {
			// extended proposer lookahead in fulu, use the same proposer assignments as the previous epoch
		} else if epoch != proposerAssignmentsEpoch {
			assignmentsEpoch := epoch
			if epochStats := bs.beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
				if epochStatsValues := epochStats.GetValues(true); epochStatsValues != nil {
					proposerAssignments = map[phase0.Slot]phase0.ValidatorIndex{}
					for slotIdx, proposer := range epochStatsValues.ProposerDuties {
						slot := chainState.EpochToSlot(epoch) + phase0.Slot(slotIdx)
						proposerAssignments[slot] = proposer
					}
				}
			} else if epoch > 0 && chainState.IsFuluEnabled(epoch-1) {
				if epochStats := bs.beaconIndexer.GetEpochStats(epoch-1, nil); epochStats != nil {
					if epochStatsValues := epochStats.GetValues(true); epochStatsValues != nil {
						assignmentsEpoch = epoch - 1
						proposerAssignments = map[phase0.Slot]phase0.ValidatorIndex{}
						for slotIdx, proposer := range epochStatsValues.ProposerDuties {
							slot := chainState.EpochToSlot(assignmentsEpoch) + phase0.Slot(slotIdx)
							proposerAssignments[slot] = proposer
						}
					}
				}

			}
			proposerAssignmentsEpoch = assignmentsEpoch
		}

		proposer, ok := proposerAssignments[slot]
		if !ok {
			proposer = phase0.ValidatorIndex(math.MaxInt64)
		}

		return proposer
	}

	// Convert epoch filters to slot filters for use in DB query
	if filter.MinEpoch != nil && filter.MinSlot == nil {
		minSlot := uint64(chainState.EpochToSlot(phase0.Epoch(*filter.MinEpoch)))
		filter.MinSlot = &minSlot
	}
	if filter.MaxEpoch != nil && filter.MaxSlot == nil {
		maxSlot := uint64(chainState.EpochToSlot(phase0.Epoch(*filter.MaxEpoch+1))) - 1
		filter.MaxSlot = &maxSlot
	}

	if filter.WithPayloadMask == 0 {
		filter.WithPayloadMask = dbtypes.PayloadStatusMaskAll
	}

	// get blocks from cache
	// iterate from current slot to finalized slot
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	lastCanonicalBlock := canonicalHead

	// apply epoch filter to slot range
	cacheStartSlot := startSlot
	cacheFinalizedSlot := finalizedSlot
	if filter.MaxSlot != nil {
		maxSlotVal := phase0.Slot(*filter.MaxSlot)
		if maxSlotVal < cacheStartSlot {
			cacheStartSlot = maxSlotVal
		}
	}
	if filter.MinSlot != nil {
		minSlotVal := phase0.Slot(*filter.MinSlot)
		if minSlotVal > cacheFinalizedSlot {
			cacheFinalizedSlot = minSlotVal
		}
	}

	// point lookups can only match a known set of slots, so narrow the cache scan to
	// those instead of walking the whole unfinalized window per call. A lookup that
	// cannot match any cached block skips the scan and is left to the db query.
	skipCacheScan := false
	narrowCacheRange := func(minSlot, maxSlot phase0.Slot) {
		if maxSlot < cacheStartSlot {
			cacheStartSlot = maxSlot
		}
		if minSlot > cacheFinalizedSlot {
			cacheFinalizedSlot = minSlot
		}
	}
	if filter.Slot != nil {
		narrowCacheRange(phase0.Slot(*filter.Slot), phase0.Slot(*filter.Slot))
	}
	if len(filter.BlockRoot) > 0 {
		if len(filter.BlockRoot) != 32 {
			skipCacheScan = true
		} else if block := bs.beaconIndexer.GetBlockByRoot(phase0.Root(filter.BlockRoot)); block != nil {
			narrowCacheRange(block.Slot, block.Slot)
		} else {
			skipCacheScan = true
		}
	}
	if len(filter.BlockUids) > 0 {
		// the slot is the upper 48 bits of the block uid (see blockCache.createOrGetBlock)
		minUidSlot, maxUidSlot := phase0.Slot(math.MaxUint64), phase0.Slot(0)
		for _, blockUid := range filter.BlockUids {
			uidSlot := phase0.Slot(blockUid >> 16)
			minUidSlot = min(minUidSlot, uidSlot)
			maxUidSlot = max(maxUidSlot, uidSlot)
		}
		narrowCacheRange(minUidSlot, maxUidSlot)
	}
	if skipCacheScan {
		// start below end: the scan loop does not run
		cacheStartSlot, cacheFinalizedSlot = 0, 1
	}

	for slotIdx := int64(cacheStartSlot); slotIdx >= int64(cacheFinalizedSlot); slotIdx-- {
		slot := phase0.Slot(slotIdx)
		blocks := bs.beaconIndexer.GetBlocksBySlot(slot)
		for _, block := range blocks {
			blockHeader := block.GetHeader()
			if blockHeader == nil {
				continue
			}
			blockIndex := block.GetBlockIndex(ctx)
			if blockIndex == nil {
				continue
			}

			// filter by specific slot number
			if filter.Slot != nil {
				if uint64(block.Slot) != *filter.Slot {
					continue
				}
			}

			// filter by specific block root
			if len(filter.BlockRoot) > 0 {
				if !bytes.Equal(block.Root[:], filter.BlockRoot) {
					continue
				}
			}

			// filter by specific block UID
			if len(filter.BlockUids) > 0 {
				found := false
				for _, blockUid := range filter.BlockUids {
					if blockUid == block.BlockUID {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}

			// filter by EL block number
			if filter.EthBlockNumber != nil {
				if blockIndex.ExecutionNumber != *filter.EthBlockNumber {
					continue
				}
			}

			// filter by EL block hash
			if len(filter.EthBlockHash) > 0 {
				if !bytes.Equal(blockIndex.ExecutionHash[:], filter.EthBlockHash) {
					continue
				}
			}

			isCanonical := bs.beaconIndexer.IsCanonicalBlockByHead(block, lastCanonicalBlock)
			payloadStatus := bs.getPayloadStatus(ctx, block, lastCanonicalBlock, isCanonical)

			if isCanonical {
				lastCanonicalBlock = block
			}

			if filter.WithOrphaned != 1 {
				if filter.WithOrphaned == 0 && !isCanonical {
					// only canonical blocks, skip
					continue
				}
				if filter.WithOrphaned == 2 && isCanonical {
					// only orphaned blocks, skip
					continue
				}
			}

			if filter.WithMissing == 2 {
				// only missing blocks, skip
				continue
			}

			// filter by payload status
			if filter.WithPayloadMask&dbtypes.PayloadStatusMaskMissing == 0 && payloadStatus == dbtypes.PayloadStatusMissing {
				continue
			}
			if filter.WithPayloadMask&dbtypes.PayloadStatusMaskCanonical == 0 && payloadStatus == dbtypes.PayloadStatusCanonical {
				continue
			}
			if filter.WithPayloadMask&dbtypes.PayloadStatusMaskOrphaned == 0 && payloadStatus == dbtypes.PayloadStatusOrphaned {
				continue
			}

			// filter by graffiti
			if filter.Graffiti != "" {
				blockGraffiti := string(blockIndex.Graffiti[:])
				graffitiMatches := strings.Contains(blockGraffiti, filter.Graffiti)
				if filter.InvertGraffiti {
					// For inverted filter, include empty/null graffiti AND non-matching graffiti
					if blockGraffiti != "" && graffitiMatches {
						continue
					}
				} else {
					if !graffitiMatches {
						continue
					}
				}
			}

			// filter by extra data
			if filter.ExtraData != "" {
				blockExtraData := string(blockIndex.ExecutionExtraData)
				extraDataMatches := strings.Contains(blockExtraData, filter.ExtraData)
				if filter.InvertExtraData {
					// For inverted filter, include empty/null extra data AND non-matching extra data
					if blockExtraData != "" && extraDataMatches {
						continue
					}
				} else {
					if !extraDataMatches {
						continue
					}
				}
			}

			// filter by proposer
			proposer := uint64(blockHeader.Message.ProposerIndex)
			if filter.ProposerIndex != nil {
				if proposer != *filter.ProposerIndex {
					continue
				}
			}
			if filter.ProposerName != "" {
				proposerName := bs.validatorNames.GetValidatorNameAt(proposer, block.Slot)
				nameMatches := strings.Contains(strings.ToLower(proposerName), strings.ToLower(filter.ProposerName))
				if filter.InvertProposer {
					// For inverted filter, include empty/null names AND non-matching names
					if proposerName != "" && nameMatches {
						continue
					}
				} else {
					if !nameMatches {
						continue
					}
				}
			}

			// filter by sync participation
			if filter.MinSyncParticipation != nil || filter.MaxSyncParticipation != nil {
				syncParticipation := blockIndex.SyncParticipation
				if filter.MinSyncParticipation != nil && syncParticipation < *filter.MinSyncParticipation {
					continue
				}
				if filter.MaxSyncParticipation != nil && syncParticipation > *filter.MaxSyncParticipation {
					continue
				}
			}

			// filter by execution time
			if filter.MinExecTime != nil || filter.MaxExecTime != nil {
				maxExecTime := block.GetMaxExecutionTime()
				if filter.MinExecTime != nil && maxExecTime < *filter.MinExecTime {
					continue
				}
				if filter.MaxExecTime != nil && maxExecTime > *filter.MaxExecTime {
					continue
				}
			}

			// filter by transaction count
			if filter.MinTxCount != nil || filter.MaxTxCount != nil {
				txCount := blockIndex.EthTransactionCount
				if filter.MinTxCount != nil && txCount < *filter.MinTxCount {
					continue
				}
				if filter.MaxTxCount != nil && txCount > *filter.MaxTxCount {
					continue
				}
			}

			// filter by blob count
			if filter.MinBlobCount != nil || filter.MaxBlobCount != nil {
				blobCount := blockIndex.BlobCount
				if filter.MinBlobCount != nil && blobCount < *filter.MinBlobCount {
					continue
				}
				if filter.MaxBlobCount != nil && blobCount > *filter.MaxBlobCount {
					continue
				}
			}

			// filter by fork IDs
			if len(filter.ForkIds) > 0 {
				blockForkId := uint64(block.GetForkId())
				found := false
				for _, forkId := range filter.ForkIds {
					if blockForkId == forkId {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}

			// filter by builder index
			if filter.BuilderIndex != nil {
				builderIndex := blockIndex.BuilderIndex
				// Convert uint64 to int64 for comparison (-1 means self-built/MaxUint64)
				var builderIndexInt64 int64
				if builderIndex == math.MaxUint64 {
					builderIndexInt64 = -1
				} else {
					builderIndexInt64 = int64(builderIndex)
				}
				matches := builderIndexInt64 == *filter.BuilderIndex
				if matches == filter.InvertBuilder {
					continue
				}
			}

			// filter by build source (self-built vs builder-built); mirrors the SQL clause in db/slots.go
			if filter.WithBuilderBlock != 0 {
				isSelfBuilt := blockIndex.BuilderIndex == math.MaxUint64
				if filter.WithBuilderBlock == 1 && isSelfBuilt {
					// builder-built blocks only
					continue
				}
				if filter.WithBuilderBlock == 2 && !isSelfBuilt {
					// self-built blocks only
					continue
				}
			}

			// filter by EL block parent hash
			if len(filter.EthBlockParentHash) > 0 {
				if !bytes.Equal(blockIndex.ExecutionParentHash[:], filter.EthBlockParentHash) {
					continue
				}
			}

			// filter by gas used
			if filter.MinGasUsed != nil || filter.MaxGasUsed != nil {
				gasUsed := blockIndex.GasUsed
				if filter.MinGasUsed != nil && gasUsed < *filter.MinGasUsed {
					continue
				}
				if filter.MaxGasUsed != nil && gasUsed > *filter.MaxGasUsed {
					continue
				}
			}

			// filter by gas limit
			if filter.MinGasLimit != nil || filter.MaxGasLimit != nil {
				gasLimit := blockIndex.GasLimit
				if filter.MinGasLimit != nil && gasLimit < *filter.MinGasLimit {
					continue
				}
				if filter.MaxGasLimit != nil && gasLimit > *filter.MaxGasLimit {
					continue
				}
			}

			// filter by block size
			if filter.MinBlockSize != nil || filter.MaxBlockSize != nil {
				blockSize := blockIndex.BlockSize
				if filter.MinBlockSize != nil && blockSize < *filter.MinBlockSize {
					continue
				}
				if filter.MaxBlockSize != nil && blockSize > *filter.MaxBlockSize {
					continue
				}
			}

			cachedMatches = append(cachedMatches, cachedDbBlock{
				slot:          uint64(block.Slot),
				proposer:      uint64(blockHeader.Message.ProposerIndex),
				orphaned:      !isCanonical,
				payloadStatus: payloadStatus,
				block:         block,
			})
		}

		// reconstruct missing blocks from epoch duties
		// For slot/root filtering, we still need to check if we need missing blocks for that specific slot
		shouldCheckMissing := filter.WithMissing != 0 && filter.Graffiti == "" && filter.ExtraData == "" && filter.WithOrphaned != 2 &&
			filter.MinSyncParticipation == nil && filter.MaxSyncParticipation == nil && filter.MinExecTime == nil && filter.MaxExecTime == nil &&
			filter.MinTxCount == nil && filter.MaxTxCount == nil && filter.MinBlobCount == nil && filter.MaxBlobCount == nil && len(filter.ForkIds) == 0 &&
			filter.BuilderIndex == nil && filter.WithBuilderBlock == 0 && filter.WithPayloadMask&dbtypes.PayloadStatusMaskMissing != 0 && len(filter.EthBlockParentHash) == 0 && filter.MinGasUsed == nil &&
			filter.MaxGasUsed == nil && filter.MinGasLimit == nil && filter.MaxGasLimit == nil && filter.MinBlockSize == nil && filter.MaxBlockSize == nil &&
			filter.WithMevBlock == 0

		// If filtering by slot, only check missing for that specific slot
		if filter.Slot != nil {
			shouldCheckMissing = shouldCheckMissing && uint64(slot) == *filter.Slot
		}

		// If filtering by block root, don't check missing (missing blocks don't have roots)
		if len(filter.BlockRoot) > 0 {
			shouldCheckMissing = false
		}

		// If filtering by block UID, don't check missing (missing blocks don't have UIDs)
		if len(filter.BlockUids) > 0 {
			shouldCheckMissing = false
		}

		if shouldCheckMissing {
			hasCanonicalProposer := false
			canonicalProposer := getCanonicalProposer(slot)

			// check if canonical proposer has proposed a block
			if len(blocks) > 0 {
				if proposerAssignments == nil {
					hasCanonicalProposer = true
				} else {
					for _, block := range blocks {
						header := block.GetHeader()
						if header == nil {
							continue
						}

						if header.Message.ProposerIndex == canonicalProposer {
							hasCanonicalProposer = true
							break
						}
					}
				}
			}

			if !hasCanonicalProposer && slot > 0 {
				if filter.WithMissing == 2 && slot > currentSlot {
					continue
				}

				// filter missing blocks by proposer
				if filter.ProposerIndex != nil {
					if uint64(canonicalProposer) != *filter.ProposerIndex {
						continue
					}
				}
				if filter.ProposerName != "" {
					assignedName := bs.validatorNames.GetValidatorNameAt(uint64(canonicalProposer), slot)
					nameMatches := assignedName != "" && strings.Contains(strings.ToLower(assignedName), strings.ToLower(filter.ProposerName))
					if filter.InvertProposer {
						// For inverted filter, include empty/null names AND non-matching names
						if assignedName != "" && nameMatches {
							continue
						}
					} else {
						if !nameMatches {
							continue
						}
					}
				}

				cachedMatches = append(cachedMatches, cachedDbBlock{
					slot:     uint64(slot),
					proposer: uint64(canonicalProposer),
					block:    nil,
				})
			}
		}

		if uint64(len(cachedMatches)) > uint64(pageIdx+1)*uint64(pageSize) {
			break
		}
	}

	// select range of requested page from matches
	cachedMatchesLen := uint64(len(cachedMatches))
	cachedPages := cachedMatchesLen / uint64(pageSize)
	resBlocks := make([]*dbtypes.AssignedSlot, 0)
	resIdx := 0

	cachedStart := pageIdx * uint64(pageSize)
	cachedEnd := cachedStart + uint64(pageSize)
	if cachedEnd+1 <= cachedMatchesLen {
		cachedEnd++
	}

	// build dbtypes.Slot objects for selected cache matches
	blockRoots := make([][]byte, 0)
	blockRootsIdx := make([]int, 0)
	blockRootsCachedId := make([]uint64, 0)

	if pageIdx <= cachedPages {
		var cachedMatchesRange []cachedDbBlock
		if pageIdx == cachedPages {
			cachedMatchesRange = cachedMatches[cachedStart:]
		} else {
			cachedMatchesRange = cachedMatches[cachedStart:cachedEnd]
		}

		for cidx, block := range cachedMatchesRange {
			assignedBlock := dbtypes.AssignedSlot{
				Slot:     block.slot,
				Proposer: block.proposer,
			}
			if block.block != nil {
				if block.slot >= uint64(prunedSlot) {
					assignedBlock.Block = block.block.GetDbBlock(bs.beaconIndexer, !block.orphaned)
					assignedBlock.Block.PayloadStatus = block.payloadStatus
				} else {
					blockRoots = append(blockRoots, block.block.Root[:])
					blockRootsIdx = append(blockRootsIdx, resIdx)
					blockRootsCachedId = append(blockRootsCachedId, cachedStart+uint64(cidx))
				}
			} else {
				assignedBlock.IlCount = max(bs.beaconIndexer.GetInclusionListCount(phase0.Slot(block.slot)), 0)
			}
			resBlocks = append(resBlocks, &assignedBlock)
			resIdx++
		}
	}

	// load pruned blocks from database
	if len(blockRoots) > 0 {
		blockMap := db.GetSlotsByRoots(ctx, blockRoots)
		if blockMap != nil {
			for idx, blockRoot := range blockRoots {
				if dbBlock, ok := blockMap[phase0.Root(blockRoot)]; ok {
					cachedMatch := cachedMatches[blockRootsCachedId[idx]]

					dbBlock.Status = dbtypes.Canonical
					if cachedMatch.orphaned {
						dbBlock.Status = dbtypes.Orphaned
					}

					dbBlock.PayloadStatus = cachedMatch.payloadStatus
					resBlocks[blockRootsIdx[idx]].Block = dbBlock
				}
			}
		}
	}

	if resIdx > int(pageSize) {
		return resBlocks
	}

	// When filtering by BlockUids, remove UIDs already found in cache to avoid
	// expensive full-table DB scans for UIDs that don't exist in finalized data.
	if len(filter.BlockUids) > 0 {
		foundUids := make(map[uint64]struct{}, len(cachedMatches))
		for _, match := range cachedMatches {
			if match.block != nil {
				foundUids[match.block.BlockUID] = struct{}{}
			}
		}
		remaining := make([]uint64, 0, len(filter.BlockUids))
		for _, uid := range filter.BlockUids {
			if _, found := foundUids[uid]; !found {
				remaining = append(remaining, uid)
			}
		}
		filter.BlockUids = remaining
		if len(filter.BlockUids) == 0 {
			return resBlocks
		}
	}

	// load finalized slots from db
	dbPage := uint64(0)
	if pageIdx > cachedPages {
		dbPage = pageIdx - cachedPages
	}
	dbCacheOffset := uint64(pageSize) - (cachedMatchesLen % uint64(pageSize))
	var dbBlocks []*dbtypes.AssignedSlot
	if dbPage == 0 {
		dbBlocks = db.GetFilteredSlots(ctx, filter, uint64(finalizedSlot), 0, uint32(dbCacheOffset)+1)
	} else {
		dbBlocks = db.GetFilteredSlots(ctx, filter, uint64(finalizedSlot), (dbPage-1)*uint64(pageSize)+dbCacheOffset, pageSize+1)
	}
	resBlocks = append(resBlocks, dbBlocks...)

	return resBlocks
}

func (bs *ChainService) GetDbBlocksByParentRoot(ctx context.Context, parentRoot phase0.Root) []*dbtypes.Slot {
	parentBlock := bs.beaconIndexer.GetBlockByRoot(parentRoot)
	cachedMatches := bs.beaconIndexer.GetBlockByParentRoot(parentRoot)
	resBlocks := make([]*dbtypes.Slot, len(cachedMatches))
	for idx, block := range cachedMatches {
		isCanonical := bs.beaconIndexer.IsCanonicalBlock(block, nil)
		resBlocks[idx] = block.GetDbBlock(bs.beaconIndexer, isCanonical)
	}
	if parentBlock == nil {
		resBlocks = append(resBlocks, db.GetSlotsByParentRoot(ctx, parentRoot[:])...)
	}
	return resBlocks
}

func (bs *ChainService) CheckBlockOrphanedStatus(ctx context.Context, blockRoot phase0.Root) dbtypes.SlotStatus {
	cachedBlock := bs.beaconIndexer.GetBlockByRoot(blockRoot)
	if cachedBlock != nil {
		if bs.beaconIndexer.IsCanonicalBlock(cachedBlock, nil) {
			return dbtypes.Canonical
		} else {
			return dbtypes.Orphaned
		}
	}
	dbRefs := db.GetSlotStatus(ctx, [][]byte{blockRoot[:]})
	if len(dbRefs) > 0 {
		return dbRefs[0].Status
	}

	return dbtypes.Missing
}

func (bs *ChainService) GetHighestElBlockNumber(ctx context.Context, overrideForkId *beacon.ForkKey) uint64 {
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(overrideForkId)
	for {
		if canonicalHead == nil {
			break
		}
		// In Gloas/ePBS the execution payload is decoupled from the beacon block and may not be
		// revealed yet for the most recent canonical head(s), in which case ExecutionNumber is 0.
		// Walk back to the latest block that actually carries an execution number.
		if blockIndex := canonicalHead.GetBlockIndex(ctx); blockIndex != nil && blockIndex.ExecutionNumber > 0 {
			return blockIndex.ExecutionNumber
		}

		parentRoot := canonicalHead.GetParentRoot()
		if parentRoot == nil {
			break
		}

		canonicalHead = bs.beaconIndexer.GetBlockByRoot(*parentRoot)
		if canonicalHead == nil || canonicalHead.Slot == 0 {
			break
		}
	}

	return 0
}

// GetBlockSlotsByRoots resolves the slots of the blocks with the given roots:
// from the cache for unfinalized blocks, with one query for the rest. Roots of
// unknown blocks are left out.
func (bs *ChainService) GetBlockSlotsByRoots(ctx context.Context, roots []phase0.Root) map[phase0.Root]phase0.Slot {
	slots := make(map[phase0.Root]phase0.Slot, len(roots))
	dbRoots := make([][]byte, 0, len(roots))
	for _, root := range roots {
		if _, ok := slots[root]; ok {
			continue
		}
		if block := bs.beaconIndexer.GetBlockByRoot(root); block != nil {
			slots[root] = block.Slot
			continue
		}
		dbRoots = append(dbRoots, root[:])
	}

	if len(dbRoots) > 0 {
		for root, dbBlock := range db.GetSlotsByRoots(ctx, dbRoots) {
			slots[root] = phase0.Slot(dbBlock.Slot)
		}
	}

	return slots
}
