package beacon

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/ethpandaops/dora/blockdb"
	btypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	dynssz "github.com/pk910/dynamic-ssz"
)

// Block represents a beacon block.
type Block struct {
	Root                  phase0.Root
	Slot                  phase0.Slot
	BlockUID              uint64
	dynSsz                *dynssz.DynSsz
	parentRoot            *phase0.Root
	dependentRoot         *phase0.Root
	forkId                ForkKey
	forkChecked           bool
	headerMutex           sync.Mutex
	headerChan            chan bool
	header                *all.SignedBeaconBlockHeader
	blockMutex            sync.Mutex
	blockChan             chan bool
	block                 *all.SignedBeaconBlock
	executionPayloadMutex sync.Mutex
	executionPayloadChan  chan bool
	executionPayload      *all.SignedExecutionPayloadEnvelope
	blockIndex            *BlockBodyIndex
	recvDelay             int32
	executionTimes        []ExecutionTime // execution times from snooper clients
	minExecutionTime      uint16
	maxExecutionTime      uint16
	execTimeUpdate        *time.Ticker
	executionTimesMux     sync.RWMutex
	isInFinalizedDb       bool // block is in finalized table (slots)
	isInUnfinalizedDb     bool // block is in unfinalized table (unfinalized_blocks)
	hasExecutionPayload   bool // block has an execution payload (either in cache or db)
	isPayloadOrphaned     bool // payload is orphaned (next block doesn't build on it)
	isDisposed            bool // block is disposed
	processingStatus      dbtypes.UnfinalizedBlockStatus
	seenMutex             sync.RWMutex
	seenMap               map[uint16]*Client
	processedActivity     uint8
	blockResults          [][]uint8
	blockResultsMutex     sync.Mutex
	metadataMutex         sync.RWMutex
	metadata              *BlockMetadata // aggregated slot metadata, nil while the block's slots are still collected
}

// BlockMetadata holds the index values of a block that are aggregated from the
// slot metadata (execution proofs) rather than from the block itself. The
// metadata caches set them when they drop the slots the block depends on; the
// values are persisted with the unfinalized block.
type BlockMetadata struct {
	// ProofCount is the number of execution proofs collected for the block.
	ProofCount int16
}

const (
	blockMetadataVersionV1 = 1
	blockMetadataSizeV1    = 7
	blockMetadataVersion   = 2
	blockMetadataSize      = 3
)

// encode packs the metadata as version byte followed by the proof count as
// little endian int16.
func (metadata *BlockMetadata) encode() []byte {
	buf := make([]byte, blockMetadataSize)
	buf[0] = blockMetadataVersion
	binary.LittleEndian.PutUint16(buf[1:3], uint16(metadata.ProofCount))
	return buf
}

// decodeBlockMetadata unpacks metadata written by encode, supporting both the
// current v2 encoding and legacy v1 rows.
func decodeBlockMetadata(data []byte) (*BlockMetadata, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("unsupported block metadata encoding (0 bytes)")
	}
	switch data[0] {
	case blockMetadataVersion:
		if len(data) < blockMetadataSize {
			return nil, fmt.Errorf("unsupported block metadata encoding (%d bytes)", len(data))
		}
		return &BlockMetadata{
			ProofCount: int16(binary.LittleEndian.Uint16(data[1:3])),
		}, nil
	case blockMetadataVersionV1:
		if len(data) < blockMetadataSizeV1 {
			return nil, fmt.Errorf("unsupported block metadata encoding (%d bytes)", len(data))
		}
		return &BlockMetadata{
			ProofCount: int16(binary.LittleEndian.Uint16(data[5:7])),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported block metadata encoding (%d bytes)", len(data))
	}
}

// GetMetadata returns a copy of the block's aggregated slot metadata, or nil if
// the block's slots are still being collected.
func (block *Block) GetMetadata() *BlockMetadata {
	block.metadataMutex.RLock()
	defer block.metadataMutex.RUnlock()

	if block.metadata == nil {
		return nil
	}
	metadata := *block.metadata
	return &metadata
}

// updateMetadata applies an update to the block's aggregated slot metadata,
// creating it on first use.
func (block *Block) updateMetadata(update func(metadata *BlockMetadata)) {
	block.metadataMutex.Lock()
	defer block.metadataMutex.Unlock()

	if block.metadata == nil {
		block.metadata = &BlockMetadata{}
	}
	update(block.metadata)
}

// restoreMetadata sets the metadata from its stored encoding (nil for none).
func (block *Block) restoreMetadata(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	metadata, err := decodeBlockMetadata(data)
	if err != nil {
		return err
	}

	block.metadataMutex.Lock()
	defer block.metadataMutex.Unlock()

	block.metadata = metadata
	return nil
}

// encodedMetadata returns the stored encoding of the metadata, nil for none.
func (block *Block) encodedMetadata() []byte {
	block.metadataMutex.RLock()
	defer block.metadataMutex.RUnlock()

	if block.metadata == nil {
		return nil
	}
	return block.metadata.encode()
}

// BlockBodyIndex holds important block properties that are used as index for cache lookups.
// this structure should be preserved after pruning, so the block is still identifiable.
type BlockBodyIndex struct {
	Graffiti            [32]byte
	ExecutionExtraData  []byte
	ExecutionHash       phase0.Hash32
	ExecutionParentHash phase0.Hash32
	ExecutionNumber     uint64
	SyncParticipation   float32
	EthTransactionCount uint64
	BlobCount           uint64
	BuilderIndex        uint64
	BidValue            uint64 // bid value in Gwei (0 for self-builds and pre-gloas blocks)
	GasUsed             uint64
	GasLimit            uint64
	BlockSize           uint64
}

// newBlock creates a new Block instance.
func newBlock(dynSsz *dynssz.DynSsz, root phase0.Root, slot phase0.Slot, blockUID uint64) *Block {
	return &Block{
		Root:                 root,
		Slot:                 slot,
		BlockUID:             blockUID,
		dynSsz:               dynSsz,
		seenMap:              make(map[uint16]*Client),
		headerChan:           make(chan bool),
		blockChan:            make(chan bool),
		executionPayloadChan: make(chan bool),
	}
}

func (block *Block) Dispose() {
	block.isDisposed = true
	block.header = nil
	block.block = nil
	block.blockIndex = nil
	block.seenMap = nil
}

// GetSeenBy returns a list of clients that have seen this block.
func (block *Block) GetSeenBy() []*Client {
	if block.isDisposed {
		return nil
	}

	block.seenMutex.RLock()
	defer block.seenMutex.RUnlock()

	clients := []*Client{}

	for _, client := range block.seenMap {
		clients = append(clients, client)
	}

	rand.Shuffle(len(clients), func(i, j int) {
		clients[i], clients[j] = clients[j], clients[i]
	})

	return clients
}

// SetSeenBy sets the client that has seen this block.
func (block *Block) SetSeenBy(client *Client, recvDelay int32) {
	if block.isDisposed {
		return
	}

	block.seenMutex.Lock()
	defer block.seenMutex.Unlock()

	block.seenMap[client.index] = client
	if block.recvDelay == 0 || recvDelay < block.recvDelay {
		block.recvDelay = recvDelay
	}
}

// GetHeader returns the signed beacon block header of this block.
func (block *Block) GetHeader() *all.SignedBeaconBlockHeader {
	if block.header != nil {
		return block.header
	}

	return block.header
}

// AwaitHeader waits for the signed beacon block header of this block to be available.
func (block *Block) AwaitHeader(ctx context.Context, timeout time.Duration) *all.SignedBeaconBlockHeader {
	if block.isDisposed {
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-block.headerChan:
	case <-time.After(timeout):
	case <-ctx.Done():
	}

	return block.header
}

// GetCachedBlock returns the in-memory fork-agnostic signed beacon block if
// it is currently held in the block cache. Returns nil if the body would
// only be available via a database lookup. Use this when a caller wants to
// operate purely on cached state without triggering disk I/O.
func (block *Block) GetCachedBlock() *all.SignedBeaconBlock {
	if block.isDisposed {
		return nil
	}
	return block.block
}

// GetBlock returns the fork-agnostic signed beacon block of this block.
func (block *Block) GetBlock(ctx context.Context) *all.SignedBeaconBlock {
	if block.isDisposed {
		return nil
	}

	if block.block != nil {
		return block.block
	}

	if block.isInUnfinalizedDb {
		dbBlock := db.GetUnfinalizedBlock(ctx, block.Root[:], false, true, false)
		if dbBlock != nil {
			blockBody, err := UnmarshalSignedBeaconBlockSSZ(block.dynSsz, dbBlock.BlockVer, dbBlock.BlockSSZ)
			if err == nil {
				return blockBody
			}
		}
	}

	return nil
}

// AwaitBlock waits for the fork-agnostic signed beacon block of this block
// to be available.
func (block *Block) AwaitBlock(ctx context.Context, timeout time.Duration) *all.SignedBeaconBlock {
	if block.isDisposed {
		return nil
	}

	if block.block != nil {
		return block.block
	}

	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-block.blockChan:
	case <-time.After(timeout):
	case <-ctx.Done():
	}

	return block.block
}

// GetExecutionPayload returns the execution payload of this block.
func (block *Block) GetExecutionPayload(ctx context.Context) *all.SignedExecutionPayloadEnvelope {
	if block.executionPayload != nil {
		return block.executionPayload
	}

	if block.hasExecutionPayload && block.isInUnfinalizedDb {
		dbBlock := db.GetUnfinalizedBlock(ctx, block.Root[:], false, false, true)
		if dbBlock != nil {
			payload, err := UnmarshalVersionedSignedExecutionPayloadEnvelopeSSZ(block.dynSsz, dbBlock.PayloadVer, dbBlock.PayloadSSZ)
			if err == nil {
				return payload
			}
		}
	}

	return nil
}

// AwaitExecutionPayload waits for the execution payload of this block to be available.
func (block *Block) AwaitExecutionPayload(ctx context.Context, timeout time.Duration) *all.SignedExecutionPayloadEnvelope {
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-block.executionPayloadChan:
	case <-time.After(timeout):
	case <-ctx.Done():
	}

	return block.executionPayload
}

// HasExecutionPayload returns true if this block has an execution payload.
func (block *Block) HasExecutionPayload() bool {
	return block.hasExecutionPayload
}

// GetParentRoot returns the parent root of this block.
func (block *Block) GetParentRoot() *phase0.Root {
	if block.isDisposed {
		return nil
	}

	if block.parentRoot != nil {
		return block.parentRoot
	}

	if block.header == nil {
		return nil
	}

	return &block.header.Message.ParentRoot
}

// SetHeader sets the signed beacon block header of this block.
func (block *Block) SetHeader(header *all.SignedBeaconBlockHeader) {
	if block.isDisposed {
		return
	}

	block.header = header
	if header != nil {
		close(block.headerChan)
	}
}

// EnsureHeader ensures that the signed beacon block header of this block is available.
func (block *Block) EnsureHeader(loadHeader func() (*all.SignedBeaconBlockHeader, error)) error {
	if block.isDisposed || block.header != nil {
		return nil
	}

	if block.isInUnfinalizedDb || block.isInFinalizedDb {
		return nil
	}

	block.headerMutex.Lock()
	defer block.headerMutex.Unlock()

	if block.header != nil {
		return nil
	}

	header, err := loadHeader()
	if err != nil {
		return err
	}

	if header == nil {
		return fmt.Errorf("block header not available")
	}

	block.header = header
	close(block.headerChan)

	return nil
}

// SetBlock sets the fork-agnostic signed beacon block of this block.
func (block *Block) SetBlock(body *all.SignedBeaconBlock) {
	if block.isDisposed {
		return
	}

	block.setBlockIndex(body, nil)
	block.block = body

	if block.blockChan != nil {
		close(block.blockChan)
		block.blockChan = nil
	}
}

// EnsureBlock ensures that the fork-agnostic signed beacon block of this
// block is available.
func (block *Block) EnsureBlock(loadBlock func() (*all.SignedBeaconBlock, error)) (bool, error) {
	if block.isDisposed || block.block != nil {
		return false, nil
	}

	if block.isInUnfinalizedDb || block.isInFinalizedDb {
		return false, nil
	}

	block.blockMutex.Lock()
	defer block.blockMutex.Unlock()

	if block.block != nil {
		return false, nil
	}

	blockBody, err := loadBlock()
	if err != nil {
		return false, err
	}

	if blockBody == nil {
		// a missing body (e.g. 404 from a load balanced client) must not be treated as a loaded block,
		// otherwise fork detection runs on a block that can never be persisted
		return false, fmt.Errorf("block body not available")
	}

	block.setBlockIndex(blockBody, nil)
	block.block = blockBody
	if block.blockChan != nil {
		close(block.blockChan)
		block.blockChan = nil
	}

	return true, nil
}

// SetExecutionPayload sets the execution payload of this block.
func (block *Block) SetExecutionPayload(payload *all.SignedExecutionPayloadEnvelope) {
	block.setBlockIndex(block.block, payload)
	block.executionPayload = payload
	block.hasExecutionPayload = true

	if block.executionPayloadChan != nil {
		close(block.executionPayloadChan)
		block.executionPayloadChan = nil
	}
}

// EnsureExecutionPayload ensures that the execution payload of this block is available.
func (block *Block) EnsureExecutionPayload(loadExecutionPayload func() (*all.SignedExecutionPayloadEnvelope, error)) (bool, error) {
	if block.executionPayload != nil {
		return false, nil
	}

	if block.hasExecutionPayload {
		return false, nil
	}

	block.executionPayloadMutex.Lock()
	defer block.executionPayloadMutex.Unlock()

	if block.executionPayload != nil {
		return false, nil
	}

	payload, err := loadExecutionPayload()
	if err != nil {
		return false, err
	}

	if payload == nil {
		return false, nil
	}

	block.setBlockIndex(block.block, payload)
	block.executionPayload = payload
	block.hasExecutionPayload = true
	if block.executionPayloadChan != nil {
		close(block.executionPayloadChan)
		block.executionPayloadChan = nil
	}

	return true, nil
}

// setBlockIndex sets the block index of this block.
func (block *Block) setBlockIndex(body *all.SignedBeaconBlock, payload *all.SignedExecutionPayloadEnvelope) {
	if body == nil || body.Message == nil || body.Message.Body == nil {
		return
	}

	if payload == nil && block.executionPayload != nil {
		payload = block.executionPayload
	}

	blockIndex := block.blockIndex
	if blockIndex == nil {
		blockIndex = &BlockBodyIndex{}
	}

	bbody := body.Message.Body
	blockIndex.Graffiti = bbody.Graffiti

	// Post-Gloas the blob commitments come from the bid, but the blobs themselves only
	// propagate alongside the payload - without a revealed payload the block carries no blobs.
	if bbody.Version >= spec.DataVersionGloas && payload == nil {
		blockIndex.BlobCount = 0
	} else {
		blockIndex.BlobCount = uint64(len(utils.BlockBodyBlobCommitments(bbody)))
	}

	if extra, err := getBlockExecutionExtraData(body); err == nil {
		blockIndex.ExecutionExtraData = extra
	}

	if builderIndex, err := getBlockPayloadBuilderIndex(body); err == nil {
		blockIndex.BuilderIndex = uint64(builderIndex)
	} else {
		blockIndex.BuilderIndex = math.MaxUint64
	}

	if bidValue, err := getBlockPayloadBidValue(body); err == nil {
		blockIndex.BidValue = uint64(bidValue)
	}

	if parentHash, err := getBlockExecutionParentHash(body); err == nil {
		blockIndex.ExecutionParentHash = parentHash
	}

	if blockHash, err := getBlockExecutionBlockHash(body); err == nil {
		blockIndex.ExecutionHash = blockHash
	}

	if bbody.ExecutionPayload != nil {
		ep := bbody.ExecutionPayload
		blockIndex.ExecutionNumber = ep.BlockNumber
		blockIndex.EthTransactionCount = uint64(len(ep.Transactions))
		blockIndex.GasUsed = ep.GasUsed
		blockIndex.GasLimit = ep.GasLimit
	}

	if payload != nil && payload.Message != nil && payload.Message.Payload != nil {
		blockIndex.ExecutionHash = payload.Message.Payload.BlockHash
		blockIndex.ExecutionNumber = payload.Message.Payload.BlockNumber
		blockIndex.ExecutionParentHash = payload.Message.Payload.ParentHash
		blockIndex.EthTransactionCount = uint64(len(payload.Message.Payload.Transactions))
		blockIndex.GasUsed = payload.Message.Payload.GasUsed
		blockIndex.GasLimit = payload.Message.Payload.GasLimit
		blockIndex.ExecutionExtraData = payload.Message.Payload.ExtraData
	}

	if blockSize, err := getBlockSize(block.dynSsz, body); err == nil {
		blockIndex.BlockSize = uint64(blockSize)
	}

	if sa := bbody.SyncAggregate; sa != nil {
		assignedCount := len(sa.SyncCommitteeBits) * 8
		votedCount := 0
		for i := 0; i < assignedCount; i++ {
			if utils.BitAtVector(sa.SyncCommitteeBits, i) {
				votedCount++
			}
		}
		if assignedCount > 0 {
			blockIndex.SyncParticipation = float32(votedCount) / float32(assignedCount)
		}
	}

	block.blockIndex = blockIndex
}

// GetBlockIndex returns the block index of this block.
func (block *Block) GetBlockIndex(ctx context.Context) *BlockBodyIndex {
	if block.isDisposed {
		return nil
	}

	if block.blockIndex != nil {
		return block.blockIndex
	}

	blockBody := block.GetBlock(ctx)
	if blockBody != nil {
		block.setBlockIndex(blockBody, block.GetExecutionPayload(ctx))
	}

	return block.blockIndex
}

// buildUnfinalizedBlock builds an unfinalized block from the block data.
func (block *Block) buildUnfinalizedBlock(ctx context.Context, compress bool) (*dbtypes.UnfinalizedBlock, error) {
	if block.isDisposed {
		return nil, fmt.Errorf("block is disposed")
	}

	headerVer, headerSSZ, err := MarshalSignedBeaconBlockHeaderSSZ(block.header)
	if err != nil {
		return nil, fmt.Errorf("marshal header ssz failed: %v", err)
	}

	blockVer, blockSSZ, err := MarshalSignedBeaconBlockSSZ(block.dynSsz, block.GetBlock(ctx), compress, false)
	if err != nil {
		return nil, fmt.Errorf("marshal block ssz failed: %v", err)
	}

	execTimesSSZ, err := block.dynSsz.MarshalSSZ(block.executionTimes)
	if err != nil {
		return nil, fmt.Errorf("marshal exec times ssz failed: %v", err)
	}

	unfinalizedBlock := &dbtypes.UnfinalizedBlock{
		Root:        block.Root[:],
		Slot:        uint64(block.Slot),
		HeaderVer:   headerVer,
		HeaderSSZ:   headerSSZ,
		BlockVer:    blockVer,
		BlockSSZ:    blockSSZ,
		Status:      0,
		ForkId:      uint64(block.forkId),
		RecvDelay:   block.recvDelay,
		MinExecTime: uint32(block.minExecutionTime),
		MaxExecTime: uint32(block.maxExecutionTime),
		ExecTimes:   execTimesSSZ,
		BlockUid:    block.BlockUID,
		Metadata:    block.encodedMetadata(),
	}

	if block.executionPayload != nil {
		payloadVer, payloadSSZ, err := MarshalVersionedSignedExecutionPayloadEnvelopeSSZ(block.dynSsz, block.executionPayload, compress)
		if err != nil {
			return nil, fmt.Errorf("marshal execution payload ssz failed: %v", err)
		}
		unfinalizedBlock.PayloadVer = payloadVer
		unfinalizedBlock.PayloadSSZ = payloadSSZ
	}

	return unfinalizedBlock, nil
}

// buildOrphanedBlock builds an orphaned block from the block data.
func (block *Block) buildOrphanedBlock(ctx context.Context, compress bool) (*dbtypes.OrphanedBlock, error) {
	if block.isDisposed {
		return nil, fmt.Errorf("block is disposed")
	}

	headerVer, headerSSZ, err := MarshalSignedBeaconBlockHeaderSSZ(block.header)
	if err != nil {
		return nil, fmt.Errorf("marshal header ssz failed: %v", err)
	}

	blockVer, blockSSZ, err := MarshalSignedBeaconBlockSSZ(block.dynSsz, block.GetBlock(ctx), compress, false)
	if err != nil {
		return nil, fmt.Errorf("marshal block ssz failed: %v", err)
	}

	orphanedBlock := &dbtypes.OrphanedBlock{
		Root:      block.Root[:],
		HeaderVer: headerVer,
		HeaderSSZ: headerSSZ,
		BlockVer:  blockVer,
		BlockSSZ:  blockSSZ,
		BlockUid:  block.BlockUID,
	}

	if block.executionPayload != nil {
		payloadVer, payloadSSZ, err := MarshalVersionedSignedExecutionPayloadEnvelopeSSZ(block.dynSsz, block.executionPayload, compress)
		if err != nil {
			return nil, fmt.Errorf("marshal execution payload ssz failed: %v", err)
		}
		orphanedBlock.PayloadVer = payloadVer
		orphanedBlock.PayloadSSZ = payloadSSZ
	}

	return orphanedBlock, nil
}

func (block *Block) writeToBlockDb(ctx context.Context) error {
	if block.isDisposed || block.header == nil || block.block == nil || blockdb.GlobalBlockDb == nil {
		return nil
	}

	_, _, err := blockdb.GlobalBlockDb.AddBlockWithCallback(ctx, uint64(block.Slot), block.Root[:], func() (*btypes.BlockData, error) {
		headerVer, headerSSZ, err := MarshalSignedBeaconBlockHeaderSSZ(block.header)
		if err != nil {
			return nil, fmt.Errorf("marshal header ssz failed: %v", err)
		}

		version, ssz, err := MarshalSignedBeaconBlockSSZ(block.dynSsz, block.block, true, false)
		if err != nil {
			return nil, fmt.Errorf("error marshalling block %v: %v", block.Root.String(), err)
		}

		data := &btypes.BlockData{
			HeaderVersion: headerVer,
			HeaderData:    headerSSZ,
			BodyVersion:   version,
			BodyData:      ssz,
		}

		// Gloas+: persist the execution payload envelope and the BAL separately.
		// The BAL is pruned from nodes after a few days, so we store it with a
		// dedicated version/data pair — the blockdb write guard then protects a
		// previously stored BAL from being overwritten when the payload is later
		// re-delivered with an empty BAL.
		if block.executionPayload != nil {
			payloadVer, payloadSSZ, err := MarshalVersionedSignedExecutionPayloadEnvelopeSSZ(block.dynSsz, block.executionPayload, true)
			if err != nil {
				return nil, fmt.Errorf("marshal execution payload ssz failed: %v", err)
			}
			data.PayloadVersion = payloadVer
			data.PayloadData = payloadSSZ

			if msg := block.executionPayload.Message; msg != nil && msg.Payload != nil {
				balVer, balData, err := MarshalBlockAccessList(msg.Payload.BlockAccessList, true)
				if err != nil {
					return nil, fmt.Errorf("marshal block access list failed: %v", err)
				}
				data.BalVersion = balVer
				data.BalData = balData
			}
		}

		return data, nil
	})
	if err != nil {
		return fmt.Errorf("error adding block %v to blockdb: %v", block.Root.String(), err)
	}

	return nil
}

// unpruneBlockBody retrieves the block body from the database if it is not already present.
func (block *Block) unpruneBlockBody(ctx context.Context) {
	if block.isDisposed || block.block != nil || !block.isInUnfinalizedDb {
		return
	}

	dbBlock := db.GetUnfinalizedBlock(ctx, block.Root[:], false, true, true)
	if dbBlock != nil {
		block.block, _ = UnmarshalSignedBeaconBlockSSZ(block.dynSsz, dbBlock.BlockVer, dbBlock.BlockSSZ)
		if len(dbBlock.PayloadSSZ) > 0 {
			block.executionPayload, _ = UnmarshalVersionedSignedExecutionPayloadEnvelopeSSZ(block.dynSsz, dbBlock.PayloadVer, dbBlock.PayloadSSZ)
		}
	}
}

// GetDbBlock returns the database representation of this block.
func (block *Block) GetDbBlock(indexer *Indexer, isCanonical bool) *dbtypes.Slot {
	if block.isDisposed {
		return nil
	}

	var epochStats *EpochStats
	chainState := indexer.consensusPool.GetChainState()
	if dependentBlock := indexer.blockCache.getDependentBlock(chainState, block, nil); dependentBlock != nil {
		epochStats = indexer.epochCache.getEpochStats(chainState.EpochOfSlot(block.Slot), dependentBlock.Root)
	}

	// Resolve the Gloas builder-payment quorum weight live for canonical blocks so the value shows
	// on lists/detail before the slot is written to the db by finalization/pruning/sync. Epoch votes
	// are cached, so this is cheap on repeat lookups within an epoch.
	var payment *builderPaymentInfo
	if isCanonical && epochStats != nil {
		epoch := chainState.EpochOfSlot(block.Slot)
		if chainState.IsEip7732Enabled(epoch) {
			epochVotes := epochStats.GetEpochVotes(indexer, nil)
			base := indexer.dbWriter.resolveBuilderPaymentBase(epoch, epochStats)
			payment = indexer.dbWriter.builderPaymentForSlot(block.Slot, epochVotes, base)
		}
	}

	dbBlock := indexer.dbWriter.buildDbBlock(block, epochStats, nil, payment)
	if dbBlock == nil {
		return nil
	}

	if !isCanonical {
		dbBlock.Status = dbtypes.Orphaned
	}

	// an unknown slot metadata value only tells the slots upsert to keep the
	// stored one; for display it is nothing
	if dbBlock.ProofCount == dbtypes.MetadataUnknown {
		dbBlock.ProofCount = 0
	}

	return dbBlock
}

// GetDbDeposits returns the database representation of the deposits in this block.
func (block *Block) GetDbDeposits(indexer *Indexer, depositIndex *uint64, isCanonical bool) []*dbtypes.Deposit {
	if block.isDisposed {
		return nil
	}

	dbDeposits := indexer.dbWriter.buildDbDeposits(block, depositIndex, !isCanonical, nil)
	dbDeposits = append(dbDeposits, indexer.dbWriter.buildDbDepositRequests(block, !isCanonical, nil)...)

	return dbDeposits
}

// GetDbVoluntaryExits returns the database representation of the voluntary exits in this block.
func (block *Block) GetDbVoluntaryExits(indexer *Indexer, isCanonical bool) []*dbtypes.VoluntaryExit {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbVoluntaryExits(block, !isCanonical, nil)
}

// GetDbWithdrawals returns the database representation of the withdrawals in this block.
func (block *Block) GetDbWithdrawals(indexer *Indexer, isCanonical bool) []*dbtypes.Withdrawal {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbWithdrawals(block, !isCanonical, nil, nil, nil)
}

// GetDbSlashings returns the database representation of the slashings in this block.
func (block *Block) GetDbSlashings(indexer *Indexer, isCanonical bool) []*dbtypes.Slashing {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbSlashings(block, !isCanonical, nil)
}

// GetDbWithdrawalRequests returns the database representation of the withdrawal requests in this block.
func (block *Block) GetDbWithdrawalRequests(indexer *Indexer, isCanonical bool) []*dbtypes.WithdrawalRequest {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbWithdrawalRequests(block, !isCanonical, nil, nil)
}

// GetDbConsolidationRequests returns the database representation of the consolidation requests in this block.
func (block *Block) GetDbConsolidationRequests(indexer *Indexer, isCanonical bool) []*dbtypes.ConsolidationRequest {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbConsolidationRequests(block, !isCanonical, nil, nil)
}

// GetDbBuilderDeposits returns the database representation of the builder deposit requests in this block.
func (block *Block) GetDbBuilderDeposits(indexer *Indexer, isCanonical bool) []*dbtypes.BuilderDeposit {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbBuilderDeposits(block, !isCanonical, nil, nil)
}

// GetDbBuilderExits returns the database representation of the builder exit requests in this block.
func (block *Block) GetDbBuilderExits(indexer *Indexer, isCanonical bool) []*dbtypes.BuilderExit {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbBuilderExits(block, !isCanonical, nil)
}

// GetDbPQRegistrations returns the database representation of the EIP-8483 PQ registration requests in this block.
func (block *Block) GetDbPQRegistrations(indexer *Indexer, isCanonical bool) []*dbtypes.PQRegistration {
	if block.isDisposed {
		return nil
	}

	return indexer.dbWriter.buildDbPQRegistrations(block, !isCanonical, nil, nil)
}

// GetForkId returns the fork ID of this block.
func (block *Block) GetForkId() ForkKey {
	return block.forkId
}

// AddExecutionTime adds an execution time to this block
func (block *Block) AddExecutionTime(ctx context.Context, execTime ExecutionTime) {
	block.executionTimesMux.Lock()
	defer block.executionTimesMux.Unlock()

	// Check if we already have an entry for this client type
	for i := range block.executionTimes {
		existingExecTime := &block.executionTimes[i]
		if existingExecTime.ClientType == execTime.ClientType {
			// Update existing entry with min/max and increment count
			if execTime.MinTime < existingExecTime.MinTime {
				existingExecTime.MinTime = execTime.MinTime
				if block.minExecutionTime == 0 || execTime.MinTime < block.minExecutionTime {
					block.minExecutionTime = execTime.MinTime
				}
			}
			if execTime.MaxTime > existingExecTime.MaxTime {
				existingExecTime.MaxTime = execTime.MaxTime
				if block.maxExecutionTime == 0 || execTime.MaxTime > block.maxExecutionTime {
					block.maxExecutionTime = execTime.MaxTime
				}
			}
			existingExecTime.AvgTime = (existingExecTime.AvgTime*existingExecTime.Count + execTime.AvgTime) / (existingExecTime.Count + 1)
			existingExecTime.Count += execTime.Count
			return
		}
	}

	// Add new entry
	block.executionTimes = append(block.executionTimes, execTime)

	if block.minExecutionTime == 0 || execTime.MinTime < block.minExecutionTime {
		block.minExecutionTime = execTime.MinTime
	}
	if block.maxExecutionTime == 0 || execTime.MaxTime > block.maxExecutionTime {
		block.maxExecutionTime = execTime.MaxTime
	}

	if block.execTimeUpdate == nil {
		block.execTimeUpdate = time.NewTicker(10 * time.Second)
		go func() {
			<-block.execTimeUpdate.C
			block.execTimeUpdate.Stop()
			block.execTimeUpdate = nil
			if block.isDisposed || !block.isInUnfinalizedDb {
				return
			}

			block.executionTimesMux.RLock()
			defer block.executionTimesMux.RUnlock()

			execTimesSSZ, err := block.dynSsz.MarshalSSZ(block.executionTimes)
			if err != nil {
				return
			}

			db.RunDBTransaction(func(tx *sqlx.Tx) error {
				return db.UpdateUnfinalizedBlockExecutionTimes(ctx, tx, block.Root[:], uint32(block.minExecutionTime), uint32(block.maxExecutionTime), execTimesSSZ)
			})
		}()
	}
}

func (block *Block) restoreExecutionTimes(minExecutionTime uint16, maxExecutionTime uint16, execTimesSSZ []byte) error {
	if block.isDisposed || !block.isInUnfinalizedDb {
		return nil
	}

	block.executionTimesMux.Lock()
	defer block.executionTimesMux.Unlock()

	block.minExecutionTime = minExecutionTime
	block.maxExecutionTime = maxExecutionTime

	block.executionTimes = []ExecutionTime{}
	return block.dynSsz.UnmarshalSSZ(&block.executionTimes, execTimesSSZ)
}

// GetExecutionTimes returns a copy of the execution times for this block
func (block *Block) GetExecutionTimes() []ExecutionTime {
	block.executionTimesMux.RLock()
	defer block.executionTimesMux.RUnlock()

	if len(block.executionTimes) == 0 {
		return nil
	}

	result := make([]ExecutionTime, len(block.executionTimes))
	copy(result, block.executionTimes)
	return result
}

// GetMinExecutionTime returns the minimum execution time across all clients
func (block *Block) GetMinExecutionTime() uint32 {
	block.executionTimesMux.RLock()
	defer block.executionTimesMux.RUnlock()

	return uint32(block.minExecutionTime)
}

// GetMaxExecutionTime returns the maximum execution time across all clients
func (block *Block) GetMaxExecutionTime() uint32 {
	block.executionTimesMux.RLock()
	defer block.executionTimesMux.RUnlock()

	return uint32(block.maxExecutionTime)
}
