package beacon

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon/duties"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	"github.com/mashingan/smapping"
	dynssz "github.com/pk910/dynamic-ssz"
)

// EpochStats holds the epoch-specific information based on the underlying dependent beacon state.
type EpochStats struct {
	epoch          phase0.Epoch
	dependentRoot  phase0.Root
	dependentState *epochState

	requestedMutex  sync.Mutex
	requestedBy     []*Client
	readyChanMutex  sync.Mutex
	readyChan       chan bool
	processingMutex sync.Mutex
	ready           bool
	processing      bool
	isInDb          bool

	// gloasOnboardingStored records that the builder deposits onboarded by the
	// upgrade_to_gloas fork transition have been copied into the builder deposit tables for
	// this dependent root, so repeated processState runs don't rewrite thousands of rows.
	gloasOnboardingStored bool

	precalcBaseRoot phase0.Root
	precalcValues   *EpochStatsValues
	values          *EpochStatsValues
	prunedValues    *EpochStatsValues

	prunedEpochAggregations []*dbtypes.UnfinalizedEpoch
}

// EpochStatsValues holds the values for the epoch-specific information.
type EpochStatsValues struct {
	RandaoMix                 phase0.Hash32
	NextRandaoMix             phase0.Hash32
	DependentExecutionHash    phase0.Hash32
	ActiveIndices             []phase0.ValidatorIndex
	EffectiveBalances         []uint32                   // effective balance in full ETH of last epoch for pre-fulu stats, effective balance in full ETH of current epoch for fulu+ stats
	SlashedIndices            []duties.ActiveIndiceIndex // positions into ActiveIndices of active-but-slashed validators (usually empty); excluded from FFG target voting
	ProposerDuties            []phase0.ValidatorIndex
	AttesterDuties            [][][]duties.ActiveIndiceIndex
	SyncCommitteeDuties       []phase0.ValidatorIndex
	PtcDuties                 [][]duties.ActiveIndiceIndex // [slot_index][ptc_member_index] - PTC duties for Gloas+ epochs
	AttestingIndices          []duties.ActiveIndiceIndex   // positions into ActiveIndices of the attesting set (core and orbit) of Izar epochs
	AttestingBalance          phase0.Gwei                  // effective balance of the attesting set of Izar epochs
	AttestingCore             []duties.ActiveIndiceIndex
	OrbitCandidateCount       uint64
	CoreEntryBalance          phase0.Gwei
	ActiveValidators          uint64
	TotalBalance              phase0.Gwei
	ActiveBalance             phase0.Gwei
	EffectiveBalance          phase0.Gwei
	FirstDepositIndex         uint64
	PendingWithdrawals        []electra.PendingPartialWithdrawal
	BuilderPendingWithdrawals []gloas.BuilderPendingWithdrawal
	DelayedBuilderPaymentRefs []uint16 // references to the slots of the delayed builder payments
	SourceBlockUid            uint64   // block UID of the source block (last block of parent epoch)
	PendingConsolidations     []electra.PendingConsolidation
	ConsolidatingBalance      phase0.Gwei
}

// CommitteeValidatorCount returns the number of validators the committees of the epoch are
// drawn from: the attesting set on pq epochs, all active validators before.
func (v *EpochStatsValues) CommitteeValidatorCount() uint64 {
	if v.AttestingIndices != nil {
		return uint64(len(v.AttestingIndices))
	}

	return v.ActiveValidators
}

// VotingBalance returns the effective balance of the validators that attest in the epoch: the
// attesting set on pq epochs, all active validators before.
func (v *EpochStatsValues) VotingBalance() phase0.Gwei {
	if v.AttestingIndices != nil || v.AttestingBalance > 0 {
		return v.AttestingBalance
	}

	return v.EffectiveBalance
}

// setAttestingIndices sets the attesting set of a pq epoch and its effective balance.
func (v *EpochStatsValues) setAttestingIndices(positions []duties.ActiveIndiceIndex) {
	v.AttestingIndices = positions
	v.AttestingBalance = 0
	for _, position := range positions {
		v.AttestingBalance += phase0.Gwei(v.EffectiveBalances[position]) * EtherGweiFactor
	}
}

// prepareDutiesState restricts the committees and proposers of a pq epoch to the attesting set
// and the unslashed validators. It reports whether the committees of the epoch can be computed,
// which they cannot for a pq epoch whose attesting set is unknown.
func (v *EpochStatsValues) prepareDutiesState(specs *consensus.ChainSpec, epoch phase0.Epoch, state *duties.BeaconState) bool {
	if !specs.IsIzarActive(epoch) {
		return true
	}

	slashed := make(map[duties.ActiveIndiceIndex]struct{}, len(v.SlashedIndices))
	for _, position := range v.SlashedIndices {
		slashed[position] = struct{}{}
	}

	state.ProposerIndices = make([]duties.ActiveIndiceIndex, 0, len(v.ActiveIndices))
	for position := range v.ActiveIndices {
		if _, ok := slashed[duties.ActiveIndiceIndex(position)]; !ok {
			state.ProposerIndices = append(state.ProposerIndices, duties.ActiveIndiceIndex(position))
		}
	}

	state.AttestingIndices = v.AttestingIndices

	return v.AttestingIndices != nil
}

// loadAttestingSet sets the attesting set of a pq epoch from the state that holds it.
func (v *EpochStatsValues) loadAttestingSet(specs *consensus.ChainSpec, epoch phase0.Epoch, state *epochState) error {
	if !specs.IsIzarActive(epoch) || state == nil {
		return nil
	}

	attestingSet := state.getAttestingSet(epoch)
	if attestingSet == nil {
		return fmt.Errorf("the state holds no attesting set for epoch %v", epoch)
	}

	positions, err := duties.GetAttestingIndices(attestingSet, v.ActiveIndices)
	if err != nil {
		return err
	}

	corePositions := make([]duties.ActiveIndiceIndex, len(attestingSet.Core))
	for i, member := range attestingSet.Core {
		position, found := slices.BinarySearch(v.ActiveIndices, member)
		if !found {
			return fmt.Errorf("core member %d of epoch %d is not active", member, epoch)
		}
		corePositions[i] = duties.ActiveIndiceIndex(position)
	}

	v.setAttestingIndices(positions)
	v.AttestingCore = corePositions
	v.OrbitCandidateCount = attestingSet.OrbitCandidateCount

	return nil
}

// IsAttesting reports whether the validator is in the attesting set of an Izar epoch.
func (v *EpochStatsValues) IsAttesting(index phase0.ValidatorIndex) bool {
	position, found := slices.BinarySearch(v.ActiveIndices, index)
	if !found {
		return false
	}

	_, found = slices.BinarySearch(v.AttestingIndices, duties.ActiveIndiceIndex(position))

	return found
}

// HasCoreAndOrbit reports whether the values hold the attesting set split of a pq epoch.
func (v *EpochStatsValues) HasCoreAndOrbit() bool {
	return v != nil && v.AttestingIndices != nil && v.AttestingCore != nil
}

// GetCoreAndOrbit returns the core of a pq epoch in core rank order and its orbit sorted by
// validator index, ok is false if the epoch holds no attesting set split.
func (v *EpochStatsValues) GetCoreAndOrbit() (core []phase0.ValidatorIndex, orbit []phase0.ValidatorIndex, ok bool) {
	if !v.HasCoreAndOrbit() {
		return nil, nil, false
	}

	inCore := make(map[duties.ActiveIndiceIndex]struct{}, len(v.AttestingCore))
	core = make([]phase0.ValidatorIndex, len(v.AttestingCore))
	for i, position := range v.AttestingCore {
		inCore[position] = struct{}{}
		core[i] = v.ActiveIndices[position]
	}

	orbit = make([]phase0.ValidatorIndex, 0, len(v.AttestingIndices)-len(v.AttestingCore))
	for _, position := range v.AttestingIndices {
		if _, found := inCore[position]; !found {
			orbit = append(orbit, v.ActiveIndices[position])
		}
	}

	return core, orbit, true
}

// EpochStatsPacked holds the packed values for the epoch-specific information.
//
//	generate ssz: (this is really ugly, needs path patching and post-fixing to work)
//	sszgen --suffix ssz --path . --include $GOPATH/pkg/mod/github.com/ethpandaops/go-eth2-client\@v0.26.0/spec/phase0,$GOPATH/pkg/mod/github.com/ethpandaops/go-eth2-client\@v0.26.0/spec/electra --objs EpochStatsPacked
type EpochStatsPacked struct {
	ActiveValidators          []EpochStatsPackedValidator `ssz-max:"10000000"`
	ProposerDuties            []phase0.ValidatorIndex     `ssz-max:"100"`
	SyncCommitteeDuties       []phase0.ValidatorIndex     `ssz-max:"10000"`
	RandaoMix                 phase0.Hash32               `ssz-size:"32"`
	NextRandaoMix             phase0.Hash32               `ssz-size:"32"`
	DependentExecutionHash    phase0.Hash32               `ssz-size:"32"`
	TotalBalance              phase0.Gwei
	ActiveBalance             phase0.Gwei
	FirstDepositIndex         uint64
	PendingWithdrawals        []electra.PendingPartialWithdrawal `ssz-max:"10000000"`
	BuilderPendingWithdrawals []gloas.BuilderPendingWithdrawal   `ssz-max:"10000000"`
	DelayedBuilderPaymentRefs []uint16                           `ssz-max:"10000000"`
	SourceBlockUid            uint64
	PendingConsolidations     []electra.PendingConsolidation `ssz-max:"10000000"`
	ConsolidatingBalance      phase0.Gwei
	SlashedIndices            []uint32 `ssz-max:"10000000"` // positions into ActiveValidators of active-but-slashed validators
	AttestingIndices          []uint32 `ssz-max:"10000000"` // positions into ActiveValidators of the Izar attesting set
	AttestingCore             []uint32 `ssz-max:"10000000"`
	OrbitCandidateCount       uint64
	CoreEntryBalance          phase0.Gwei
}

// EpochStatsPackedValidator holds the packed values for an active validator.
type EpochStatsPackedValidator struct {
	ValidatorIndexOffset uint32 // offset to the previous index in the list (this is smaller than storing the full validator index)
	EffectiveBalanceEth  uint32 // effective balance in full ETH
}

// newEpochStats creates a new EpochStats instance.
func newEpochStats(epoch phase0.Epoch, dependentRoot phase0.Root) *EpochStats {
	stats := &EpochStats{
		epoch:         epoch,
		dependentRoot: dependentRoot,
		requestedBy:   make([]*Client, 0),
	}

	return stats
}

func (es *EpochStats) GetEpoch() phase0.Epoch {
	return es.epoch
}

func (es *EpochStats) GetDependentRoot() phase0.Root {
	return es.dependentRoot
}

// addRequestedBy adds a client to the list of clients that have requested this EpochStats.
func (es *EpochStats) addRequestedBy(client *Client) bool {
	es.requestedMutex.Lock()
	defer es.requestedMutex.Unlock()

	for _, c := range es.requestedBy {
		if c == client {
			return false
		}
	}

	es.requestedBy = append(es.requestedBy, client)
	return true
}

// getRequestedBy returns a copy of the list of clients that have requested this EpochStats.
func (es *EpochStats) getRequestedBy() []*Client {
	es.requestedMutex.Lock()
	defer es.requestedMutex.Unlock()

	clients := make([]*Client, len(es.requestedBy))
	copy(clients, es.requestedBy)

	return clients
}

func (es *EpochStats) restoreFromDb(dbDuty *dbtypes.UnfinalizedDuty, chainState *consensus.ChainState, withDuties bool) error {
	if es.ready {
		return nil
	}

	values, err := es.parsePackedSSZ(chainState, dbDuty.DutiesSSZ, withDuties)
	if err != nil {
		return err
	}

	es.values = values
	es.setStatsReady()

	return nil
}

func (es *EpochStats) setStatsReady() {
	es.readyChanMutex.Lock()
	defer es.readyChanMutex.Unlock()

	es.ready = true
	if es.readyChan != nil {
		close(es.readyChan)
		es.readyChan = nil
	}
}

// marshalSSZ marshals the EpochStats values using SSZ.
func (es *EpochStats) buildPackedSSZ() ([]byte, error) {
	if es.values == nil {
		return nil, fmt.Errorf("no values to marshal")
	}

	slashedIndices := make([]uint32, len(es.values.SlashedIndices))
	for i, activeIndiceIndex := range es.values.SlashedIndices {
		slashedIndices[i] = uint32(activeIndiceIndex)
	}

	var attestingIndices []uint32
	if es.values.AttestingIndices != nil {
		attestingIndices = make([]uint32, len(es.values.AttestingIndices))
		for i, activeIndiceIndex := range es.values.AttestingIndices {
			attestingIndices[i] = uint32(activeIndiceIndex)
		}
	}

	var attestingCore []uint32
	if es.values.AttestingCore != nil {
		attestingCore = make([]uint32, len(es.values.AttestingCore))
		for i, activeIndiceIndex := range es.values.AttestingCore {
			attestingCore[i] = uint32(activeIndiceIndex)
		}
	}

	packedValues := &EpochStatsPacked{
		ActiveValidators:          make([]EpochStatsPackedValidator, es.values.ActiveValidators),
		ProposerDuties:            es.values.ProposerDuties,
		SyncCommitteeDuties:       es.values.SyncCommitteeDuties,
		RandaoMix:                 es.values.RandaoMix,
		NextRandaoMix:             es.values.NextRandaoMix,
		DependentExecutionHash:    es.values.DependentExecutionHash,
		TotalBalance:              es.values.TotalBalance,
		ActiveBalance:             es.values.ActiveBalance,
		FirstDepositIndex:         es.values.FirstDepositIndex,
		PendingWithdrawals:        es.values.PendingWithdrawals,
		PendingConsolidations:     es.values.PendingConsolidations,
		BuilderPendingWithdrawals: es.values.BuilderPendingWithdrawals,
		DelayedBuilderPaymentRefs: es.values.DelayedBuilderPaymentRefs,
		SourceBlockUid:            es.values.SourceBlockUid,
		ConsolidatingBalance:      es.values.ConsolidatingBalance,
		SlashedIndices:            slashedIndices,
		AttestingIndices:          attestingIndices,
		AttestingCore:             attestingCore,
		OrbitCandidateCount:       es.values.OrbitCandidateCount,
		CoreEntryBalance:          es.values.CoreEntryBalance,
	}

	lastValidatorIndex := phase0.ValidatorIndex(0)
	for i, validatorIndex := range es.values.ActiveIndices {
		validatorOffset := uint32(validatorIndex - lastValidatorIndex)
		lastValidatorIndex = validatorIndex

		packedValues.ActiveValidators[i] = EpochStatsPackedValidator{
			ValidatorIndexOffset: validatorOffset,
			EffectiveBalanceEth:  es.values.EffectiveBalances[i],
		}
	}

	rawSsz, err := dynssz.GetGlobalDynSsz().MarshalSSZ(packedValues)
	if err != nil {
		return nil, err
	}

	return compressBytes(rawSsz), nil
}

// unmarshalSSZ unmarshals the EpochStats values using the provided SSZ bytes.
// skips computing attester duties if withCommittees is false to speed up the process.
func (es *EpochStats) parsePackedSSZ(chainState *consensus.ChainState, ssz []byte, withDuties bool) (*EpochStatsValues, error) {
	if len(ssz) == 0 {
		return nil, nil
	}

	if d, err := decompressBytes(ssz); err != nil {
		return nil, err
	} else {
		ssz = d
	}

	packedValues := &EpochStatsPacked{}
	if err := dynssz.GetGlobalDynSsz().UnmarshalSSZ(packedValues, ssz); err != nil {
		return nil, err
	}

	values := &EpochStatsValues{
		RandaoMix:                 packedValues.RandaoMix,
		NextRandaoMix:             packedValues.NextRandaoMix,
		DependentExecutionHash:    packedValues.DependentExecutionHash,
		ActiveIndices:             make([]phase0.ValidatorIndex, len(packedValues.ActiveValidators)),
		EffectiveBalances:         make([]uint32, len(packedValues.ActiveValidators)),
		ProposerDuties:            packedValues.ProposerDuties,
		SyncCommitteeDuties:       packedValues.SyncCommitteeDuties,
		TotalBalance:              packedValues.TotalBalance,
		ActiveBalance:             packedValues.ActiveBalance,
		EffectiveBalance:          0,
		FirstDepositIndex:         packedValues.FirstDepositIndex,
		PendingWithdrawals:        packedValues.PendingWithdrawals,
		PendingConsolidations:     packedValues.PendingConsolidations,
		BuilderPendingWithdrawals: packedValues.BuilderPendingWithdrawals,
		DelayedBuilderPaymentRefs: packedValues.DelayedBuilderPaymentRefs,
		SourceBlockUid:            packedValues.SourceBlockUid,
		ConsolidatingBalance:      packedValues.ConsolidatingBalance,
	}

	lastValidatorIndex := phase0.ValidatorIndex(0)
	for i, packedValidator := range packedValues.ActiveValidators {
		validatorIndex := lastValidatorIndex + phase0.ValidatorIndex(packedValidator.ValidatorIndexOffset)
		lastValidatorIndex = validatorIndex

		values.EffectiveBalances[i] = packedValidator.EffectiveBalanceEth
		values.EffectiveBalance += phase0.Gwei(packedValidator.EffectiveBalanceEth) * EtherGweiFactor
		values.ActiveIndices[i] = validatorIndex
	}

	if len(packedValues.SlashedIndices) > 0 {
		values.SlashedIndices = make([]duties.ActiveIndiceIndex, len(packedValues.SlashedIndices))
		for i, activeIndiceIndex := range packedValues.SlashedIndices {
			values.SlashedIndices[i] = duties.ActiveIndiceIndex(activeIndiceIndex)
		}
	}

	if len(packedValues.AttestingIndices) > 0 {
		attestingIndices := make([]duties.ActiveIndiceIndex, len(packedValues.AttestingIndices))
		for i, activeIndiceIndex := range packedValues.AttestingIndices {
			if uint64(activeIndiceIndex) >= uint64(len(values.ActiveIndices)) {
				return nil, fmt.Errorf("attesting index %v out of range", activeIndiceIndex)
			}
			attestingIndices[i] = duties.ActiveIndiceIndex(activeIndiceIndex)
		}
		values.setAttestingIndices(attestingIndices)

		attestingCore := make([]duties.ActiveIndiceIndex, len(packedValues.AttestingCore))
		for i, activeIndiceIndex := range packedValues.AttestingCore {
			if uint64(activeIndiceIndex) >= uint64(len(values.ActiveIndices)) {
				return nil, fmt.Errorf("core index %v out of range", activeIndiceIndex)
			}
			attestingCore[i] = duties.ActiveIndiceIndex(activeIndiceIndex)
		}
		values.AttestingCore = attestingCore
		values.OrbitCandidateCount = packedValues.OrbitCandidateCount
		values.CoreEntryBalance = packedValues.CoreEntryBalance
	}

	values.ActiveValidators = uint64(len(packedValues.ActiveValidators))

	if withDuties {
		beaconState := &duties.BeaconState{
			RandaoMix: &values.RandaoMix,
			GetActiveCount: func() uint64 {
				return values.ActiveValidators
			},
			GetEffectiveBalance: func(index duties.ActiveIndiceIndex) phase0.Gwei {
				return phase0.Gwei(values.EffectiveBalances[index]) * EtherGweiFactor
			},
		}
		hasCommittees := values.prepareDutiesState(chainState.GetSpecs(), es.epoch, beaconState)

		// compute proposers
		proposerDuties := []phase0.ValidatorIndex{}
		for slot := chainState.EpochToSlot(es.epoch); slot < chainState.EpochToSlot(es.epoch+1); slot++ {
			proposer, err := duties.GetProposerIndex(chainState.GetSpecs(), beaconState, slot)
			proposerIndex := phase0.ValidatorIndex(math.MaxInt64)
			if err == nil {
				proposerIndex = values.ActiveIndices[proposer]
			}

			proposerDuties = append(proposerDuties, proposerIndex)
		}

		if len(values.ProposerDuties) == 0 {
			values.ProposerDuties = proposerDuties
		}
		if beaconState.RandaoMix != nil {
			values.RandaoMix = *beaconState.RandaoMix
		}

		// compute committees
		var attesterDuties [][][]duties.ActiveIndiceIndex
		if hasCommittees {
			attesterDuties, _ = duties.GetAttesterDuties(chainState.GetSpecs(), beaconState, es.epoch)
		}
		values.AttesterDuties = attesterDuties

		// compute PTC duties (Gloas+ only)
		if chainState.IsEip7732Enabled(es.epoch) && attesterDuties != nil {
			ptcDuties := make([][]duties.ActiveIndiceIndex, chainState.GetSpecs().SlotsPerEpoch)
			for slotIndex := uint64(0); slotIndex < chainState.GetSpecs().SlotsPerEpoch; slotIndex++ {
				slot := chainState.EpochToSlot(es.epoch) + phase0.Slot(slotIndex)
				ptc, _ := duties.GetPtcDuties(chainState.GetSpecs(), beaconState, attesterDuties[slotIndex], slot)
				ptcDuties[slotIndex] = ptc
			}
			values.PtcDuties = ptcDuties
		}
	}

	return values, nil
}

// packValues packs the EpochStats values.
func (es *EpochStats) pruneValues() {
	if es.values == nil {
		return
	}

	es.prunedValues = &EpochStatsValues{
		RandaoMix:              es.values.RandaoMix,
		NextRandaoMix:          es.values.NextRandaoMix,
		DependentExecutionHash: es.values.DependentExecutionHash,
		EffectiveBalances:      nil, // prune
		SlashedIndices:         es.values.SlashedIndices,
		ProposerDuties:         es.values.ProposerDuties,
		AttesterDuties:         nil, // prune
		SyncCommitteeDuties:    es.values.SyncCommitteeDuties,
		PtcDuties:              nil, // prune - only needed for recent epochs
		AttestingIndices:       nil, // prune
		AttestingCore:          nil,
		OrbitCandidateCount:    es.values.OrbitCandidateCount,
		CoreEntryBalance:       es.values.CoreEntryBalance,
		AttestingBalance:       es.values.AttestingBalance,
		ActiveValidators:       es.values.ActiveValidators,
		TotalBalance:           es.values.TotalBalance,
		ActiveBalance:          es.values.ActiveBalance,
		EffectiveBalance:       es.values.EffectiveBalance,
		FirstDepositIndex:      es.values.FirstDepositIndex,
		PendingWithdrawals:     nil, // prune
		PendingConsolidations:  nil, // prune
	}

	es.values = nil
}

func (es *EpochStats) loadValuesFromDb(ctx context.Context, chainState *consensus.ChainState) *EpochStatsValues {
	if !es.isInDb {
		return nil
	}

	dbDuty := db.GetUnfinalizedDuty(ctx, uint64(es.epoch), es.dependentRoot[:])
	if dbDuty == nil {
		return nil
	}

	values, err := es.parsePackedSSZ(chainState, dbDuty.DutiesSSZ, true)
	if err != nil {
		return nil
	}

	return values
}

// processState processes the epoch state and computes proposer and attester duties.
// It runs in a separate goroutine, so it recovers from panics to avoid taking down
// the whole process if any of the derived computations hit unexpected data.
func (es *EpochStats) processState(indexer *Indexer, validatorSet []*all.Validator, loadDuration time.Duration) {
	defer utils.HandleSubroutinePanic("indexer.beacon.EpochStats.processState", nil)

	// Only process states that have been fully loaded. A dependent state whose load was
	// cancelled (e.g. context deadline exceeded) or pruned must not be processed, as its
	// derived data (validator set, balances, duties) is missing or incomplete.
	if es.dependentState == nil || es.dependentState.loadingStatus.Load() != 2 {
		return
	}

	// processState is executed in a separate goroutine. Here we copy dependentState to
	// avoid the epoch cache pruner from setting dependentState to nil while we are processing.
	dependentState := es.dependentState

	es.processingMutex.Lock()
	if es.processing {
		es.processingMutex.Unlock()
		return
	}

	es.processing = true
	es.processingMutex.Unlock()

	defer func() {
		es.processing = false
	}()

	t1 := time.Now()

	chainState := indexer.consensusPool.GetChainState()
	values := &EpochStatsValues{
		DependentExecutionHash: dependentState.latestExecutionHash,
		ActiveIndices:          make([]phase0.ValidatorIndex, 0),
		EffectiveBalances:      make([]uint32, 0),
		SyncCommitteeDuties:    dependentState.syncCommittee,
		TotalBalance:           0,
		ActiveBalance:          0,
		EffectiveBalance:       0,
		FirstDepositIndex:      dependentState.depositIndex,
		PendingWithdrawals:     make([]electra.PendingPartialWithdrawal, len(dependentState.pendingPartialWithdrawals)),
		PendingConsolidations:  make([]electra.PendingConsolidation, len(dependentState.pendingConsolidations)),
	}

	for i, pendingPartialWithdrawal := range dependentState.pendingPartialWithdrawals {
		values.PendingWithdrawals[i] = *pendingPartialWithdrawal
	}

	if len(dependentState.builderPendingWithdrawals) > 0 {
		values.BuilderPendingWithdrawals = make([]gloas.BuilderPendingWithdrawal, len(dependentState.builderPendingWithdrawals))
		for i, bpw := range dependentState.builderPendingWithdrawals {
			values.BuilderPendingWithdrawals[i] = *bpw
		}
	}
	values.DelayedBuilderPaymentRefs = dependentState.delayedBuilderPaymentRefs
	values.SourceBlockUid = dependentState.sourceBlockUid

	for i, pendingConsolidation := range dependentState.pendingConsolidations {
		srcIndex := pendingConsolidation.SourceIndex

		// validatorSet may be nil (e.g. when re-processing an already-loaded state, where
		// the caller relies on the validator cache instead) or shorter than the dependent
		// state's registry. Fall back to the validator cache for the dependent root in those
		// cases rather than indexing out of bounds.
		var srcValidator *all.Validator
		if int(srcIndex) < len(validatorSet) {
			srcValidator = validatorSet[srcIndex]
		} else {
			srcValidator = indexer.validatorCache.getValidatorByIndexAndRoot(srcIndex, es.dependentRoot)
		}

		if srcValidator != nil {
			values.ConsolidatingBalance += srcValidator.EffectiveBalance
		}

		values.PendingConsolidations[i] = *pendingConsolidation
	}

	if validatorSet != nil {
		for index, validator := range validatorSet {
			values.TotalBalance += dependentState.validatorBalances[index]
			if es.epoch >= validator.ActivationEpoch && es.epoch < validator.ExitEpoch {
				if validator.Slashed {
					values.SlashedIndices = append(values.SlashedIndices, duties.ActiveIndiceIndex(len(values.ActiveIndices)))
				}
				values.ActiveIndices = append(values.ActiveIndices, phase0.ValidatorIndex(index))
				values.EffectiveBalances = append(values.EffectiveBalances, uint32(validator.EffectiveBalance/EtherGweiFactor))
				values.EffectiveBalance += validator.EffectiveBalance
				values.ActiveBalance += dependentState.validatorBalances[index]
			}
		}

		values.ActiveValidators = uint64(len(values.ActiveIndices))
	} else {
		for _, balance := range dependentState.validatorBalances {
			values.TotalBalance += balance
		}

		// Fallback path (re-processing an already-loaded state): the slashed flag comes from the
		// validator cache rather than the raw dependent state, so it may lag by up to an epoch.
		indexer.validatorCache.streamValidatorSetForRoot(es.dependentRoot, true, &es.epoch, func(index phase0.ValidatorIndex, flags uint16, activeData *ValidatorData, validator *all.Validator) error {
			if validator != nil && validator.Slashed {
				values.SlashedIndices = append(values.SlashedIndices, duties.ActiveIndiceIndex(len(values.ActiveIndices)))
			}
			values.ActiveIndices = append(values.ActiveIndices, index)
			values.EffectiveBalances = append(values.EffectiveBalances, uint32(activeData.EffectiveBalance()/EtherGweiFactor))
			values.EffectiveBalance += activeData.EffectiveBalance()
			values.ActiveBalance += dependentState.validatorBalances[index]
			return nil
		})
	}

	// get active validator indices & aggregate balances

	values.ActiveValidators = uint64(len(values.ActiveIndices))
	beaconState := &duties.BeaconState{
		GetRandaoMixes: func() []phase0.Root {
			return dependentState.randaoMixes
		},
		GetActiveCount: func() uint64 {
			return values.ActiveValidators
		},
		GetEffectiveBalance: func(index duties.ActiveIndiceIndex) phase0.Gwei {
			return phase0.Gwei(values.EffectiveBalances[index]) * EtherGweiFactor
		},
	}

	if err := values.loadAttestingSet(chainState.GetSpecs(), es.epoch, dependentState); err != nil {
		indexer.logger.Warnf("failed loading attesting set for epoch %v: %v", es.epoch, err)
	}
	values.CoreEntryBalance = dependentState.coreEntryBalance
	hasCommittees := values.prepareDutiesState(chainState.GetSpecs(), es.epoch, beaconState)

	indexer.logger.Debugf("processing epoch %v stats (root: %v / state: %v), validators: %v/%v", es.epoch, es.dependentRoot.String(), dependentState.stateRoot.String(), values.ActiveValidators, len(validatorSet))

	// compute proposers
	if len(dependentState.proposerLookahead) > 0 && (es.epoch == chainState.EpochOfSlot(dependentState.stateSlot) || es.epoch == chainState.EpochOfSlot(dependentState.stateSlot)+1) {
		slotsPerEpoch := chainState.GetSpecs().SlotsPerEpoch
		offset := uint64(0)
		if es.epoch == chainState.EpochOfSlot(dependentState.stateSlot)+1 {
			offset = slotsPerEpoch
		}

		// keep the full remaining lookahead here: it may span into the next epoch, which
		// getCanonicalProposer in the chain service relies on for scheduled slots whose own
		// epoch stats are not available yet (extended proposer lookahead in fulu)
		values.ProposerDuties = dependentState.proposerLookahead[offset:]
	} else {
		proposerDuties := []phase0.ValidatorIndex{}
		for slot := chainState.EpochToSlot(es.epoch); slot < chainState.EpochToSlot(es.epoch+1); slot++ {
			proposer, err := duties.GetProposerIndex(chainState.GetSpecs(), beaconState, slot)
			proposerIndex := phase0.ValidatorIndex(math.MaxInt64)
			if err != nil {
				indexer.logger.Warnf("failed computing proposer for slot %v: %v", slot, err)
				proposerIndex = math.MaxInt64
			} else {
				proposerIndex = values.ActiveIndices[proposer]
			}

			proposerDuties = append(proposerDuties, proposerIndex)
		}

		values.ProposerDuties = proposerDuties
	}

	// compute committees
	var attesterDuties [][][]duties.ActiveIndiceIndex
	var err error
	if hasCommittees {
		attesterDuties, err = duties.GetAttesterDuties(chainState.GetSpecs(), beaconState, es.epoch)
		if err != nil {
			indexer.logger.Warnf("failed computing attester duties for epoch %v: %v", es.epoch, err)
		}
	} else {
		duties.GetSeed(chainState.GetSpecs(), beaconState, es.epoch, chainState.GetSpecs().DomainBeaconAttester)
	}
	values.AttesterDuties = attesterDuties

	// compute PTC duties (Gloas+ only)
	if chainState.IsEip7732Enabled(es.epoch) && attesterDuties != nil {
		ptcDuties := make([][]duties.ActiveIndiceIndex, chainState.GetSpecs().SlotsPerEpoch)
		for slotIndex := uint64(0); slotIndex < chainState.GetSpecs().SlotsPerEpoch; slotIndex++ {
			slot := chainState.EpochToSlot(es.epoch) + phase0.Slot(slotIndex)
			ptc, ptcErr := duties.GetPtcDuties(chainState.GetSpecs(), beaconState, attesterDuties[slotIndex], slot)
			if ptcErr != nil {
				indexer.logger.Warnf("failed computing PTC duties for slot %v: %v", slot, ptcErr)
			}
			ptcDuties[slotIndex] = ptc
		}
		values.PtcDuties = ptcDuties
	}

	if beaconState.RandaoMix != nil {
		values.RandaoMix = *beaconState.RandaoMix
		values.NextRandaoMix = *beaconState.NextRandaoMix
	}

	es.values = values
	es.precalcValues = nil

	packedSsz, _ := es.buildPackedSSZ()
	dbDuty := &dbtypes.UnfinalizedDuty{
		Epoch:         uint64(es.epoch),
		DependentRoot: es.dependentRoot[:],
		DutiesSSZ:     packedSsz,
	}

	// The upgrade_to_gloas fork transition onboards builders from the pending_deposits queue at
	// the Gloas fork epoch. Those deposits came through the validator deposit contract, so copy
	// them into the builder deposit tables here (once, at the fork epoch) to surface them on the
	// builder deposit / builder detail pages.
	var onboardedDeposits []*electra.PendingDeposit
	var onboardedForkId ForkKey
	if gloasForkEpoch := chainState.GetSpecs().GloasForkEpoch; gloasForkEpoch != nil &&
		uint64(es.epoch) == *gloasForkEpoch && len(dependentState.gloasOnboardedDeposits) > 0 {
		onboardedDeposits = dependentState.gloasOnboardedDeposits
		if dependentBlock := indexer.blockCache.getBlockByRoot(es.dependentRoot); dependentBlock != nil {
			onboardedForkId = dependentBlock.forkId
		}
	}

	err = db.RunDBTransaction(func(tx *sqlx.Tx) error {
		return db.InsertUnfinalizedDuty(indexer.ctx, tx, dbDuty)
	})
	if err != nil {
		indexer.logger.WithError(err).Errorf("failed storing epoch %v stats (%v / %v) to unfinalized duties", es.epoch, es.dependentRoot.String(), dependentState.stateRoot.String())
	} else {
		// Only mark the stats as readable from the db once the row is actually there;
		// otherwise loadValuesFromDb would keep looking for a row that was never written.
		es.isInDb = true
	}

	// The onboarding copy is written in its own transaction: it is an order of magnitude
	// larger than the duty row (one row per queued builder deposit) and a failure there must
	// not take the epoch stats down with it. The write is an upsert, so a retry on a later
	// processState run repairs a previous failure.
	if len(onboardedDeposits) > 0 && !es.gloasOnboardingStored {
		err = db.RunDBTransaction(func(tx *sqlx.Tx) error {
			return indexer.dbWriter.persistGloasOnboardedBuilderDeposits(tx, es.epoch, es.dependentRoot, onboardedForkId, onboardedDeposits)
		})
		if err != nil {
			indexer.logger.WithError(err).Errorf("failed storing %v onboarded builder deposits for epoch %v (%v)", len(onboardedDeposits), es.epoch, es.dependentRoot.String())
		} else {
			es.gloasOnboardingStored = true
			indexer.logger.Infof("stored %v builder deposits onboarded at the gloas fork (epoch %v, root %v)", len(onboardedDeposits), es.epoch, es.dependentRoot.String())
		}
	}

	indexer.logger.Infof(
		"processed epoch %v stats (root: %v / state: %v, validators: %v/%v, load: %v ms, process: %v ms), %v bytes",
		es.epoch,
		es.dependentRoot.String(),
		dependentState.stateRoot.String(),
		values.ActiveValidators,
		len(validatorSet),
		loadDuration.Milliseconds(),
		time.Since(t1).Milliseconds(),
		len(packedSsz),
	)

	es.setStatsReady()
}

// precomputeFromParentState precomputes the EpochStats values based on the parent state.
func (es *EpochStats) precomputeFromParentState(indexer *Indexer, parentState *EpochStats, dependentExecutionHash phase0.Hash32) error {
	es.precalcBaseRoot = parentState.dependentRoot

	return indexer.epochCache.withPrecomputeLock(func() error {
		if es.precalcValues != nil {
			return nil
		}
		t1 := time.Now()

		otherEpochStats := indexer.epochCache.getEpochStatsByEpoch(es.epoch)
		for _, other := range otherEpochStats {
			if other == es {
				continue
			}

			if other.precalcValues != nil && bytes.Equal(other.precalcBaseRoot[:], parentState.dependentRoot[:]) {
				es.precalcValues = other.precalcValues
				return nil
			}
		}

		parentStatsValues := parentState.GetValues(false)
		if parentStatsValues == nil {
			return fmt.Errorf("parent stats values not available")
		}

		values := &EpochStatsValues{
			DependentExecutionHash: dependentExecutionHash,
			ActiveIndices:          parentStatsValues.ActiveIndices,
			RandaoMix:              parentStatsValues.NextRandaoMix,
			EffectiveBalances:      parentStatsValues.EffectiveBalances,
			SyncCommitteeDuties:    parentStatsValues.SyncCommitteeDuties,
			TotalBalance:           parentStatsValues.TotalBalance,
			ActiveBalance:          parentStatsValues.ActiveBalance,
			EffectiveBalance:       parentStatsValues.EffectiveBalance,
		}

		// update active validators from validator cache
		// SlashedIndices is precomputed here as an estimate; the real value is written once the
		// dependent state is fully processed in processState.
		values.ActiveIndices = make([]phase0.ValidatorIndex, 0, len(parentStatsValues.ActiveIndices))
		values.EffectiveBalances = make([]uint32, 0, len(parentStatsValues.ActiveIndices))
		values.ActiveBalance = 0
		indexer.validatorCache.streamValidatorSetForRoot(es.dependentRoot, true, &es.epoch, func(index phase0.ValidatorIndex, flags uint16, activeData *ValidatorData, validator *all.Validator) error {
			if validator != nil && validator.Slashed {
				values.SlashedIndices = append(values.SlashedIndices, duties.ActiveIndiceIndex(len(values.ActiveIndices)))
			}
			values.ActiveIndices = append(values.ActiveIndices, index)
			values.EffectiveBalances = append(values.EffectiveBalances, uint32(activeData.EffectiveBalance()/EtherGweiFactor))
			if parentState.dependentState != nil && len(parentState.dependentState.validatorBalances) > int(index) {
				values.ActiveBalance += parentState.dependentState.validatorBalances[index]
			} else {
				values.ActiveBalance += activeData.EffectiveBalance()
			}
			return nil
		})

		values.ActiveValidators = uint64(len(values.ActiveIndices))

		beaconState := &duties.BeaconState{
			RandaoMix: &values.RandaoMix,
			GetActiveCount: func() uint64 {
				return values.ActiveValidators
			},
			GetEffectiveBalance: func(index duties.ActiveIndiceIndex) phase0.Gwei {
				return phase0.Gwei(values.EffectiveBalances[index]) * EtherGweiFactor
			},
		}
		chainState := indexer.consensusPool.GetChainState()
		specs := chainState.GetSpecs()

		if err := values.loadAttestingSet(specs, es.epoch, parentState.dependentState); err != nil {
			indexer.logger.Debugf("no attesting set to precompute epoch %v committees: %v", es.epoch, err)
		}
		hasCommittees := values.prepareDutiesState(specs, es.epoch, beaconState)

		// compute proposers
		proposerDuties := []phase0.ValidatorIndex{}

		if parentState.dependentState != nil && uint64(len(parentState.dependentState.proposerLookahead)) > specs.SlotsPerEpoch {
			proposerDuties = parentState.dependentState.proposerLookahead[specs.SlotsPerEpoch:]
		} else {
			for slot := chainState.EpochToSlot(es.epoch); slot < chainState.EpochToSlot(es.epoch+1); slot++ {
				proposer, err := duties.GetProposerIndex(chainState.GetSpecs(), beaconState, slot)
				proposerIndex := phase0.ValidatorIndex(math.MaxInt64)
				if err == nil {
					proposerIndex = values.ActiveIndices[proposer]
				}

				proposerDuties = append(proposerDuties, proposerIndex)
			}
		}

		values.ProposerDuties = proposerDuties

		// compute committees
		var attesterDuties [][][]duties.ActiveIndiceIndex
		if hasCommittees {
			attesterDuties, _ = duties.GetAttesterDuties(chainState.GetSpecs(), beaconState, es.epoch)
		}
		values.AttesterDuties = attesterDuties

		// compute PTC duties (Gloas+ only)
		if chainState.IsEip7732Enabled(es.epoch) && attesterDuties != nil {
			ptcDuties := make([][]duties.ActiveIndiceIndex, chainState.GetSpecs().SlotsPerEpoch)
			for slotIndex := uint64(0); slotIndex < chainState.GetSpecs().SlotsPerEpoch; slotIndex++ {
				slot := chainState.EpochToSlot(es.epoch) + phase0.Slot(slotIndex)
				ptc, _ := duties.GetPtcDuties(chainState.GetSpecs(), beaconState, attesterDuties[slotIndex], slot)
				ptcDuties[slotIndex] = ptc
			}
			values.PtcDuties = ptcDuties
		}

		es.precalcValues = values

		indexer.logger.Infof(
			"precomputed epoch %v stats (root: %v), validators: %v/%v (%v ms)",
			es.epoch,
			es.dependentRoot.String(),
			values.ActiveValidators,
			len(parentStatsValues.EffectiveBalances),
			time.Since(t1).Milliseconds(),
		)

		return nil
	})
}

// awaitStatsReady waits for the EpochStats values to be ready.
func (s *EpochStats) awaitStatsReady(ctx context.Context, timeout time.Duration) bool {
	s.readyChanMutex.Lock()
	if s.readyChan == nil && !s.ready {
		s.readyChan = make(chan bool)
	}
	s.readyChanMutex.Unlock()

	timeoutTime := time.Now().Add(timeout)
	for {
		if s.ready {
			return true
		}

		select {
		case <-s.readyChan:
			return true
		case <-time.After(time.Until(timeoutTime)):
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// GetValues returns the EpochStats values.
func (es *EpochStats) GetValues(withPrecalc bool) *EpochStatsValues {
	if es == nil {
		return nil
	}

	if es.values != nil {
		return es.values
	}

	if es.prunedValues != nil {
		return es.prunedValues
	}

	if es.precalcValues != nil && withPrecalc {
		return es.precalcValues
	}

	return nil
}

// GetOrLoadValues returns the EpochStats values, loading them from the database if necessary.
func (es *EpochStats) GetOrLoadValues(ctx context.Context, indexer *Indexer, withPrecalc bool, keepInCache bool) *EpochStatsValues {
	if es == nil {
		return nil
	}

	if es.values != nil {
		return es.values
	}

	if es.isInDb {
		values := es.loadValuesFromDb(ctx, indexer.consensusPool.GetChainState())
		if values != nil {
			if keepInCache {
				es.values = values
			}
			return values
		}
	}

	if es.precalcValues != nil && withPrecalc {
		return es.precalcValues
	}

	return nil
}

// GetEffectiveBalance returns the effective balance for the given active validator indice.
func (v *EpochStatsValues) GetEffectiveBalance(index duties.ActiveIndiceIndex) phase0.Gwei {
	if v == nil {
		return 0
	}

	return phase0.Gwei(v.EffectiveBalances[index]) * EtherGweiFactor
}

// GetDbEpoch returns the database Epoch representation for the EpochStats.
func (es *EpochStats) GetDbEpoch(indexer *Indexer, headBlock *Block) *dbtypes.Epoch {
	chainState := indexer.consensusPool.GetChainState()
	if headBlock == nil {
		headBlock = indexer.GetCanonicalHead(nil)
	}

	// collect all blocks for this & next epoch in chain defined by headBlock
	epochBlockMap := map[phase0.Root]bool{}
	epochBlocks := []*Block{}
	currentBlock := headBlock
	for {
		if currentBlock == nil || chainState.EpochOfSlot(currentBlock.Slot) < es.epoch {
			break
		}

		if chainState.EpochOfSlot(currentBlock.Slot) == es.epoch {
			epochBlockMap[currentBlock.Root] = true
			epochBlocks = append(epochBlocks, currentBlock)
		}

		parentRoot := currentBlock.GetParentRoot()
		if parentRoot == nil {
			break
		}

		currentBlock = indexer.blockCache.getBlockByRoot(*parentRoot)
	}

	if es.prunedEpochAggregations != nil {
		// select from the pruned epoch aggregations
		for _, epochAgg := range es.prunedEpochAggregations {
			if !epochBlockMap[phase0.Root(epochAgg.EpochHeadRoot)] {
				continue
			}

			mapped := smapping.MapTags(epochAgg, "db")

			dbEpoch := &dbtypes.Epoch{}
			err := smapping.FillStructByTags(dbEpoch, mapped, "db")
			if err != nil {
				indexer.logger.Errorf("mapper failed copying unfinalized epoch to epoch: %v", err)
				continue
			}

			return dbEpoch
		}

		if len(epochBlocks) > 0 {
			indexer.logger.Warnf("no pruned epoch aggregation found for epoch %v (head: %v)", es.epoch, epochBlocks[0].Root.String())
		}
	}

	// sort blocks ascending
	sort.Slice(epochBlocks, func(i, j int) bool {
		return epochBlocks[i].Slot < epochBlocks[j].Slot
	})

	// compute epoch votes
	epochVotes := es.GetEpochVotes(indexer, headBlock)

	return indexer.dbWriter.buildDbEpoch(es.epoch, epochBlocks, es, epochVotes, nil)
}

// GetEpochVotes aggregates & returns the EpochVotes for the EpochStats.
func (es *EpochStats) GetEpochVotes(indexer *Indexer, headBlock *Block) *EpochVotes {
	chainState := indexer.consensusPool.GetChainState()
	if headBlock == nil {
		headBlock = indexer.GetCanonicalHead(nil)
	}

	// collect all blocks for this & next epoch in chain defined by headBlock
	votingBlocks := []*Block{}
	currentBlock := headBlock
	for {
		if currentBlock == nil || chainState.EpochOfSlot(currentBlock.Slot) < es.epoch {
			break
		}

		if chainState.EpochOfSlot(currentBlock.Slot) == es.epoch || chainState.EpochOfSlot(currentBlock.Slot) == es.epoch+1 {
			votingBlocks = append(votingBlocks, currentBlock)
		}

		parentRoot := currentBlock.GetParentRoot()
		if parentRoot == nil {
			break
		}

		currentBlock = indexer.blockCache.getBlockByRoot(*parentRoot)
	}

	// sort blocks ascending
	sort.Slice(votingBlocks, func(i, j int) bool {
		return votingBlocks[i].Slot < votingBlocks[j].Slot
	})

	// compute epoch votes
	return indexer.aggregateEpochVotes(es.epoch, chainState, votingBlocks, es)
}
