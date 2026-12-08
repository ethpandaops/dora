package beacon

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"

	"github.com/ethpandaops/dora/indexer/beacon/statetransition"
	"github.com/ethpandaops/dora/types"

	btypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	v1all "github.com/ethpandaops/go-eth2-client/api/v1/all"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
	dynssz "github.com/pk910/dynamic-ssz"
)

// GetDynSSZ returns the dynSsz instance used by the indexer.
func (indexer *Indexer) GetDynSSZ() *dynssz.DynSsz {
	return indexer.dynSsz
}

// GetAllClients returns a slice of all clients in the indexer.
func (indexer *Indexer) GetAllClients() []*Client {
	clients := make([]*Client, len(indexer.clients))
	copy(clients, indexer.clients)
	return clients
}

// GetReadyClientsByCheckpoint returns a slice of clients that are ready for processing based on the finalized root and preference for archive clients.
func (indexer *Indexer) GetReadyClientsByCheckpoint(finalizedEpoch phase0.Epoch, finalizedRoot phase0.Root, preferArchive bool) []*Client {
	clients := make([]*Client, 0)

	finalizedSlot := indexer.consensusPool.GetChainState().EpochToSlot(finalizedEpoch)

	for _, client := range indexer.clients {
		if client.client.GetStatus() != consensus.ClientStatusOnline {
			continue
		}

		_, root, _, _ := client.client.GetFinalityCheckpoint()
		if !bytes.Equal(root[:], finalizedRoot[:]) {
			block := indexer.blockCache.getBlockByRoot(root)
			if block == nil {
				// block is not in the cache, probably a very old block before the finalizatio checkpoint
				continue
			}

			if block.Slot < finalizedSlot {
				// block is before the finalized slot, so client is lagging behind
				continue
			}

			isInChain, _ := indexer.blockCache.getCanonicalDistance(finalizedRoot, root, 0)
			if !isInChain {
				// block is not in the canonical chain, so client is on a different fork
				continue
			}
		}

		clients = append(clients, client)
	}

	sort.Slice(clients, func(i, j int) bool {
		if preferArchive && clients[i].archive != clients[j].archive {
			return clients[i].archive
		}

		if clients[i].priority != clients[j].priority {
			return clients[i].priority > clients[j].priority
		}

		return rand.IntN(2) == 0
	})

	return clients
}

// GetReadyClientsByBlockRoot returns a slice of clients that are ready for requests for the chain including the block root and preference for archive clients.
func (indexer *Indexer) GetReadyClientsByBlockRoot(blockRoot phase0.Root, preferArchive bool) []*Client {
	clients := make([]*Client, 0)

	for _, client := range indexer.clients {
		if client.client.GetStatus() != consensus.ClientStatusOnline {
			continue
		}

		_, root := client.client.GetLastHead()
		if indexer.blockCache.isCanonicalBlock(blockRoot, root) {
			clients = append(clients, client)
		}
	}

	sort.Slice(clients, func(i, j int) bool {
		if preferArchive && clients[i].archive != clients[j].archive {
			return clients[i].archive
		}

		if clients[i].priority != clients[j].priority {
			return clients[i].priority > clients[j].priority
		}

		return rand.IntN(2) == 0
	})

	return clients
}

// GetReadyClientByBlockRoot returns a single client that is ready for requests for the chain including the block root and preference for archive clients.
func (indexer *Indexer) GetReadyClientByBlockRoot(blockRoot phase0.Root, preferArchive bool) *Client {
	clients := indexer.GetReadyClientsByBlockRoot(blockRoot, preferArchive)
	if len(clients) > 0 {
		return clients[0]
	}

	return nil
}

// GetReadyClients returns a slice of clients that are on the finalized chain and preference for archive clients.
func (indexer *Indexer) GetReadyClients(preferArchive bool) []*Client {
	finalizedEpoch, finalizedRoot := indexer.consensusPool.GetChainState().GetFinalizedCheckpoint()
	clients := indexer.GetReadyClientsByCheckpoint(finalizedEpoch, finalizedRoot, preferArchive)
	if len(clients) == 0 {
		clients = indexer.GetReadyClientsByCheckpoint(finalizedEpoch, consensus.NullRoot, preferArchive)
	}
	return clients
}

// GetReadyClient returns a single client that is on the finalized chain and preference for archive clients.
func (indexer *Indexer) GetReadyClient(preferArchive bool) *Client {
	clients := indexer.GetReadyClients(preferArchive)
	if len(clients) > 0 {
		return clients[0]
	}

	return nil
}

// GetBlockCacheState returns the state of the block cache, including the last finalized epoch and the last pruned epoch.
// this represents the internal cache state and might be behind the actual finalization checkpoint.
func (indexer *Indexer) GetBlockCacheState() (finalizedEpoch phase0.Epoch, prunedEpoch phase0.Epoch) {
	return indexer.lastFinalizedEpoch, indexer.lastPrunedEpoch
}

// GetSynchronizerState returns the state of the synchronizer, including whether it is running and the current epoch.
func (indexer *Indexer) GetSynchronizerState() (running bool, syncHead phase0.Epoch) {
	if indexer.synchronizer == nil {
		return false, 0
	}

	return indexer.synchronizer.running, indexer.synchronizer.currentEpoch
}

// GetForkHeads returns a slice of fork heads in the indexer.
func (indexer *Indexer) GetForkHeads() []*ForkHead {
	return indexer.forkCache.getForkHeads()
}

// GetBlockByRoot returns the block with the given block root.
func (indexer *Indexer) GetBlockByRoot(blockRoot phase0.Root) *Block {
	return indexer.blockCache.getBlockByRoot(blockRoot)
}

// GetBlocksBySlot returns a slice of blocks with the given slot.
func (indexer *Indexer) GetBlocksBySlot(slot phase0.Slot) []*Block {
	return indexer.blockCache.getBlocksBySlot(slot)
}

// GetBlockByParentRoot returns a slice of blocks with the given parent root.
func (indexer *Indexer) GetBlockByParentRoot(blockRoot phase0.Root) []*Block {
	return indexer.blockCache.getBlocksByParentRoot(blockRoot)
}

// GetBlocksBySlotRange returns all in-memory (unfinalized) blocks whose slot is
// within [minSlot, maxSlot] (inclusive), scanning the cache once.
func (indexer *Indexer) GetBlocksBySlotRange(minSlot, maxSlot phase0.Slot) []*Block {
	return indexer.blockCache.getBlocksBySlotRange(minSlot, maxSlot)
}

// GetBlockByStateRoot returns the block with the given state root.
func (indexer *Indexer) GetBlockByStateRoot(stateRoot phase0.Root) *Block {
	return indexer.blockCache.getBlockByStateRoot(stateRoot)
}

// GetBlocksByExecutionBlockHash returns a slice of blocks with the given execution block hash.
func (indexer *Indexer) GetBlocksByExecutionBlockHash(blockHash phase0.Hash32) []*Block {
	return indexer.blockCache.getBlocksByExecutionBlockHash(blockHash)
}

// GetBlocksByExecutionBlockNumber returns a slice of blocks with the given execution block number.
func (indexer *Indexer) GetBlocksByExecutionBlockNumber(blockNumber uint64) []*Block {
	return indexer.blockCache.getBlocksByExecutionBlockNumber(blockNumber)
}

// GetBlocksByForkId returns a slice of blocks that belong to the specified forkId.
func (indexer *Indexer) GetBlocksByForkId(forkId ForkKey) []*Block {
	return indexer.blockCache.getForkBlocks(forkId)
}

// GetBlockDistance returns whether the base root is in the canonical chain defined by the head root and the distance between both blocks.
func (indexer *Indexer) GetBlockDistance(baseRoot phase0.Root, headRoot phase0.Root) (bool, uint64) {
	return indexer.blockCache.getCanonicalDistance(baseRoot, headRoot, 0)
}

// GetOrphanedBlockByRoot returns the orphaned block with the given block root.
func (indexer *Indexer) GetOrphanedBlockByRoot(blockRoot phase0.Root) (*Block, error) {
	orphanedBlock := db.GetOrphanedBlock(indexer.ctx, blockRoot[:])
	if orphanedBlock == nil {
		return nil, nil
	}

	header, err := UnmarshalSignedBeaconBlockHeaderSSZ(orphanedBlock.HeaderSSZ)
	if err != nil {
		return nil, fmt.Errorf("failed unmarshal orphaned block header [%x] from db: %v", orphanedBlock.Root, err)
	}

	blockBody, err := UnmarshalSignedBeaconBlockSSZ(indexer.dynSsz, orphanedBlock.BlockVer, orphanedBlock.BlockSSZ)
	if err != nil {
		return nil, fmt.Errorf("could not restore orphaned block body %v [%x] from db: %v", header.Message.Slot, orphanedBlock.Root, err)
	}

	block := newBlock(indexer.dynSsz, blockRoot, header.Message.Slot, orphanedBlock.BlockUid)
	block.SetHeader(header)
	block.SetBlock(blockBody)

	if len(orphanedBlock.PayloadSSZ) > 0 {
		payload, err := UnmarshalVersionedSignedExecutionPayloadEnvelopeSSZ(indexer.dynSsz, orphanedBlock.PayloadVer, orphanedBlock.PayloadSSZ)
		if err != nil {
			return nil, fmt.Errorf("could not restore orphaned block payload %v [%x] from db: %v", header.Message.Slot, orphanedBlock.Root, err)
		}
		block.SetExecutionPayload(payload)
	}

	return block, nil
}

// GetEpochStatsByEpoch returns the epoch stats for the given epoch.
func (indexer *Indexer) GetEpochStatsByEpoch(epoch phase0.Epoch) []*EpochStats {
	return indexer.epochCache.getEpochStatsByEpoch(epoch)
}

// GetEpochStats returns the epoch stats for the given epoch and optional fork ID override.
func (indexer *Indexer) GetEpochStats(epoch phase0.Epoch, overrideForkId *ForkKey) *EpochStats {
	epochStats := indexer.epochCache.getEpochStatsByEpoch(epoch)
	if len(epochStats) == 0 {
		return nil
	}

	if len(epochStats) == 1 {
		return epochStats[0]
	}

	canonicalHead := indexer.GetCanonicalHead(overrideForkId)

	var bestEpochStats *EpochStats
	var bestDistance phase0.Slot

	if canonicalHead != nil {
		canonicalForkIds := indexer.forkCache.getParentForkIds(canonicalHead.forkId)

		for _, stats := range epochStats {
			if !stats.ready {
				continue
			}

			dependentBlock := indexer.blockCache.getBlockByRoot(stats.dependentRoot)
			if dependentBlock == nil {
				blockHead := db.GetBlockHeadByRoot(indexer.ctx, stats.dependentRoot[:])
				if blockHead != nil {
					dependentBlock = newBlock(indexer.dynSsz, phase0.Root(blockHead.Root), phase0.Slot(blockHead.Slot), blockHead.BlockUid)
					dependentBlock.isInFinalizedDb = true
					parentRootVal := phase0.Root(blockHead.ParentRoot)
					dependentBlock.parentRoot = &parentRootVal
					dependentBlock.forkId = ForkKey(blockHead.ForkId)
					dependentBlock.forkChecked = true
				}
			}
			if dependentBlock != nil && slices.Contains(canonicalForkIds, dependentBlock.forkId) {
				if bestEpochStats == nil || dependentBlock.Slot > bestDistance {
					bestEpochStats = stats
					bestDistance = dependentBlock.Slot
				}
			}
		}

		if bestEpochStats == nil {
			// retry with non ready states
			for _, stats := range epochStats {
				if stats.ready {
					continue
				}

				dependentBlock := indexer.blockCache.getBlockByRoot(stats.dependentRoot)
				if dependentBlock != nil && slices.Contains(canonicalForkIds, dependentBlock.forkId) {
					if bestEpochStats == nil || dependentBlock.Slot > bestDistance {
						bestEpochStats = stats
						bestDistance = dependentBlock.Slot
					}
				}
			}
		}
	}

	if bestEpochStats == nil {
		bestEpochStats = epochStats[0]
	}

	return bestEpochStats
}

func (indexer *Indexer) GetEpochStatsByBlockRoot(epoch phase0.Epoch, blockRoot phase0.Root) *EpochStats {
	return indexer.epochCache.getEpochStatsByEpochAndRoot(epoch, blockRoot)
}

// GetLatestDepositQueue returns the latest deposit queue for the given epoch and optional fork ID override.
func (indexer *Indexer) GetLatestDepositQueue(overrideForkId *ForkKey) []*electra.PendingDeposit {
	canonicalHead := indexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return nil
	}

	_, _, _, queue := indexer.GetLatestDepositQueueByBlockRoot(canonicalHead.Root)
	return queue
}

// GetLatestDepositQueueByBlockRoot returns the latest deposit queue for the given block root.
func (indexer *Indexer) GetLatestDepositQueueByBlockRoot(blockRoot phase0.Root) (phase0.Root, phase0.Slot, phase0.Gwei, []*electra.PendingDeposit) {
	epochState := indexer.epochCache.getLatestReadyEpochStateForBlockRoot(blockRoot)
	if epochState == nil {
		return phase0.Root{}, 0, 0, nil
	}

	return epochState.slotRoot, epochState.stateSlot, epochState.depositBalanceToConsume, epochState.pendingDeposits
}

// GetParentForkIds returns the parent fork ids of the given fork.
func (indexer *Indexer) GetParentForkIds(forkId ForkKey) []ForkKey {
	return indexer.forkCache.getParentForkIds(forkId)
}

// GetFinalizedForkId returns the finalized fork id.
func (indexer *Indexer) GetFinalizedForkId() ForkKey {
	return indexer.forkCache.finalizedForkId
}

// StreamActiveValidatorDataForRoot streams the available validator set data for a given blockRoot.
func (indexer *Indexer) StreamActiveValidatorDataForRoot(blockRoot phase0.Root, activeOnly bool, epoch *phase0.Epoch, cb ValidatorSetStreamer) error {
	return indexer.validatorCache.streamValidatorSetForRoot(blockRoot, activeOnly, epoch, cb)
}

// GetValidatorSetSize returns the size of the validator set cache.
func (indexer *Indexer) GetValidatorSetSize() uint64 {
	return indexer.validatorCache.getValidatorSetSize()
}

// GetValidatorFlags returns the validator flags for a given validator index.
func (indexer *Indexer) GetValidatorFlags(validatorIndex phase0.ValidatorIndex) uint16 {
	return indexer.validatorCache.getValidatorFlags(validatorIndex)
}

// GetValidatorStatusMap returns the validator status map for the validator set at a given block root.
func (indexer *Indexer) GetValidatorStatusMap(epoch phase0.Epoch, blockRoot phase0.Root) map[v1.ValidatorState]uint64 {
	return indexer.validatorCache.getValidatorStatusMap(epoch, blockRoot)
}

// GetActivationExitQueueLengths returns the activation and exit queue lengths for the given epoch.
func (indexer *Indexer) GetActivationExitQueueLengths(epoch phase0.Epoch, overrideForkId *ForkKey) (uint64, uint64) {
	canonicalHead := indexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return 0, 0
	}

	return indexer.validatorCache.getActivationExitQueueLengths(epoch, canonicalHead.Root)
}

// GetValidatorIndexByPubkey returns the validator index for a given pubkey.
// Builders live in a separate index space (see GetBuilderIndexByPubkey) and are
// never returned here, even if they share a pubkey with a validator.
//
// Validators projected from the pending_deposits queue resolve too, from a separate
// in-memory map: their index is an estimate that changes as the queue drains, so it must
// never be written to the persistent pubkey cache.
func (indexer *Indexer) GetValidatorIndexByPubkey(pubkey types.PubKey) (phase0.ValidatorIndex, bool) {
	if index, found := indexer.pubkeyCache.Get(pubkey); found {
		return index, true
	}

	return indexer.validatorCache.getProjectedIndexByPubkey(pubkey)
}

// DepositPubkey returns the key a deposit naming pubkey is for: on a pq chain a legacy BLS
// key maps to the XMSS key derived from it.
func (indexer *Indexer) DepositPubkey(pubkey types.PubKey) types.PubKey {
	if pubkey.IsXMSS() {
		return pubkey
	}

	chainState := indexer.consensusPool.GetChainState()
	if specs := chainState.GetSpecs(); specs == nil || !specs.IsPqActive(chainState.CurrentEpoch()) {
		return pubkey
	}

	return types.PubKey(statetransition.ComputeDepositPubkey(phase0.BLSPubKey(pubkey)))
}

// BuilderExitPubkey returns the key a builder exit request naming pubkey is for: on a pq
// chain only the XMSS key part is read.
func (indexer *Indexer) BuilderExitPubkey(pubkey types.PubKey) types.PubKey {
	chainState := indexer.consensusPool.GetChainState()
	if specs := chainState.GetSpecs(); specs == nil || !specs.IsPqActive(chainState.CurrentEpoch()) {
		return pubkey
	}

	exitKey, _ := types.PubKeyFromBytes(pubkey[pq.DepositPrefixSize:])

	return exitKey
}

// GetValidatorIndexByDepositPubkey returns the validator a deposit naming pubkey is for.
func (indexer *Indexer) GetValidatorIndexByDepositPubkey(pubkey types.PubKey) (phase0.ValidatorIndex, bool) {
	return indexer.GetValidatorIndexByPubkey(indexer.DepositPubkey(pubkey))
}

// GetBuilderIndexByDepositPubkey returns the builder a deposit naming pubkey is for.
func (indexer *Indexer) GetBuilderIndexByDepositPubkey(pubkey types.PubKey) (gloas.BuilderIndex, bool) {
	return indexer.GetBuilderIndexByPubkey(indexer.DepositPubkey(pubkey))
}

// GetBuilderIndexByPubkey returns the builder index for a given pubkey (EIP-8282).
// Builders have a dedicated pubkey cache, separate from validators.
func (indexer *Indexer) GetBuilderIndexByPubkey(pubkey types.PubKey) (gloas.BuilderIndex, bool) {
	idx, found := indexer.builderPubkeyCache.Get(pubkey)
	return gloas.BuilderIndex(idx), found
}

// GetValidatorByIndex returns the validator by index for a given forkId.
func (indexer *Indexer) GetValidatorByIndex(index phase0.ValidatorIndex, overrideForkId *ForkKey) *all.Validator {
	return indexer.validatorCache.getValidatorByIndex(index, overrideForkId)
}

// GetValidatorActivity returns the validator activity for a given validator index.
func (indexer *Indexer) GetValidatorActivity(validatorIndex phase0.ValidatorIndex) ([]ValidatorActivity, phase0.Epoch) {
	activity := indexer.validatorActivity.getValidatorActivity(validatorIndex)
	return activity, indexer.validatorActivity.oldestActivityEpoch
}

// GetValidatorActivityCount returns the number of validator activity for a given validator index.
func (indexer *Indexer) GetValidatorActivityCount(validatorIndex phase0.ValidatorIndex, startEpoch phase0.Epoch) (uint64, phase0.Epoch) {
	return indexer.validatorActivity.getValidatorActivityCount(validatorIndex, startEpoch), indexer.validatorActivity.oldestActivityEpoch
}

// GetValidatorActivityCounts returns the activity count of every validator since
// startEpoch, indexed by validator index. Use it instead of GetValidatorActivityCount
// when iterating the whole validator set.
func (indexer *Indexer) GetValidatorActivityCounts(startEpoch phase0.Epoch) []uint8 {
	return indexer.validatorActivity.getValidatorActivityCounts(startEpoch)
}

// GetValidatorInclusionDistance returns the attestation count and total inclusion delay
// for a validator over the last lookbackEpochs epochs, using only cached blocks.
func (indexer *Indexer) GetValidatorInclusionDistance(validatorIndex phase0.ValidatorIndex, lookbackEpochs phase0.Epoch) (count uint64, totalDelay uint64) {
	return indexer.validatorActivity.getValidatorInclusionDistance(validatorIndex, lookbackEpochs)
}

// GetValidatorInclusionDistances returns the inclusion stats of every validator over the
// last lookbackEpochs epochs, indexed by validator index, using only cached blocks.
func (indexer *Indexer) GetValidatorInclusionDistances(lookbackEpochs phase0.Epoch) []ValidatorInclusionStats {
	return indexer.validatorActivity.getValidatorInclusionDistances(lookbackEpochs)
}

// GetRecentValidatorBalances returns the most recent validator balances for the given fork.
func (indexer *Indexer) GetRecentValidatorBalances(overrideForkId *ForkKey) []phase0.Gwei {
	chainState := indexer.consensusPool.GetChainState()

	canonicalHead := indexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return nil
	}

	headEpoch := chainState.EpochOfSlot(canonicalHead.Slot)

	var epochStats *EpochStats
	for {
		cEpoch := chainState.EpochOfSlot(canonicalHead.Slot)
		if headEpoch-cEpoch > 2 {
			return nil
		}

		dependentBlock := indexer.blockCache.getDependentBlock(chainState, canonicalHead, nil)
		if dependentBlock == nil {
			return nil
		}
		canonicalHead = dependentBlock

		stats := indexer.epochCache.getEpochStats(cEpoch, dependentBlock.Root)
		if cEpoch > 0 && (stats == nil || stats.dependentState == nil || stats.dependentState.loadingStatus != 2) {
			continue // retry previous state
		}

		epochStats = stats
		break
	}

	if epochStats == nil || epochStats.dependentState == nil {
		return nil
	}

	return epochStats.dependentState.validatorBalances
}

// GetFullValidatorByIndex returns the full validator set entry for a given validator index, including balances and validator status.
// If an overrideForkId is provided, the validator for the fork is returned.
func (indexer *Indexer) GetFullValidatorByIndex(validatorIndex phase0.ValidatorIndex, epoch phase0.Epoch, overrideForkId *ForkKey, withBalances bool) *v1all.Validator {
	var epochStats *EpochStats

	if withBalances {
		chainState := indexer.consensusPool.GetChainState()

		canonicalHead := indexer.GetCanonicalHead(overrideForkId)
		if canonicalHead == nil {
			return nil
		}

		headEpoch := chainState.EpochOfSlot(canonicalHead.Slot)

		for {
			cEpoch := chainState.EpochOfSlot(canonicalHead.Slot)
			if headEpoch-cEpoch > 2 {
				// No recent epoch stats are loaded (e.g. just after a restart, before the
				// vset is refreshed). Stop looking and return the validator without a
				// balance rather than reporting it as missing.
				break
			}

			dependentBlock := indexer.blockCache.getDependentBlock(chainState, canonicalHead, nil)
			if dependentBlock == nil {
				break
			}
			canonicalHead = dependentBlock

			stats := indexer.epochCache.getEpochStats(cEpoch, dependentBlock.Root)
			if cEpoch > 0 && (stats == nil || stats.dependentState == nil || stats.dependentState.loadingStatus != 2) {
				continue // retry previous state
			}

			epochStats = stats

			if cEpoch > 0 && stats.epoch > epoch {
				continue
			}

			break
		}
	}

	hasBalances := epochStats != nil && epochStats.dependentState != nil && epochStats.dependentState.loadingStatus == 2

	var basicValidator *all.Validator
	if hasBalances {
		basicValidator = indexer.validatorCache.getValidatorByIndexAndRoot(validatorIndex, epochStats.dependentRoot)
	} else {
		basicValidator = indexer.validatorCache.getValidatorByIndex(validatorIndex, overrideForkId)
	}

	if basicValidator == nil {
		return nil
	}

	var balance *phase0.Gwei
	if hasBalances && int(validatorIndex) < len(epochStats.dependentState.validatorBalances) {
		// Projected (pending-deposit) validators live past the on-chain balances array
		// and have a zero balance; leaving balance nil here yields 0 and avoids an
		// out-of-range panic.
		balance = &epochStats.dependentState.validatorBalances[validatorIndex]
	}

	state := utils.ValidatorToState(basicValidator, balance, epoch, FarFutureEpoch)

	validatorData := &v1all.Validator{
		Index:     validatorIndex,
		Status:    state,
		Validator: basicValidator,
	}

	if balance != nil {
		validatorData.Balance = *balance
	}

	return validatorData
}

// GetInclusionListsBySlot returns the cached inclusion lists published in the
// given slot with the time they were first seen.
func (indexer *Indexer) GetInclusionListsBySlot(slot phase0.Slot) []*InclusionListObservation {
	return indexer.inclusionListCache.getInclusionLists(slot)
}

// GetInclusionListCount returns the number of inclusion lists published in
// the given slot without a block.
func (indexer *Indexer) GetInclusionListCount(slot phase0.Slot) int16 {
	return indexer.inclusionListCache.getSlotListCount(slot)
}

// GetUnfinalizedSlotInclusionLists assembles the inclusion lists of a slot that
// left the cache from their unfinalized_metadata items, where no blockdb took
// them over. Returns nil if there are none.
func (indexer *Indexer) GetUnfinalizedSlotInclusionLists(ctx context.Context, slot phase0.Slot) *btypes.SlotMeta {
	return indexer.inclusionListCache.loadStoredSlotObject(ctx, slot)
}

// GetUnfinalizedExecutionProofs returns the execution proofs of a block that
// left the cache from their unfinalized_metadata items, where no blockdb took
// them over, in proof type order. The proof bytes are only included if withData
// is set.
func (indexer *Indexer) GetUnfinalizedExecutionProofs(ctx context.Context, slot phase0.Slot, blockRoot phase0.Root, withData bool) []*btypes.SlotExecutionProof {
	return indexer.executionProofCache.loadStoredProofs(ctx, slot, blockRoot, withData)
}

// GetInclusionListSlots returns the slots the inclusion list cache holds lists for.
func (indexer *Indexer) GetInclusionListSlots() []phase0.Slot {
	return indexer.inclusionListCache.getSlots()
}

// GetSlotInclusionLists assembles the cached inclusion lists published in the
// given slot with their committee, observations and evaluations as a bids
// object without bids. Returns nil if the cache holds no lists for the slot.
func (indexer *Indexer) GetSlotInclusionLists(slot phase0.Slot) *btypes.SlotMeta {
	return indexer.inclusionListCache.getSlotObject(slot)
}

// GetInclusionListEvaluation returns the cached evaluation of the inclusion
// lists of the given slot against a block of the following slot, or nil.
func (indexer *Indexer) GetInclusionListEvaluation(slot phase0.Slot, blockRoot phase0.Root) *btypes.SlotInclusionListEval {
	return indexer.inclusionListCache.getEvaluation(slot, blockRoot)
}

// SetInclusionListEvaluation stores the evaluation of the inclusion lists of
// the given slot against one block of the following slot. The fragment must
// hold exactly one evaluation with its own transaction and list tables.
func (indexer *Indexer) SetInclusionListEvaluation(slot phase0.Slot, fragment *btypes.SlotInclusionLists) {
	indexer.inclusionListCache.setEvaluation(slot, fragment)
}

// GetInclusionListCommittee returns the inclusion list committee of the given
// slot on the canonical chain, or nil if its duties are not available.
func (indexer *Indexer) GetInclusionListCommittee(slot phase0.Slot) *btypes.SlotInclusionListCommittee {
	return indexer.getInclusionListCommittee(slot)
}

// getInclusionListCommittee computes the inclusion list committee of the given
// slot on the canonical chain: the first INCLUSION_LIST_COMMITTEE_SIZE members
// of the slot's concatenated beacon committees.
func (indexer *Indexer) getInclusionListCommittee(slot phase0.Slot) *btypes.SlotInclusionListCommittee {
	chainState := indexer.consensusPool.GetChainState()
	specs := chainState.GetSpecs()
	if specs == nil || specs.InclusionListCommitteeSize == 0 {
		return nil
	}

	epoch := chainState.EpochOfSlot(slot)
	slotIndex := int(chainState.SlotToSlotIndex(slot))

	values := indexer.GetEpochStats(epoch, nil).GetOrLoadValues(indexer.ctx, indexer, true, false)
	if values == nil || slotIndex >= len(values.AttesterDuties) {
		return nil
	}

	members := make([]uint64, 0, 256)
	for _, committee := range values.AttesterDuties[slotIndex] {
		for _, activeIdx := range committee {
			if int(activeIdx) < len(values.ActiveIndices) {
				members = append(members, uint64(values.ActiveIndices[activeIdx]))
			}
		}
	}
	if len(members) == 0 {
		return nil
	}

	committee := &btypes.SlotInclusionListCommittee{
		Members: make([]uint64, 0, specs.InclusionListCommitteeSize),
	}
	for i := range specs.InclusionListCommitteeSize {
		committee.Members = append(committee.Members, members[int(i)%len(members)])
	}

	if head := indexer.GetCanonicalHead(nil); head != nil {
		if root, ok := indexer.GetShufflingDependentRoot(head, epoch); ok {
			committee.DependentRoot = root
		}
	}

	return committee
}

// GetShufflingDependentRoot returns the root that fixes the committee
// shuffling of the given epoch on the chain of the given block: the latest
// block at or before the last slot of the epoch two epochs earlier. Returns
// false if it cannot be resolved.
func (indexer *Indexer) GetShufflingDependentRoot(block *Block, epoch phase0.Epoch) (phase0.Root, bool) {
	chainState := indexer.consensusPool.GetChainState()

	var dependentSlot phase0.Slot
	if epoch > 0 {
		if lookaheadStart := chainState.EpochToSlot(epoch - 1); lookaheadStart > 0 {
			dependentSlot = lookaheadStart - 1
		}
	}

	// The dependent block of a block is the last block before its epoch, so
	// at most two hops lead to the shuffling dependent block.
	for range 3 {
		if block == nil {
			return phase0.Root{}, false
		}
		if block.Slot <= dependentSlot {
			return block.Root, true
		}
		block = indexer.blockCache.getDependentBlock(chainState, block, nil)
	}

	return phase0.Root{}, false
}

// GetBlockBidsForSlot returns all execution payload bids for a slot regardless of their
// parent root, so bids targeting other forks or deeper ancestors (reorg bids) are included.
// Cache and DB results are merged since a slot's bids can be spread across both around a
// flush. A bid present in both may carry a fresh (empty) observation state in the cache
// (re-added after its slot was flushed), so the seen counters are merged by maximum.
func (indexer *Indexer) GetBlockBidsForSlot(slot phase0.Slot) []*dbtypes.BlockBid {
	bids := indexer.blockBidCache.GetBidsForSlot(slot)

	cachedBids := make(map[bidCacheKey]*dbtypes.BlockBid, len(bids))
	for _, bid := range bids {
		cachedBids[makeBidCacheKey(bid)] = bid
	}

	for _, bid := range db.GetBidsForSlot(indexer.ctx, uint64(slot)) {
		if cached := cachedBids[makeBidCacheKey(bid)]; cached != nil {
			mergeBidSeenCounters(cached, bid)
			continue
		}
		bids = append(bids, bid)
	}

	return bids
}

// mergeBidSeenCounters raises dst's seen counters to at least src's values.
func mergeBidSeenCounters(dst *dbtypes.BlockBid, src *dbtypes.BlockBid) {
	if src.SeenCount > dst.SeenCount {
		dst.SeenCount = src.SeenCount
	}
	if src.SeenTotal > dst.SeenTotal {
		dst.SeenTotal = src.SeenTotal
	}
	if dst.SeenCount > dst.SeenTotal {
		dst.SeenTotal = dst.SeenCount
	}
}

// GetCachedBidsByBuilderIndex returns the not-yet-flushed (recent) bids for a builder index within
// the given slot window. Callers merge these with the DB results (see ChainService.GetBuilderBids).
func (indexer *Indexer) GetCachedBidsByBuilderIndex(builderIndex int64, minSlot uint64, maxSlot *uint64) []*dbtypes.BlockBid {
	return indexer.blockBidCache.GetBidsByBuilderIndex(builderIndex, minSlot, maxSlot)
}

// GetSlotBidsWithSeen returns the slot's bids with their per-client gossip
// observations from the bid cache. Returns nil if the cache holds no bids for
// the slot (flushed or never seen).
func (indexer *Indexer) GetSlotBidsWithSeen(slot phase0.Slot) *btypes.SlotMeta {
	return indexer.blockBidCache.GetSlotMeta(slot)
}

// StreamActiveBuilderDataForRoot streams the available builder set data for a given blockRoot.
func (indexer *Indexer) StreamActiveBuilderDataForRoot(blockRoot phase0.Root, activeOnly bool, epoch *phase0.Epoch, cb BuilderSetStreamer) error {
	return indexer.builderCache.streamBuilderSetForRoot(blockRoot, activeOnly, epoch, cb)
}

// GetBuilderSetSize returns the size of the builder set cache.
func (indexer *Indexer) GetBuilderSetSize() uint64 {
	return indexer.builderCache.getBuilderSetSize()
}

// GetBuilderByIndex returns the builder by index for the canonical head.
func (indexer *Indexer) GetBuilderByIndex(index gloas.BuilderIndex, overrideForkId *ForkKey) *all.Builder {
	return indexer.builderCache.getBuilderByIndex(index, overrideForkId)
}

// GetRecentBuilderBalances returns the most recent builder balances for the given fork.
// Starts with epoch-boundary balances and replays in-epoch blocks to reflect live state:
// builder withdrawals/payments are deducted and builder deposits are credited.
func (indexer *Indexer) GetRecentBuilderBalances(overrideForkId *ForkKey) []phase0.Gwei {
	chainState := indexer.consensusPool.GetChainState()

	canonicalHead := indexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return nil
	}

	headEpoch := chainState.EpochOfSlot(canonicalHead.Slot)

	var epochStats *EpochStats
	var statsEpoch phase0.Epoch
	for {
		cEpoch := chainState.EpochOfSlot(canonicalHead.Slot)
		if headEpoch-cEpoch > 2 {
			return nil
		}

		dependentBlock := indexer.blockCache.getDependentBlock(chainState, canonicalHead, nil)
		if dependentBlock == nil {
			return nil
		}
		canonicalHead = dependentBlock

		stats := indexer.epochCache.getEpochStats(cEpoch, dependentBlock.Root)
		if cEpoch > 0 && (stats == nil || stats.dependentState == nil || stats.dependentState.loadingStatus != 2) {
			continue // retry previous state
		}

		epochStats = stats
		statsEpoch = cEpoch
		break
	}

	if epochStats == nil || epochStats.dependentState == nil {
		return nil
	}

	// Copy epoch-boundary balances so we can mutate them.
	src := epochStats.dependentState.builderBalances
	balances := make([]phase0.Gwei, len(src))
	copy(balances, src)

	// Walk the canonical chain from head back to epoch start, collecting blocks to replay.
	epochStartSlot := chainState.EpochToSlot(statsEpoch)
	head := indexer.GetCanonicalHead(overrideForkId)

	var epochBlocks []*Block
	for block := head; block != nil && block.Slot >= epochStartSlot; {
		epochBlocks = append(epochBlocks, block)
		parentRoot := block.GetParentRoot()
		if parentRoot == nil {
			break
		}
		block = indexer.blockCache.getBlockByRoot(*parentRoot)
	}

	// Replay in slot order (reverse the collected list).
	isEip7732 := chainState.IsEip7732Enabled(chainState.EpochOfSlot(epochStartSlot))
	for i := len(epochBlocks) - 1; i >= 0; i-- {
		block := epochBlocks[i]
		indexer.applyBuilderBalanceChanges(block, balances, isEip7732)
	}

	return balances
}

// applyBuilderBalanceChanges extracts withdrawals and deposit requests from a
// cached block body and applies the corresponding builder balance changes.
func (indexer *Indexer) applyBuilderBalanceChanges(block *Block, balances []phase0.Gwei, isEip7732 bool) {
	// Apply withdrawals (decrease builder balances).
	if isEip7732 {
		payload := block.GetExecutionPayload(indexer.ctx)
		if payload != nil && payload.Message != nil && payload.Message.Payload != nil {
			for _, w := range payload.Message.Payload.Withdrawals {
				if uint64(w.ValidatorIndex)&BuilderIndexFlag == 0 {
					continue
				}
				builderIdx := uint64(w.ValidatorIndex) &^ BuilderIndexFlag
				if builderIdx < uint64(len(balances)) {
					if balances[builderIdx] >= w.Amount {
						balances[builderIdx] -= w.Amount
					} else {
						balances[builderIdx] = 0
					}
				}
			}

			// Apply builder deposit requests (increase builder balances).
			if payload.Message.ExecutionRequests != nil {
				for _, deposit := range payload.Message.ExecutionRequests.BuilderDeposits {
					if builderIdx, found := indexer.builderPubkeyCache.Get(indexer.DepositPubkey(types.PubKey(deposit.Pubkey))); found {
						idx := uint64(builderIdx)
						if idx < uint64(len(balances)) {
							balances[idx] += phase0.Gwei(deposit.Amount)
						}
					}
				}
			}
		}
	} else {
		blockBody := block.GetBlock(indexer.ctx)
		if blockBody == nil || blockBody.Message == nil || blockBody.Message.Body == nil {
			return
		}

		body := blockBody.Message.Body

		if body.ExecutionPayload != nil {
			for _, w := range body.ExecutionPayload.Withdrawals {
				if uint64(w.ValidatorIndex)&BuilderIndexFlag == 0 {
					continue
				}
				builderIdx := uint64(w.ValidatorIndex) &^ BuilderIndexFlag
				if builderIdx < uint64(len(balances)) {
					if balances[builderIdx] >= w.Amount {
						balances[builderIdx] -= w.Amount
					} else {
						balances[builderIdx] = 0
					}
				}
			}
		}

		// No builder deposit requests pre-EIP-7732: builders (EIP-8282) only exist from
		// Gloas onwards, where the payload envelope path above is used instead.
	}
}

// GetBlockExecutionProofs returns the execution proofs of a block that the indexer still
// holds in memory (collected but not flushed to the blockdb yet), in proof type order.
func (indexer *Indexer) GetBlockExecutionProofs(blockRoot phase0.Root) []*btypes.SlotExecutionProof {
	return indexer.executionProofCache.getProofs(blockRoot)
}

func (indexer *Indexer) GetAttestationArrivals(slot phase0.Slot, blockRoot *phase0.Root) (map[phase0.ValidatorIndex]uint32, uint64) {
	return indexer.attestationArrivals.getArrivals(slot, blockRoot)
}
