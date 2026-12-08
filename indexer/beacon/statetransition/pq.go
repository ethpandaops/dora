package statetransition

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"

	"github.com/ethpandaops/dora/indexer/beacon/duties"
	"github.com/ethpandaops/dora/types"
)

// isHeze reports whether the Heze rules apply. The pq fork builds on Gloas.
func isHeze(version spec.DataVersion) bool {
	return version >= spec.DataVersionHeze && version != spec.DataVersionPQ
}

func (s *stateAccessor) isPQ() bool {
	return s.Version == spec.DataVersionPQ
}

// validatorKey returns a validator's public key as requests name it.
func validatorKey(v *all.Validator) phase0.BLSPubKey {
	return phase0.BLSPubKey(types.ValidatorKey(v))
}

// builderKey returns a builder's public key as requests name it.
func builderKey(b *all.Builder) phase0.BLSPubKey {
	return phase0.BLSPubKey(types.BuilderKey(b))
}

// stateKey converts a request public key into the form the state holds.
func (s *stateAccessor) stateKey(pubkey phase0.BLSPubKey) all.PubKey {
	if s.isPQ() {
		return types.PubKey(pubkey).StateKey()
	}

	return all.PubKey(pubkey)
}

// isLegacyPubkey implements is_legacy_pubkey.
func isLegacyPubkey(pubkey phase0.BLSPubKey) bool {
	return !types.PubKey(pubkey).IsXMSS()
}

// xmssKey returns the XMSS key a request public key carries.
func xmssKey(pubkey phase0.BLSPubKey) pq.XMSSPubKey {
	return pq.XMSSPubKey(pubkey[pq.DepositPrefixSize:])
}

// processRandaoPQ implements the pq process_randao: the revealed VRF leaf is mixed in.
func processRandaoPQ(s *stateAccessor, block *all.SignedBeaconBlock) {
	idx := uint64(s.currentEpoch()) % s.specs.EpochsPerHistoricalVector
	leaf := block.Message.Body.VRFReveal[0]

	data := make([]byte, 0, 32+32+len(s.specs.DomainRandao))
	data = append(data, s.RANDAOMixes[idx][:]...)
	data = append(data, leaf[:]...)
	data = append(data, s.specs.DomainRandao[:]...)

	s.RANDAOMixes[idx] = sha256.Sum256(data)
}

// getLatestBlockSlot implements get_latest_block_slot.
func getLatestBlockSlot(s *stateAccessor, slot, parentSlot phase0.Slot) phase0.Slot {
	if parentSlot <= slot {
		return parentSlot
	}

	blockRoot := getBlockRootAtSlot(s, slot)
	for slot > 0 && uint64(slot)+s.specs.SlotsPerHistoricalRoot > uint64(s.Slot) && getBlockRootAtSlot(s, slot-1) == blockRoot {
		slot--
	}

	return slot
}

// applyPendingDepositPQ implements the pq apply_pending_deposit. Deposits carry no
// signature. Legacy deposits naming a BLS key are not supported and dropped.
func applyPendingDepositPQ(s *stateAccessor, deposit *electra.PendingDeposit, pubkeyIndex map[phase0.BLSPubKey]phase0.ValidatorIndex) {
	if isLegacyPubkey(deposit.Pubkey) {
		return
	}

	if existingIdx, ok := pubkeyIndex[deposit.Pubkey]; ok {
		s.increaseBalance(existingIdx, deposit.Amount)
		return
	}

	addValidatorToRegistry(s, deposit.Pubkey, deposit.WithdrawalCredentials, deposit.Amount)

	index := phase0.ValidatorIndex(len(s.Validators) - 1)
	copy(s.Validators[index].VRFRoot[:], deposit.Signature[:32])
	pubkeyIndex[deposit.Pubkey] = index
}

// validatorPreregistrationIndex implements get_validator_preregistration.
func validatorPreregistrationIndex(s *stateAccessor, pubkey pq.XMSSPubKey) int {
	for i, preregistration := range s.ValidatorPreregistrations {
		if preregistration.PublicKey == pubkey {
			return i
		}
	}

	return -1
}

// builderPreregistrationIndex implements get_builder_preregistration.
func builderPreregistrationIndex(s *stateAccessor, pubkey pq.XMSSPubKey) int {
	for i, preregistration := range s.BuilderPreregistrations {
		if preregistration.PublicKey == pubkey {
			return i
		}
	}

	return -1
}

// acceptDepositRequestPQ applies the preregistration binding of process_deposit_request
// and reports whether the deposit is queued.
func acceptDepositRequestPQ(s *stateAccessor, deposit *electra.DepositRequest) bool {
	if isLegacyPubkey(deposit.Pubkey) {
		return true
	}

	i := validatorPreregistrationIndex(s, xmssKey(deposit.Pubkey))
	if i < 0 {
		return true
	}

	preregistration := s.ValidatorPreregistrations[i]
	if !bytes.Equal(deposit.WithdrawalCredentials, preregistration.WithdrawalCredentials) {
		return false
	}

	if !bytes.Equal(deposit.Signature[:32], preregistration.VRFRoot[:]) {
		return false
	}

	s.ValidatorPreregistrations = append(s.ValidatorPreregistrations[:i:i], s.ValidatorPreregistrations[i+1:]...)

	return true
}

// acceptBuilderDepositRequestPQ applies the preregistration binding of
// process_builder_deposit_request and reports whether the deposit is applied.
func acceptBuilderDepositRequestPQ(s *stateAccessor, pubkey phase0.BLSPubKey, withdrawalCredentials []byte) bool {
	if isLegacyPubkey(pubkey) {
		return false
	}

	i := builderPreregistrationIndex(s, xmssKey(pubkey))
	if i < 0 {
		return true
	}

	if !bytes.Equal(withdrawalCredentials, s.BuilderPreregistrations[i].WithdrawalCredentials) {
		return false
	}

	s.BuilderPreregistrations = append(s.BuilderPreregistrations[:i:i], s.BuilderPreregistrations[i+1:]...)

	return true
}

// isPendingValidatorPQ implements the pq is_pending_validator.
func isPendingValidatorPQ(s *stateAccessor, pubkey pq.XMSSPubKey) bool {
	for _, deposit := range s.PendingDeposits {
		if !isLegacyPubkey(deposit.Pubkey) && xmssKey(deposit.Pubkey) == pubkey {
			return true
		}
	}

	return false
}

// processValidatorPreregistrationRequest implements process_validator_preregistration_request.
func processValidatorPreregistrationRequest(s *stateAccessor, request *pq.ValidatorPreregistrationRequest) {
	if uint64(len(s.ValidatorPreregistrations)) >= s.specs.PreregistrationsLimit {
		return
	}

	if validatorPreregistrationIndex(s, request.PublicKey) >= 0 {
		return
	}

	if findValidatorByPubkeyInRegistry(s, request.PublicKey.DepositPubKey()) != nil {
		return
	}

	if isPendingValidatorPQ(s, request.PublicKey) {
		return
	}

	s.ValidatorPreregistrations = append(s.ValidatorPreregistrations, &pq.ValidatorPreregistration{
		PublicKey:             request.PublicKey,
		WithdrawalCredentials: append([]byte(nil), request.WithdrawalCredentials...),
		VRFRoot:               request.VRFRoot,
		ExpiryEpoch:           s.currentEpoch() + phase0.Epoch(s.specs.PreregistrationExpiryEpochs),
	})
}

// processBuilderPreregistrationRequest implements process_builder_preregistration_request.
func processBuilderPreregistrationRequest(s *stateAccessor, request *pq.BuilderPreregistrationRequest) {
	if uint64(len(s.BuilderPreregistrations)) >= s.specs.PreregistrationsLimit {
		return
	}

	if builderPreregistrationIndex(s, request.PublicKey) >= 0 {
		return
	}

	if _, isBuilder := findBuilderByPubkey(s, request.PublicKey.DepositPubKey()); isBuilder {
		return
	}

	s.BuilderPreregistrations = append(s.BuilderPreregistrations, &pq.BuilderPreregistration{
		PublicKey:             request.PublicKey,
		WithdrawalCredentials: append([]byte(nil), request.WithdrawalCredentials...),
		ExpiryEpoch:           s.currentEpoch() + phase0.Epoch(s.specs.PreregistrationExpiryEpochs),
	})
}

// processVoluntaryExitRequest implements process_voluntary_exit_request.
func processVoluntaryExitRequest(s *stateAccessor, request *pq.VoluntaryExitRequest) {
	index := findValidatorByPubkeyInRegistry(s, request.PublicKey.DepositPubKey())
	if index == nil {
		return
	}

	validator := s.Validators[*index]
	currentEpoch := s.currentEpoch()

	if !isActiveValidator(validator, currentEpoch) {
		return
	}

	if validator.ExitEpoch != FarFutureEpoch {
		return
	}

	if currentEpoch < validator.ActivationEpoch+phase0.Epoch(s.specs.ShardCommitteePeriod) {
		return
	}

	if getPendingBalanceToWithdraw(s, *index) != 0 {
		return
	}

	initiateValidatorExit(s, *index)
}

// processPreregistrationExpiry implements process_preregistration_expiry.
func processPreregistrationExpiry(s *stateAccessor) {
	latestPayloadEpoch := phase0.Epoch(uint64(s.LatestExecutionPayloadBid.Slot) / s.specs.SlotsPerEpoch)

	validators := s.ValidatorPreregistrations[:0:0]
	for _, preregistration := range s.ValidatorPreregistrations {
		if latestPayloadEpoch < preregistration.ExpiryEpoch {
			validators = append(validators, preregistration)
		}
	}

	builders := s.BuilderPreregistrations[:0:0]
	for _, preregistration := range s.BuilderPreregistrations {
		if latestPayloadEpoch < preregistration.ExpiryEpoch {
			builders = append(builders, preregistration)
		}
	}

	s.ValidatorPreregistrations = validators
	s.BuilderPreregistrations = builders
}

// processAggregationCommitteeWindow implements process_aggregation_committee_window.
func processAggregationCommitteeWindow(s *stateAccessor) {
	slotsPerEpoch := s.specs.SlotsPerEpoch

	windowLen := uint64(len(s.AggregationCommitteeWindow))
	if windowLen <= slotsPerEpoch {
		return
	}

	copy(s.AggregationCommitteeWindow, s.AggregationCommitteeWindow[slotsPerEpoch:])

	nextEpoch := s.currentEpoch() + phase0.Epoch(s.specs.MinSeedLookahead) + 1
	startSlot := uint64(nextEpoch) * slotsPerEpoch
	cc := newCommitteeCache()

	for i := uint64(0); i < slotsPerEpoch; i++ {
		s.AggregationCommitteeWindow[windowLen-slotsPerEpoch+i] = computeAggregationCommittees(s, phase0.Slot(startSlot+i), cc)
	}
}

// computeAggregationCommittees implements compute_aggregation_committees.
func computeAggregationCommittees(s *stateAccessor, slot phase0.Slot, cc *committeeCache) [][]phase0.ValidatorIndex {
	epoch := phase0.Epoch(uint64(slot) / s.specs.SlotsPerEpoch)
	epochSeed := getSeed(s, epoch, s.specs.DomainSelectionProof)

	committeesPerSlot := s.getCommitteeCountPerSlot(epoch)
	committees := make([][]phase0.ValidatorIndex, committeesPerSlot)

	for index := uint64(0); index < committeesPerSlot; index++ {
		committees[index] = computeAggregationCommittee(s, epochSeed, slot, index, s.getBeaconCommittee(slot, index, cc))
	}

	return committees
}

// computeAggregationCommittee implements compute_aggregation_committee.
func computeAggregationCommittee(s *stateAccessor, epochSeed phase0.Root, slot phase0.Slot, index uint64, committee []phase0.ValidatorIndex) []phase0.ValidatorIndex {
	var buf [48]byte

	copy(buf[:32], epochSeed[:])
	binary.LittleEndian.PutUint64(buf[32:40], uint64(slot))
	binary.LittleEndian.PutUint64(buf[40:48], index)
	seed := hash256(buf[:])

	candidates := append([]phase0.ValidatorIndex(nil), committee...)
	aggregators := make([]phase0.ValidatorIndex, 0, duties.AggregatorsPerCommittee)

	for len(aggregators) < duties.AggregatorsPerCommittee && len(candidates) > 0 {
		var round [40]byte

		copy(round[:32], seed[:])
		binary.LittleEndian.PutUint64(round[32:], uint64(len(aggregators)))

		aggregator := computeBalanceWeightedSelection(s, candidates, hash256(round[:]), 1, false)[0]
		aggregators = append(aggregators, aggregator)

		remaining := candidates[:0]

		for _, candidate := range candidates {
			if candidate != aggregator {
				remaining = append(remaining, candidate)
			}
		}

		candidates = remaining
	}

	return aggregators
}
