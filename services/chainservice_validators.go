package services

import (
	"bytes"
	"cmp"
	"context"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/ethpandaops/dora/types"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/utils"
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	v1all "github.com/ethpandaops/go-eth2-client/api/v1/all"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func (bs *ChainService) GetValidatorByIndex(index phase0.ValidatorIndex, withBalance bool) *v1all.Validator {
	currentEpoch := bs.consensusPool.GetChainState().CurrentEpoch()
	return bs.beaconIndexer.GetFullValidatorByIndex(index, currentEpoch, nil, withBalance)
}

func (bs *ChainService) GetValidatorIndexByPubkey(pubkey types.PubKey) (phase0.ValidatorIndex, bool) {
	return bs.beaconIndexer.GetValidatorIndexByPubkey(pubkey)
}

// GetValidatorIndexByDepositPubkey returns the validator a deposit naming pubkey is for.
func (bs *ChainService) GetValidatorIndexByDepositPubkey(pubkey types.PubKey, withdrawalCredentials []byte) (phase0.ValidatorIndex, bool) {
	return bs.beaconIndexer.GetValidatorIndexByDepositPubkey(pubkey, withdrawalCredentials)
}

// IsProjectedValidatorIndex reports whether the given index currently resolves to a
// validator projected from the pending_deposits queue (not yet on chain), i.e. its
// index is an estimate. Returns false for real validators and unknown indexes.
func (bs *ChainService) IsProjectedValidatorIndex(index phase0.ValidatorIndex) bool {
	validator := bs.GetValidatorByIndex(index, false)
	return validator != nil && beacon.IsProjectedValidator(validator.Validator)
}

func (bs *ChainService) StreamActiveValidatorData(activeOnly bool, cb beacon.ValidatorSetStreamer) error {
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return nil
	}

	currentEpoch := bs.consensusPool.GetChainState().CurrentEpoch()

	return bs.beaconIndexer.StreamActiveValidatorDataForRoot(canonicalHead.Root, activeOnly, &currentEpoch, cb)
}

func (bs *ChainService) GetValidatorStatusMap() map[v1.ValidatorState]uint64 {
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return nil
	}

	currentEpoch := bs.consensusPool.GetChainState().CurrentEpoch()

	return bs.beaconIndexer.GetValidatorStatusMap(currentEpoch, canonicalHead.Root)
}

func (bs *ChainService) GetValidatorVotingActivity(validatorIndex phase0.ValidatorIndex) ([]beacon.ValidatorActivity, phase0.Epoch) {
	return bs.beaconIndexer.GetValidatorActivity(validatorIndex)
}

// GetValidatorInclusionDistance returns the attestation count and total inclusion delay
// for a validator over the last lookbackEpochs epochs, using only cached blocks.
func (bs *ChainService) GetValidatorInclusionDistance(validatorIndex phase0.ValidatorIndex, lookbackEpochs phase0.Epoch) (count uint64, totalDelay uint64) {
	return bs.beaconIndexer.GetValidatorInclusionDistance(validatorIndex, lookbackEpochs)
}

func (bs *ChainService) GetValidatorLiveness(validatorIndex phase0.ValidatorIndex, lookbackEpochs phase0.Epoch) uint64 {
	startEpoch := bs.livenessStartEpoch(lookbackEpochs)
	validatorActivity, _ := bs.beaconIndexer.GetValidatorActivityCount(validatorIndex, startEpoch)

	// epochs outside the attesting set had no duty to miss
	for _, values := range bs.attestingSetsSince(startEpoch) {
		if !values.IsAttesting(validatorIndex) {
			validatorActivity++
		}
	}

	if validatorActivity > uint64(lookbackEpochs) {
		validatorActivity = uint64(lookbackEpochs)
	}

	return validatorActivity
}

// GetValidatorLivenessCounts returns the liveness of every validator (attested epochs
// within the last lookbackEpochs epochs, capped at lookbackEpochs) indexed by validator
// index. It walks the activity cache once and is meant for callers that iterate the
// whole validator set; read it with ValidatorLivenessAt.
func (bs *ChainService) GetValidatorLivenessCounts(lookbackEpochs phase0.Epoch) []uint8 {
	startEpoch := bs.livenessStartEpoch(lookbackEpochs)
	counts := bs.beaconIndexer.GetValidatorActivityCounts(startEpoch)

	// epochs outside the attesting set had no duty to miss
	if attestingSets := bs.attestingSetsSince(startEpoch); len(attestingSets) > 0 {
		dutyCounts := make([]uint8, len(counts))
		for _, values := range attestingSets {
			for _, position := range values.AttestingIndices {
				if index := values.ActiveIndices[position]; uint64(index) < uint64(len(dutyCounts)) {
					dutyCounts[index]++
				}
			}
		}
		for i, count := range counts {
			counts[i] = uint8(min(uint64(lookbackEpochs), uint64(count)+uint64(len(attestingSets))-uint64(dutyCounts[i])))
		}
	}

	for i, count := range counts {
		if uint64(count) > uint64(lookbackEpochs) {
			counts[i] = uint8(lookbackEpochs)
		}
	}

	return counts
}

// attestingSetsSince returns the loaded attesting sets of the completed Izar epochs since startEpoch.
func (bs *ChainService) attestingSetsSince(startEpoch phase0.Epoch) []*beacon.EpochStatsValues {
	chainState := bs.consensusPool.GetChainState()
	currentEpoch := chainState.CurrentEpoch()
	if !chainState.GetSpecs().IsIzarActive(currentEpoch) {
		return nil
	}

	bs.attestingSetsMutex.Lock()
	defer bs.attestingSetsMutex.Unlock()

	if bs.attestingSetsComplete && bs.attestingSetsEpoch == currentEpoch && bs.attestingSetsStart == startEpoch {
		return bs.attestingSets
	}

	// duties of the current epoch are still open
	attestingSets := make([]*beacon.EpochStatsValues, 0, 4)
	complete := true
	for epoch := startEpoch; epoch < currentEpoch; epoch++ {
		var values *beacon.EpochStatsValues
		if epochStats := bs.beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
			values = epochStats.GetValues(false)
		}

		if values != nil && values.AttestingIndices != nil {
			attestingSets = append(attestingSets, values)
		} else if chainState.GetSpecs().IsIzarActive(epoch) {
			complete = false
		}
	}

	bs.attestingSets, bs.attestingSetsEpoch, bs.attestingSetsStart, bs.attestingSetsComplete = attestingSets, currentEpoch, startEpoch, complete

	return attestingSets
}

// ValidatorLivenessAt reads a validator's liveness from a GetValidatorLivenessCounts
// result; indexes beyond the slice have no activity.
func ValidatorLivenessAt(counts []uint8, validatorIndex phase0.ValidatorIndex) uint64 {
	if uint64(validatorIndex) >= uint64(len(counts)) {
		return 0
	}

	return uint64(counts[validatorIndex])
}

// GetValidatorInclusionDistances returns the attestation count and total inclusion delay
// of every validator over the last lookbackEpochs epochs, indexed by validator index.
func (bs *ChainService) GetValidatorInclusionDistances(lookbackEpochs phase0.Epoch) []beacon.ValidatorInclusionStats {
	return bs.beaconIndexer.GetValidatorInclusionDistances(lookbackEpochs)
}

// livenessStartEpoch returns the first epoch of a liveness lookback window.
func (bs *ChainService) livenessStartEpoch(lookbackEpochs phase0.Epoch) phase0.Epoch {
	latestEpoch := bs.consensusPool.GetChainState().CurrentEpoch()
	if latestEpoch > lookbackEpochs {
		return latestEpoch - lookbackEpochs
	}

	return 0
}

// ValidatorDutyStat tracks the block production performance of a single validator: expected
// vs actually proposed canonical blocks, plus (Gloas+) execution payload delivery for its
// canonical proposals and expected vs included PTC votes.
type ValidatorDutyStat struct {
	ProposalsExpected uint64
	ProposalsProposed uint64
	PayloadsExpected  uint64
	PayloadsDelivered uint64
	PtcExpected       uint64
	PtcIncluded       uint64
}

// ValidatorDutyStats holds per-validator block production stats over a lookback window.
// PTC stats are computed from in-memory block bodies only, so their effective window can be
// smaller than the requested lookback: PtcFirstVoteSlot is the first vote slot that was
// actually considered. HasPtcStats is false pre-Gloas, where no PTC duties exist.
type ValidatorDutyStats struct {
	Validators       map[phase0.ValidatorIndex]*ValidatorDutyStat
	HasPtcStats      bool
	PtcFirstVoteSlot phase0.Slot
}

// GetValidatorDutyStats returns proposal, payload delivery (Gloas+) and PTC inclusion
// (Gloas+) stats per validator. The two metric groups take separate lookback windows:
//
// Proposal & payload stats (proposalLookbackEpochs) are based on the combined cache &
// database slot listing, so they stay correct across the block cache pruning and
// finalization boundaries and support long windows. Canonical blocks count as expected and
// proposed for their author, missed duty slots as expected for the assigned proposer, and
// slots with only reorged blocks as expected for the reorged author. Payload delivery is
// tracked separately, as a canonical beacon block does not imply the execution payload
// envelope made it onto the canonical chain.
//
// PTC stats (ptcLookbackEpochs) are computed from in-memory state only: PTC duties from
// EpochStats.PtcDuties + payload attestations from cached canonical block bodies, gated to
// the slot range whose bodies are still held in memory.
func (bs *ChainService) GetValidatorDutyStats(ctx context.Context, proposalLookbackEpochs phase0.Epoch, ptcLookbackEpochs phase0.Epoch) *ValidatorDutyStats {
	result := &ValidatorDutyStats{
		Validators: make(map[phase0.ValidatorIndex]*ValidatorDutyStat, 100),
	}

	chainState := bs.consensusPool.GetChainState()
	if chainState.GetSpecs() == nil {
		return result
	}

	currentEpoch := chainState.CurrentEpoch()
	currentSlot := chainState.CurrentSlot()
	startEpoch := phase0.Epoch(0)
	if currentEpoch > proposalLookbackEpochs {
		startEpoch = currentEpoch - proposalLookbackEpochs
	}
	startSlot := chainState.EpochToSlot(startEpoch)

	getStat := func(index phase0.ValidatorIndex) *ValidatorDutyStat {
		stat := result.Validators[index]
		if stat == nil {
			stat = &ValidatorDutyStat{}
			result.Validators[index] = stat
		}
		return stat
	}

	// proposal & payload delivery stats from the combined cache & database slot listing
	slotBlocks := bs.GetDbBlocksForSlots(ctx, uint64(currentSlot), uint32(currentSlot-startSlot), true, true)

	// a slot can yield multiple rows (canonical block, orphaned blocks, missing-duty row).
	// Only one row per slot may count: canonical wins, then the missing-duty row, then a
	// reorged-only slot counts as a miss for the orphaned block's author.
	canonicalSlots := make(map[uint64]bool, len(slotBlocks))
	missingSlots := make(map[uint64]bool, len(slotBlocks))
	for _, slotBlock := range slotBlocks {
		switch slotBlock.Status {
		case dbtypes.Canonical:
			canonicalSlots[slotBlock.Slot] = true
		case dbtypes.Missing:
			missingSlots[slotBlock.Slot] = true
		}
	}

	countedOrphanedSlots := make(map[uint64]bool, len(slotBlocks))

	for _, slotBlock := range slotBlocks {
		if slotBlock.Proposer == uint64(math.MaxInt64) {
			continue // proposer assignment unknown for this slot
		}

		switch slotBlock.Status {
		case dbtypes.Missing:
			if canonicalSlots[slotBlock.Slot] {
				continue
			}
		case dbtypes.Orphaned:
			if canonicalSlots[slotBlock.Slot] || missingSlots[slotBlock.Slot] || countedOrphanedSlots[slotBlock.Slot] {
				continue
			}
			countedOrphanedSlots[slotBlock.Slot] = true
		}

		stat := getStat(phase0.ValidatorIndex(slotBlock.Proposer))

		stat.ProposalsExpected++
		if slotBlock.Status != dbtypes.Canonical {
			continue
		}
		stat.ProposalsProposed++

		// track payload delivery separately (Gloas+). Skip the current slot as its payload
		// might still be in flight.
		slot := phase0.Slot(slotBlock.Slot)
		if slot < currentSlot && chainState.IsEip7732Enabled(chainState.EpochOfSlot(slot)) {
			stat.PayloadsExpected++
			if slotBlock.PayloadStatus == dbtypes.PayloadStatusCanonical {
				stat.PayloadsDelivered++
			}
		}
	}

	// PTC inclusion stats (Gloas+ only) from cached canonical block bodies
	if !chainState.IsEip7732Enabled(currentEpoch) {
		return result
	}

	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return result
	}

	ptcStartEpoch := phase0.Epoch(0)
	if currentEpoch > ptcLookbackEpochs {
		ptcStartEpoch = currentEpoch - ptcLookbackEpochs
	}

	// block bodies are only available in memory above both boundaries: pruning drops bodies
	// below the pruned epoch, finalization evicts blocks below the finalized epoch entirely.
	// Gate expected and included votes on the same boundary so the ratio stays consistent.
	finalizedEpoch, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	minBodySlot := chainState.EpochToSlot(prunedEpoch)
	if finalizedSlot := chainState.EpochToSlot(finalizedEpoch); finalizedSlot > minBodySlot {
		minBodySlot = finalizedSlot
	}
	if ptcStartSlot := chainState.EpochToSlot(ptcStartEpoch); ptcStartSlot > minBodySlot {
		minBodySlot = ptcStartSlot
	}

	// resolve the canonical chain once by walking back from the head via parent links
	canonicalBlocks := make(map[phase0.Slot]*beacon.Block, uint64(currentSlot-minBodySlot)+1)
	for block := canonicalHead; block != nil && block.Slot >= minBodySlot; {
		canonicalBlocks[block.Slot] = block
		parentRoot := block.GetParentRoot()
		if parentRoot == nil {
			break
		}
		block = bs.beaconIndexer.GetBlockByRoot(*parentRoot)
	}

	result.HasPtcStats = true
	result.PtcFirstVoteSlot = minBodySlot

	for epoch := ptcStartEpoch; epoch <= currentEpoch; epoch++ {
		if !chainState.IsEip7732Enabled(epoch) {
			continue
		}

		epochStats := bs.beaconIndexer.GetEpochStats(epoch, nil)
		if epochStats == nil {
			continue
		}
		values := epochStats.GetValues(true)
		if values == nil || len(values.PtcDuties) == 0 || len(values.ActiveIndices) == 0 {
			continue
		}

		epochStartSlot := chainState.EpochToSlot(epoch)
		for slotIdx, slotDuties := range values.PtcDuties {
			if len(slotDuties) == 0 {
				continue
			}
			dutySlot := epochStartSlot + phase0.Slot(slotIdx)
			voteSlot := dutySlot + 1
			if voteSlot > currentSlot {
				break
			}
			if voteSlot < minBodySlot {
				continue
			}

			canonicalBlock := canonicalBlocks[voteSlot]
			if canonicalBlock == nil {
				continue
			}
			body := canonicalBlock.GetCachedBlock()
			if body == nil || body.Message == nil || body.Message.Body == nil {
				continue
			}

			payloadAttestations := body.Message.Body.PayloadAttestations
			if len(payloadAttestations) == 0 {
				continue
			}

			voted := make([]bool, len(slotDuties))
			for _, pa := range payloadAttestations {
				if pa == nil {
					continue
				}
				bitCount := len(pa.AggregationBits) * 8
				if bitCount > len(slotDuties) {
					bitCount = len(slotDuties)
				}
				for i := 0; i < bitCount; i++ {
					if (pa.AggregationBits[i/8]>>(i%8))&1 == 1 {
						voted[i] = true
					}
				}
			}

			// Unique-validator semantics: on small validator sets a validator may
			// occupy multiple PTC positions via balance-weighted selection. Mirror
			// the slot page — one expected vote per unique validator, included if
			// any of their positions voted.
			expected := make(map[phase0.ValidatorIndex]bool, len(slotDuties))
			included := make(map[phase0.ValidatorIndex]bool, len(slotDuties))
			for pos, activeIdx := range slotDuties {
				if int(activeIdx) >= len(values.ActiveIndices) {
					continue
				}
				vidx := values.ActiveIndices[activeIdx]
				expected[vidx] = true
				if voted[pos] {
					included[vidx] = true
				}
			}

			for vidx := range expected {
				stat := getStat(vidx)
				stat.PtcExpected++
				if included[vidx] {
					stat.PtcIncluded++
				}
			}
		}
	}

	return result
}

type ValidatorWithIndex struct {
	Index     phase0.ValidatorIndex
	Validator *all.Validator
}

// pubkeyFilterPrefix returns a pubkey filter as a prefix of the stored key form: on an Izar
// chain an XMSS key prefix is preceded by the zero bytes the stored form starts with.
func (bs *ChainService) pubkeyFilterPrefix(prefix []byte) []byte {
	chainState := bs.consensusPool.GetChainState()
	if len(prefix) > izar.XMSSPubKeySize || !chainState.GetSpecs().IsIzarActive(chainState.CurrentEpoch()) {
		return prefix
	}

	return append(make([]byte, izar.DepositPrefixSize, izar.DepositPrefixSize+len(prefix)), prefix...)
}

// balanceAt returns the balance at the given validator index, or 0 if the index is
// beyond the balances slice. Projected (pending-deposit) validators live at indexes
// past the on-chain balances array and always have a zero balance, so falling back to
// 0 is correct and avoids out-of-range panics.
func balanceAt(balances []phase0.Gwei, index phase0.ValidatorIndex) phase0.Gwei {
	if int(index) < len(balances) {
		return balances[index]
	}
	return 0
}

// sortsByCurrentBalance reports whether a filtered validator set is ordered by the
// current balances from the beacon cache rather than by a column the db can order by.
func sortsByCurrentBalance(orderBy dbtypes.ValidatorOrder, balances []phase0.Gwei) bool {
	if balances == nil {
		return false
	}
	return orderBy == dbtypes.ValidatorOrderBalanceAsc || orderBy == dbtypes.ValidatorOrderBalanceDesc
}

// GetValidatorPQRegistration returns the PQ registration (EIP-8483) of a validator
// from the most recent loaded epoch state, if present.
func (bs *ChainService) GetValidatorPQRegistration(validatorIndex phase0.ValidatorIndex) (heze.ValidatorPQRegistration, bool) {
	if bs.beaconIndexer == nil {
		return heze.ValidatorPQRegistration{}, false
	}
	return bs.beaconIndexer.GetValidatorPQRegistration(validatorIndex, nil)
}

// GetValidatorPQRegistrations returns the PQ registrations (EIP-8483) of a batch of
// validator indices from the most recent loaded epoch state.
func (bs *ChainService) GetValidatorPQRegistrations(indices []phase0.ValidatorIndex) map[phase0.ValidatorIndex]heze.ValidatorPQRegistration {
	if bs.beaconIndexer == nil {
		return nil
	}
	return bs.beaconIndexer.GetValidatorPQRegistrations(indices, nil)
}

// GetPQRegistrationCounts returns the number of validator and builder PQ registrations (EIP-8483)
// in the most recent loaded epoch state.
func (bs *ChainService) GetPQRegistrationCounts() (uint64, uint64) {
	if bs == nil || bs.beaconIndexer == nil {
		return 0, 0
	}
	return bs.beaconIndexer.GetPQRegistrationCounts(nil)
}

// GetFilteredValidatorSet returns the validators matching the filter in the requested
// order, merged from the beacon cache and the db, together with the total match count.
func (bs *ChainService) GetFilteredValidatorSet(ctx context.Context, filter *dbtypes.ValidatorFilter, withBalance bool) ([]v1all.Validator, uint64) {
	if len(filter.PubKey) > 0 {
		normalized := *filter
		normalized.PubKey = bs.pubkeyFilterPrefix(filter.PubKey)
		filter = &normalized
	}

	var overrideForkId *beacon.ForkKey

	canonicalHead := bs.beaconIndexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return nil, 0
	}

	var balances []phase0.Gwei
	if withBalance {
		balances = bs.beaconIndexer.GetRecentValidatorBalances(overrideForkId)
	}
	currentEpoch := bs.consensusPool.GetChainState().CurrentEpoch()

	// The cache only carries full validator objects for validators whose state changed
	// since startup (and for projected validators); every other validator is read from
	// the db. A cached state is newer than its db row, so cached indexes supersede their
	// db rows in the merge below. Validators are persisted contiguously from index 0, so
	// persistedCount tells which cached entries have a db row at all.
	persistedCount := uint64(0)
	if filter.Limit > 0 {
		var err error
		persistedCount, err = db.GetValidatorCountByFilter(ctx, dbtypes.ValidatorFilter{}, uint64(currentEpoch))
		if err != nil {
			bs.logger.Warnf("error counting persisted validators: %v", err)
			return nil, 0
		}
	}

	cachedResults := make([]ValidatorWithIndex, 0, 1000)
	cachedIndexes := newValidatorIndexSet(bs.beaconIndexer.GetValidatorSetSize())
	supersededRows := make([]phase0.ValidatorIndex, 0, 1000) // cached entries that supersede a db row

	// get matching entries from cached validators
	bs.beaconIndexer.StreamActiveValidatorDataForRoot(canonicalHead.Root, false, &currentEpoch, func(index phase0.ValidatorIndex, flags uint16, activeData *beacon.ValidatorData, validator *all.Validator) error {
		if validator == nil {
			return nil
		}
		cachedIndexes.add(index)
		if uint64(index) < persistedCount {
			supersededRows = append(supersededRows, index)
		}

		if filter.MinIndex != nil && index < phase0.ValidatorIndex(*filter.MinIndex) {
			return nil
		}
		if filter.MaxIndex != nil && index > phase0.ValidatorIndex(*filter.MaxIndex) {
			return nil
		}
		if len(filter.Indices) > 0 && !slices.Contains(filter.Indices, index) {
			return nil
		}
		if len(filter.PubKey) > 0 {
			pubkeylen := len(filter.PubKey)
			if pubkeylen > 48 {
				pubkeylen = 48
			}
			pubkey := types.ValidatorKey(validator)
			if !bytes.Equal(pubkey[:pubkeylen], filter.PubKey) {
				return nil
			}
		}
		if filter.WithdrawalAddress != nil {
			address, hasAddress := types.ValidatorWithdrawalAddress(validator)
			if !hasAddress || !bytes.Equal(address, filter.WithdrawalAddress[:]) {
				return nil
			}
		}
		if filter.WithdrawalCreds != nil && !bytes.Equal(types.ValidatorCredentials(validator), filter.WithdrawalCreds) {
			return nil
		}
		if len(filter.WithdrawalCredTypes) > 0 && !slices.Contains(filter.WithdrawalCredTypes, types.ValidatorCredType(validator)) {
			return nil
		}
		if filter.ValidatorName != "" {
			vname := bs.validatorNames.GetValidatorName(uint64(index))
			if !strings.Contains(vname, filter.ValidatorName) {
				return nil
			}
		}

		if len(filter.Status) > 0 {
			var balancePtr *phase0.Gwei
			if balances != nil && len(balances) > int(index) {
				balancePtr = &balances[index]
			}
			validatorState := utils.ValidatorToState(validator, balancePtr, currentEpoch, beacon.FarFutureEpoch)
			if !slices.Contains(filter.Status, validatorState) {
				return nil
			}
		}

		cachedResults = append(cachedResults, ValidatorWithIndex{
			Index:     index,
			Validator: validator,
		})

		return nil
	})

	// get matching entries from DB. With a limit, only the rows the requested window can
	// reach are fetched and the total count is computed separately instead of by walking
	// all matches. The window needs at most offset+limit db rows that are not superseded
	// by a cached state (cached matches only take positions away from db rows), and only
	// cached entries with a db row can supersede one, so fetching that many extra rows
	// covers the window whenever the db orders by the same key the merge sorts by. The
	// balance orders merge by the current balance from the beacon cache while the db can
	// only order by effective balance (a whole-ETH quantity most validators tie on), so a
	// bounded fetch would pick an arbitrary slice of that tie group; they keep the full
	// fetch.
	// Right after a restart against a stale db, or while a large finalization update is
	// still being persisted, most rows can be superseded; the bounded fetch and the
	// chunked superseded-rows count would then cost more than the plain full walk, so
	// the full fetch (whose merge counts exactly) is used until the backlog drains.
	dbLimit := uint64(0)
	boundedFetch := filter.Limit > 0 && !sortsByCurrentBalance(filter.OrderBy, balances) &&
		len(supersededRows) <= maxBoundedSupersededRows
	if boundedFetch {
		dbLimit = filter.Offset + filter.Limit + uint64(len(supersededRows))
	}
	dbIndexes, err := db.GetValidatorIndexesByFilter(ctx, *filter, uint64(currentEpoch), dbLimit)
	if err != nil {
		bs.logger.Warnf("error getting validator indexes by filter: %v", err)
		return nil, 0
	}

	// sort results. Every order breaks ties by validator index, matching the db query, so
	// the cached entries and the db rows are merged along one total order.
	var sortFn func(valA, valB ValidatorWithIndex) bool
	byKey := func(desc bool, compareKey func(valA, valB ValidatorWithIndex) int) func(valA, valB ValidatorWithIndex) bool {
		return func(valA, valB ValidatorWithIndex) bool {
			order := compareKey(valA, valB)
			if order == 0 {
				order = cmp.Compare(valA.Index, valB.Index)
			}
			if desc {
				return order > 0
			}
			return order < 0
		}
	}
	byIndex := func(valA, valB ValidatorWithIndex) int { return 0 }
	byPubKey := func(valA, valB ValidatorWithIndex) int {
		return bytes.Compare(valA.Validator.PublicKey[:], valB.Validator.PublicKey[:])
	}
	byBalance := func(valA, valB ValidatorWithIndex) int {
		if balances == nil {
			return cmp.Compare(valA.Validator.EffectiveBalance, valB.Validator.EffectiveBalance)
		}
		return cmp.Compare(balanceAt(balances, valA.Index), balanceAt(balances, valB.Index))
	}
	byActivationEpoch := func(valA, valB ValidatorWithIndex) int {
		return cmp.Compare(valA.Validator.ActivationEpoch, valB.Validator.ActivationEpoch)
	}
	byExitEpoch := func(valA, valB ValidatorWithIndex) int {
		return cmp.Compare(valA.Validator.ExitEpoch, valB.Validator.ExitEpoch)
	}
	byWithdrawableEpoch := func(valA, valB ValidatorWithIndex) int {
		return cmp.Compare(valA.Validator.WithdrawableEpoch, valB.Validator.WithdrawableEpoch)
	}

	switch filter.OrderBy {
	case dbtypes.ValidatorOrderIndexAsc:
		sortFn = byKey(false, byIndex)
	case dbtypes.ValidatorOrderIndexDesc:
		sortFn = byKey(true, byIndex)
	case dbtypes.ValidatorOrderPubKeyAsc:
		sortFn = byKey(false, byPubKey)
	case dbtypes.ValidatorOrderPubKeyDesc:
		sortFn = byKey(true, byPubKey)
	case dbtypes.ValidatorOrderBalanceAsc:
		sortFn = byKey(false, byBalance)
	case dbtypes.ValidatorOrderBalanceDesc:
		sortFn = byKey(true, byBalance)
	case dbtypes.ValidatorOrderActivationEpochAsc:
		sortFn = byKey(false, byActivationEpoch)
	case dbtypes.ValidatorOrderActivationEpochDesc:
		sortFn = byKey(true, byActivationEpoch)
	case dbtypes.ValidatorOrderExitEpochAsc:
		sortFn = byKey(false, byExitEpoch)
	case dbtypes.ValidatorOrderExitEpochDesc:
		sortFn = byKey(true, byExitEpoch)
	case dbtypes.ValidatorOrderWithdrawableEpochAsc:
		sortFn = byKey(false, byWithdrawableEpoch)
	case dbtypes.ValidatorOrderWithdrawableEpochDesc:
		sortFn = byKey(true, byWithdrawableEpoch)
	}

	// The db orders the balance sorts by effective balance; with current balances at hand
	// the fetched rows are re-sorted by those, tie-broken by index like everything else.
	if sortsByCurrentBalance(filter.OrderBy, balances) {
		desc := filter.OrderBy == dbtypes.ValidatorOrderBalanceDesc
		sort.Slice(dbIndexes, func(i, j int) bool {
			order := cmp.Compare(balanceAt(balances, phase0.ValidatorIndex(dbIndexes[i])), balanceAt(balances, phase0.ValidatorIndex(dbIndexes[j])))
			if order == 0 {
				order = cmp.Compare(dbIndexes[i], dbIndexes[j])
			}
			if desc {
				return order > 0
			}
			return order < 0
		})
	}

	sort.Slice(cachedResults, func(i, j int) bool {
		return sortFn(cachedResults[i], cachedResults[j])
	})

	// stream validator set from db and merge cached results
	resCap := filter.Limit
	if resCap == 0 {
		resCap = uint64(len(cachedResults) + len(dbIndexes))
	}
	result := make([]v1all.Validator, 0, resCap)
	cachedIndex := 0
	matchingCount := uint64(0)
	resultCount := uint64(0)
	dbEntryCount := uint64(0)

	db.StreamValidatorsByIndexes(ctx, dbIndexes, func(validator *dbtypes.Validator) bool {
		dbEntryCount++
		validatorWithIndex := ValidatorWithIndex{
			Index:     phase0.ValidatorIndex(validator.ValidatorIndex),
			Validator: beacon.UnwrapDbValidator(validator),
		}

		for cachedIndex < len(cachedResults) && (cachedResults[cachedIndex].Index == validatorWithIndex.Index || sortFn(cachedResults[cachedIndex], validatorWithIndex)) {
			if matchingCount >= filter.Offset {
				balance := phase0.Gwei(0)
				var balancePtr *phase0.Gwei
				if balances != nil && len(balances) > int(cachedResults[cachedIndex].Index) {
					balance = balances[cachedResults[cachedIndex].Index]
					balancePtr = &balance
				}
				result = append(result, v1all.Validator{
					Index:     cachedResults[cachedIndex].Index,
					Balance:   balance,
					Status:    utils.ValidatorToState(cachedResults[cachedIndex].Validator, balancePtr, currentEpoch, beacon.FarFutureEpoch),
					Validator: cachedResults[cachedIndex].Validator,
				})
				resultCount++
			}
			matchingCount++
			cachedIndex++

			if filter.Limit > 0 && resultCount >= filter.Limit {
				return false // stop streaming
			}
		}

		if cachedIndexes.has(phase0.ValidatorIndex(validator.ValidatorIndex)) {
			return true // skip this index, cache entry is newer
		}

		if matchingCount >= filter.Offset {
			balance := phase0.Gwei(0)
			var balancePtr *phase0.Gwei
			if balances != nil && len(balances) > int(validator.ValidatorIndex) {
				balance = balances[validator.ValidatorIndex]
				balancePtr = &balance
			}
			validatorData := beacon.UnwrapDbValidator(validator)
			result = append(result, v1all.Validator{
				Index:     phase0.ValidatorIndex(validator.ValidatorIndex),
				Balance:   balance,
				Status:    utils.ValidatorToState(validatorData, balancePtr, currentEpoch, beacon.FarFutureEpoch),
				Validator: validatorData,
			})
			resultCount++
		}
		matchingCount++

		if filter.Limit > 0 && resultCount >= filter.Limit {
			return false // stop streaming
		}

		return true // get more from db
	})

	for cachedIndex < len(cachedResults) && (filter.Limit == 0 || resultCount < filter.Limit) {
		if matchingCount >= filter.Offset {
			balance := phase0.Gwei(0)
			index := int(cachedResults[cachedIndex].Index)
			var balancePtr *phase0.Gwei
			if balances != nil && len(balances) > index {
				balance = balances[index]
				balancePtr = &balance
			}
			result = append(result, v1all.Validator{
				Index:     phase0.ValidatorIndex(index),
				Balance:   balance,
				Status:    utils.ValidatorToState(cachedResults[cachedIndex].Validator, balancePtr, currentEpoch, beacon.FarFutureEpoch),
				Validator: cachedResults[cachedIndex].Validator,
			})
			resultCount++
		}
		matchingCount++
		cachedIndex++
	}

	if boundedFetch {
		totalCount, err := bs.countFilteredValidators(ctx, filter, currentEpoch, cachedResults, supersededRows)
		if err != nil {
			bs.logger.Warnf("error counting validators by filter: %v", err)
			return nil, 0
		}
		return result, totalCount
	}

	// add remaining cached results
	matchingCount += uint64(len(cachedResults) - cachedIndex)

	// add remaining db results
	remainingDbCount := uint64(0)
	for i := dbEntryCount; i < uint64(len(dbIndexes)); i++ {
		if cachedIndexes.has(phase0.ValidatorIndex(dbIndexes[i])) {
			continue
		}
		remainingDbCount++
	}
	matchingCount += remainingDbCount

	return result, matchingCount
}

// countFilteredValidators returns the number of validators matching the filter across
// db and cache, so that it equals what a full merge would list: every db row that
// matches the filter, minus the matching rows the merge skips because a cached state
// supersedes them, plus every cached match (whether or not it has a db row). The
// superseded rows are counted with the same filter predicate so both counts agree on
// what matches; their index list is chunked to stay within the query parameter limit.
func (bs *ChainService) countFilteredValidators(ctx context.Context, filter *dbtypes.ValidatorFilter, currentEpoch phase0.Epoch, cachedResults []ValidatorWithIndex, supersededRows []phase0.ValidatorIndex) (uint64, error) {
	dbCount, err := db.GetValidatorCountByFilter(ctx, *filter, uint64(currentEpoch))
	if err != nil {
		return 0, err
	}

	supersededMatches, err := bs.countSupersededValidatorRows(ctx, filter, currentEpoch, supersededRows)
	if err != nil {
		return 0, err
	}

	return dbCount - supersededMatches + uint64(len(cachedResults)), nil
}

// supersededRowsChunkSize bounds the index list of one superseded-rows count query.
// maxBoundedSupersededRows is the number of superseded rows above which the bounded
// fetch is not worth it and the full fetch is used instead.
const (
	supersededRowsChunkSize  = 5000
	maxBoundedSupersededRows = 50000
)

// countSupersededValidatorRows counts the db rows among supersededRows that match the
// filter. A filter that already selects explicit indices is narrowed to those first,
// since only rows it can match at all are counted in dbCount.
func (bs *ChainService) countSupersededValidatorRows(ctx context.Context, filter *dbtypes.ValidatorFilter, currentEpoch phase0.Epoch, supersededRows []phase0.ValidatorIndex) (uint64, error) {
	if len(filter.Indices) > 0 {
		narrowed := make([]phase0.ValidatorIndex, 0, len(supersededRows))
		for _, index := range supersededRows {
			if slices.Contains(filter.Indices, index) {
				narrowed = append(narrowed, index)
			}
		}
		supersededRows = narrowed
	}

	total := uint64(0)
	for start := 0; start < len(supersededRows); start += supersededRowsChunkSize {
		end := min(start+supersededRowsChunkSize, len(supersededRows))

		chunkFilter := *filter
		chunkFilter.Indices = supersededRows[start:end]

		count, err := db.GetValidatorCountByFilter(ctx, chunkFilter, uint64(currentEpoch))
		if err != nil {
			return 0, err
		}
		total += count
	}

	return total, nil
}

// validatorIndexSet is a bitset over validator indexes. It replaces a map for the
// cached-index membership test in the validator set merge, which would otherwise be
// filled once per cached validator on every page build.
type validatorIndexSet []uint64

func newValidatorIndexSet(size uint64) validatorIndexSet {
	return make(validatorIndexSet, (size+63)/64)
}

func (set *validatorIndexSet) add(index phase0.ValidatorIndex) {
	word := uint64(index) / 64
	if word >= uint64(len(*set)) {
		*set = append(*set, make(validatorIndexSet, word-uint64(len(*set))+1)...)
	}
	(*set)[word] |= 1 << (uint64(index) % 64)
}

func (set validatorIndexSet) has(index phase0.ValidatorIndex) bool {
	word := uint64(index) / 64
	return word < uint64(len(set)) && set[word]&(1<<(uint64(index)%64)) != 0
}
