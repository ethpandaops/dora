package statetransition

import (
	"cmp"
	"encoding/binary"
	"slices"

	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// domainOrbit is DOMAIN_ORBIT.
var domainOrbit = phase0.DomainType{0x12, 0x00, 0x00, 0x00}

// getAttestingSet implements get_attesting_set (Izar/EIP-8558). An epoch the state holds
// no set for yields an empty one.
func (s *stateAccessor) getAttestingSet(epoch phase0.Epoch) *izar.AttestingSet {
	if len(s.AttestingSets) > 0 {
		attestingSet := s.AttestingSets[uint64(epoch)%uint64(len(s.AttestingSets))]
		if attestingSet != nil && attestingSet.Epoch == epoch {
			return attestingSet
		}
	}

	return &izar.AttestingSet{Epoch: epoch}
}

// getAttestingSetIndices returns the core and orbit of the epoch, sorted by validator index.
func (s *stateAccessor) getAttestingSetIndices(epoch phase0.Epoch) []phase0.ValidatorIndex {
	if indices, ok := s.caches.attestingIndices[epoch]; ok {
		return indices
	}

	attestingSet := s.getAttestingSet(epoch)
	indices := make([]phase0.ValidatorIndex, 0, len(attestingSet.Core)+len(attestingSet.Orbit))
	indices = append(indices, attestingSet.Core...)
	indices = append(indices, attestingSet.Orbit...)
	slices.Sort(indices)

	if s.caches.attestingIndices == nil {
		s.caches.attestingIndices = make(map[phase0.Epoch][]phase0.ValidatorIndex, 3)
	}
	s.caches.attestingIndices[epoch] = indices

	return indices
}

// getAttestingCandidates implements get_attesting_candidates (Izar/EIP-8558): the active,
// unslashed validators.
func (s *stateAccessor) getAttestingCandidates(epoch phase0.Epoch) []phase0.ValidatorIndex {
	active := s.getRegistryActiveIndices(epoch)
	candidates := make([]phase0.ValidatorIndex, 0, len(active))
	for _, index := range active {
		if !s.Validators[index].Slashed {
			candidates = append(candidates, index)
		}
	}

	return candidates
}

// getTotalActiveStake implements get_total_active_stake (Izar/EIP-8558).
func (s *stateAccessor) getTotalActiveStake() phase0.Gwei {
	return s.getTotalBalance(s.getRegistryActiveIndices(s.currentEpoch()))
}

// getTotalCoreBalance implements get_total_core_balance (Izar/EIP-8558).
func (s *stateAccessor) getTotalCoreBalance() phase0.Gwei {
	return s.getTotalBalance(s.getAttestingSet(s.currentEpoch()).Core)
}

// getCoreTargetBalance implements get_core_target_balance (Izar/EIP-8558).
func (s *stateAccessor) getCoreTargetBalance(epoch phase0.Epoch) phase0.Gwei {
	inCore := indexSet(s.getAttestingSet(epoch).Core)

	participants := s.getUnslashedParticipatingIndices(TimelyTargetFlagIndex, epoch)
	coreParticipants := make([]phase0.ValidatorIndex, 0, len(participants))
	for _, index := range participants {
		if _, ok := inCore[index]; ok {
			coreParticipants = append(coreParticipants, index)
		}
	}

	return s.getTotalBalance(coreParticipants)
}

// attesterBaseRewardFunc implements get_attester_base_reward (Izar/EIP-8558) for the
// attestations of one target epoch: the base reward of an orbit validator is scaled as
// its flag rewards are.
func (s *stateAccessor) attesterBaseRewardFunc(epoch phase0.Epoch) func(phase0.ValidatorIndex) phase0.Gwei {
	if !s.isIzar() {
		return s.getBaseReward
	}

	attestingSet := s.getAttestingSet(epoch)
	inOrbit := indexSet(attestingSet.Orbit)
	orbitSize := phase0.Gwei(len(attestingSet.Orbit))
	candidateCount := phase0.Gwei(attestingSet.OrbitCandidateCount)

	return func(index phase0.ValidatorIndex) phase0.Gwei {
		baseReward := s.getBaseReward(index)
		if _, ok := inOrbit[index]; !ok {
			return baseReward
		}

		return baseReward * candidateCount / orbitSize
	}
}

// indexSet returns the given validator indices as a set.
func indexSet(indices []phase0.ValidatorIndex) map[phase0.ValidatorIndex]struct{} {
	set := make(map[phase0.ValidatorIndex]struct{}, len(indices))
	for _, index := range indices {
		set[index] = struct{}{}
	}

	return set
}

// coreRank is the key get_core_rank (Izar/EIP-8558) sorts validators by, lowest first.
type coreRank struct {
	balanceGap phase0.Gwei
	tiebreak   uint64
	index      phase0.ValidatorIndex
}

func compareCoreRank(a, b coreRank) int {
	if a.balanceGap != b.balanceGap {
		return cmp.Compare(a.balanceGap, b.balanceGap)
	}
	if a.tiebreak != b.tiebreak {
		return cmp.Compare(a.tiebreak, b.tiebreak)
	}

	return cmp.Compare(a.index, b.index)
}

// sortByCoreRank returns the indices in the order of get_core_rank for the epoch.
func sortByCoreRank(s *stateAccessor, epoch phase0.Epoch, indices []phase0.ValidatorIndex) []phase0.ValidatorIndex {
	seed := getSeed(s, epoch, domainOrbit)

	var buf [40]byte
	copy(buf[:32], seed[:])

	ranks := make([]coreRank, len(indices))
	for i, index := range indices {
		binary.LittleEndian.PutUint64(buf[32:], uint64(index))
		hash := hash256(buf[:])

		ranks[i] = coreRank{
			balanceGap: phase0.Gwei(s.specs.MaxEffectiveBalanceIzar) - s.Validators[index].EffectiveBalance,
			tiebreak:   binary.LittleEndian.Uint64(hash[:8]),
			index:      index,
		}
	}
	slices.SortFunc(ranks, compareCoreRank)

	sorted := make([]phase0.ValidatorIndex, len(ranks))
	for i, rank := range ranks {
		sorted[i] = rank.index
	}

	return sorted
}

// computeCoreIndicesAndUpdateChurn implements compute_core_indices_and_update_churn
// (Izar/EIP-8558).
func computeCoreIndicesAndUpdateChurn(s *stateAccessor, epoch phase0.Epoch) []phase0.ValidatorIndex {
	previousCore := s.getAttestingSet(epoch - 1).Core

	// core validators stay while active
	inCore := make(map[phase0.ValidatorIndex]struct{}, len(previousCore))
	core := make([]phase0.ValidatorIndex, 0, len(previousCore))
	for _, index := range previousCore {
		if isActiveValidator(s.Validators[index], epoch) {
			inCore[index] = struct{}{}
			core = append(core, index)
		}
	}

	// no validator enters a non-empty core during an inactivity leak
	if isInInactivityLeak(s) && len(core) > 0 {
		slices.Sort(core)
		return core
	}

	budget := s.CoreEntryBalance + s.getIzarChurnLimit(s.specs.CoreEntryChurnLimitQuotient)

	eligible := slices.Clone(core)
	for _, index := range s.getAttestingCandidates(epoch) {
		if _, ok := inCore[index]; !ok && s.Validators[index].ExitEpoch == FarFutureEpoch {
			eligible = append(eligible, index)
		}
	}

	target := sortByCoreRank(s, epoch, eligible)
	if uint64(len(target)) > s.specs.CoreSize {
		target = target[:s.specs.CoreSize]
	}

	entrants := make([]phase0.ValidatorIndex, 0, len(target))
	for _, index := range target {
		if _, ok := inCore[index]; !ok {
			entrants = append(entrants, index)
		}
	}

	// each entrant takes a free seat or displaces the lowest-ranked core validator
	staying := sortByCoreRank(s, epoch, core)
	admitted := make([]phase0.ValidatorIndex, 0, len(entrants))
	for _, index := range entrants {
		cost := s.Validators[index].EffectiveBalance
		displaces := uint64(len(staying)+len(admitted)) >= s.specs.CoreSize
		if displaces {
			cost += 2 * s.Validators[staying[len(staying)-1]].EffectiveBalance
		}
		if cost > budget {
			break
		}
		if displaces {
			staying = staying[:len(staying)-1]
		}
		admitted = append(admitted, index)
		budget -= cost
	}

	if len(admitted) < len(entrants) {
		s.CoreEntryBalance = budget
	} else {
		s.CoreEntryBalance = 0
	}

	core = append(staying, admitted...)
	slices.Sort(core)

	return core
}

// computeOrbitIndices implements compute_orbit_indices (Izar/EIP-8558).
func computeOrbitIndices(s *stateAccessor, epoch phase0.Epoch, orbitCandidates []phase0.ValidatorIndex) []phase0.ValidatorIndex {
	seed := getSeed(s, epoch, domainOrbit)
	total := uint64(len(orbitCandidates))
	size := min(s.specs.OrbitSize, total)

	orbit := make([]phase0.ValidatorIndex, size)
	for i := range size {
		orbit[i] = orbitCandidates[computeShuffledIndex(i, total, seed, s.specs)]
	}
	slices.Sort(orbit)

	return orbit
}

// newAttestingSet returns the attesting set of the epoch for the given core.
func newAttestingSet(s *stateAccessor, epoch phase0.Epoch, core []phase0.ValidatorIndex) *izar.AttestingSet {
	inCore := indexSet(core)

	candidates := s.getAttestingCandidates(epoch)
	orbitCandidates := make([]phase0.ValidatorIndex, 0, len(candidates))
	for _, index := range candidates {
		if _, ok := inCore[index]; !ok {
			orbitCandidates = append(orbitCandidates, index)
		}
	}

	return &izar.AttestingSet{
		Epoch:               epoch,
		Core:                core,
		Orbit:               computeOrbitIndices(s, epoch, orbitCandidates),
		OrbitCandidateCount: uint64(len(orbitCandidates)),
	}
}

// computeRankedCore selects the top eligible validators without consuming entry churn.
func computeRankedCore(s *stateAccessor, epoch phase0.Epoch) []phase0.ValidatorIndex {
	candidates := s.getAttestingCandidates(epoch)
	coreCandidates := candidates[:0]
	for _, index := range candidates {
		if s.Validators[index].ExitEpoch == FarFutureEpoch {
			coreCandidates = append(coreCandidates, index)
		}
	}
	core := sortByCoreRank(s, epoch, coreCandidates)
	core = core[:min(uint64(len(core)), s.specs.CoreSizeAt(epoch))]
	slices.Sort(core)
	return core
}

// processAttestingSetUpdate implements process_attesting_set_update (Izar/EIP-8558): fixes the
// attesting set of the epoch after next.
func processAttestingSetUpdate(s *stateAccessor) {
	epoch := s.currentEpoch() + phase0.Epoch(s.specs.MinSeedLookahead) + 1
	var core []phase0.ValidatorIndex
	switch {
	case !s.specs.HasCoreSizeSweep():
		core = computeCoreIndicesAndUpdateChurn(s, epoch)
	case uint64(epoch)%s.specs.CoreSizeHoldEpochs == 0:
		core = computeRankedCore(s, epoch)
	default:
		core = s.getAttestingSet(epoch - 1).Core
	}

	s.AttestingSets[uint64(epoch)%uint64(len(s.AttestingSets))] = newAttestingSet(s, epoch, core)
	s.caches.attestingIndices = nil
}

// initializeAttestingSets implements initialize_attesting_sets (Izar/EIP-8558).
func initializeAttestingSets(s *stateAccessor) {
	epoch := s.currentEpoch()

	// the previous, current and next epoch, if the preset value is not known
	sets := make([]*izar.AttestingSet, max(s.specs.AttestingSetEpochs, s.specs.MinSeedLookahead+2))
	for i := range sets {
		sets[i] = &izar.AttestingSet{
			Core:  []phase0.ValidatorIndex{},
			Orbit: []phase0.ValidatorIndex{},
		}
	}
	s.AttestingSets = sets
	s.caches.attestingIndices = nil

	if epoch > 0 {
		sets[uint64(epoch-1)%uint64(len(sets))].Epoch = epoch - 1
	}

	core := computeRankedCore(s, epoch)
	for _, setEpoch := range []phase0.Epoch{epoch, epoch + 1} {
		if setEpoch != epoch && s.specs.HasCoreSizeSweep() && uint64(setEpoch)%s.specs.CoreSizeHoldEpochs == 0 {
			core = computeRankedCore(s, setEpoch)
		}
		sets[uint64(setEpoch)%uint64(len(sets))] = newAttestingSet(s, setEpoch, core)
	}
}
