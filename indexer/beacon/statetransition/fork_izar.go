package statetransition

import (
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// maybeUpgradeToIzar applies the upgrade_to_izar irregular state change at the first slot of
// IZAR_FORK_EPOCH. It is a no-op for every other slot, for chains without a configured Izar
// fork, and for states that are not Heze.
func maybeUpgradeToIzar(s *stateAccessor) {
	if s.specs.IzarForkEpoch == nil || s.Version != spec.DataVersionHeze {
		return
	}
	if uint64(s.Slot)%s.specs.SlotsPerEpoch != 0 {
		return
	}
	if uint64(s.currentEpoch()) != *s.specs.IzarForkEpoch {
		return
	}

	upgradeToIzar(s)
}

// izarStateKey returns an XMSS key in the form an Izar state carries it.
func izarStateKey(key izar.XMSSPubKey) all.PubKey {
	var stateKey all.PubKey
	copy(stateKey[:], key[:])

	return stateKey
}

// upgradeToIzar implements upgrade_to_izar: it mutates the embedded state in place from Heze
// to Izar.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/izar/fork.md
func upgradeToIzar(s *stateAccessor) {
	epoch := s.currentEpoch()
	finalizedSlot := phase0.Slot(uint64(s.FinalizedCheckpoint.Epoch) * s.specs.SlotsPerEpoch)

	// the Heze state, as far as the upgrade reads it after the fields are replaced
	preValidators := s.Validators
	preBuilders := s.Builders
	prePendingDeposits := s.PendingDeposits
	prePartialWithdrawals := s.PendingPartialWithdrawals
	prePendingConsolidations := s.PendingConsolidations
	preValidatorRegistrations := s.ValidatorPQRegistrations
	preBuilderRegistrations := s.BuilderPQRegistrations
	prePayments := s.BuilderPendingPayments
	prePtcWindow := s.PTCWindow
	paymentQuorum := getBuilderPaymentQuorumThreshold(s)

	lockedBalances := make(map[phase0.ValidatorIndex]phase0.Gwei, len(prePartialWithdrawals))
	for _, withdrawal := range prePartialWithdrawals {
		lockedBalances[withdrawal.ValidatorIndex] += withdrawal.Amount
	}

	validators, isLegacy := upgradeValidatorsToIzar(s, preValidators, preValidatorRegistrations, finalizedSlot)
	builders, registeredBuilders := upgradeBuildersToIzar(preBuilders, preBuilderRegistrations, epoch)

	s.Fork = &phase0.Fork{
		PreviousVersion: s.Fork.CurrentVersion,
		CurrentVersion:  s.specs.IzarForkVersion,
		Epoch:           epoch,
	}

	// From here the state is treated as Izar for HTR and all fork-conditional logic.
	s.Version = spec.DataVersionIzar
	s.Validators = validators
	s.Builders = builders
	s.CurrentSyncCommittee = nil
	s.NextSyncCommittee = nil
	s.ValidatorPQRegistrations = nil
	s.BuilderPQRegistrations = nil
	s.PendingConsolidations = make([]*electra.PendingConsolidation, 0)
	s.CoreEntryBalance = 0

	if s.LatestExecutionPayloadBid != nil {
		s.LatestExecutionPayloadBid.Version = spec.DataVersionIzar
	}

	s.caches.invalidateBalanceCaches()

	// process_consolidations: pending consolidations first, then those registered
	type consolidation struct {
		source, target phase0.ValidatorIndex
	}

	consolidations := make([]consolidation, 0, len(prePendingConsolidations))
	for _, pending := range prePendingConsolidations {
		consolidations = append(consolidations, consolidation{pending.SourceIndex, pending.TargetIndex})
	}
	for _, registration := range preValidatorRegistrations {
		if registration.Slot > finalizedSlot || registration.ValidatorIndex == registration.TargetIndex {
			continue
		}
		if preValidators[registration.ValidatorIndex].ExitEpoch != FarFutureEpoch {
			continue
		}
		consolidations = append(consolidations, consolidation{registration.ValidatorIndex, registration.TargetIndex})
	}

	for _, c := range consolidations {
		source, target := validators[c.source], validators[c.target]

		// is_valid_consolidation
		if source.ActivationEpoch > epoch || source.Slashed {
			continue
		}
		if target.ExitEpoch != FarFutureEpoch || isLegacy[c.target] {
			continue
		}

		// apply_consolidation
		targetCapacity := saturatingSub(target.MaxEffectiveBalance, s.Balances[c.target])
		unlockedBalance := saturatingSub(s.Balances[c.source], lockedBalances[c.source])
		amount := min(targetCapacity, unlockedBalance)
		s.decreaseBalance(c.source, amount)
		s.increaseBalance(c.target, amount)
	}

	s.PendingDeposits = upgradePendingDepositsToIzar(prePendingDeposits, preValidators, validators)

	// process_legacy_partial_withdrawals
	partialWithdrawals := make([]*electra.PendingPartialWithdrawal, 0, len(prePartialWithdrawals))
	for _, withdrawal := range prePartialWithdrawals {
		if !isLegacy[withdrawal.ValidatorIndex] {
			partialWithdrawals = append(partialWithdrawals, withdrawal)
		}
	}
	s.PendingPartialWithdrawals = partialWithdrawals

	// initiate_legacy_validator_exits
	withdrawableEpoch := epoch + phase0.Epoch(s.specs.UnregisteredValidatorWithdrawabilityDelay)
	for i, validator := range validators {
		pre := preValidators[i]
		if !isLegacy[i] || pre.Slashed || pre.WithdrawableEpoch < epoch {
			continue
		}

		if pre.ExitEpoch == FarFutureEpoch {
			validator.ExitEpoch = epoch
			validator.WithdrawableEpoch = withdrawableEpoch

			continue
		}

		if pre.ExitEpoch > epoch {
			validator.ExitEpoch = epoch
		}
		if pre.WithdrawableEpoch < withdrawableEpoch {
			validator.WithdrawableEpoch = withdrawableEpoch
		}
	}

	processEffectiveBalanceUpdates(s)
	s.caches.invalidateBalanceCaches()

	// process_builder_payments: payments of unregistered builders are cleared, and appended
	// to the pending withdrawals when they reached the quorum
	payments := make([]*gloas.BuilderPendingPayment, len(prePayments))
	for i, payment := range prePayments {
		payments[i] = payment

		if payment == nil || payment.Withdrawal == nil || payment.Withdrawal.Amount == 0 {
			continue
		}
		if _, ok := registeredBuilders[phase0.BLSPubKey(preBuilders[payment.Withdrawal.BuilderIndex].PublicKey)]; ok {
			continue
		}

		if uint64(payment.Weight) >= paymentQuorum {
			s.BuilderPendingWithdrawals = append(s.BuilderPendingWithdrawals, payment.Withdrawal)
		}
		payments[i] = &gloas.BuilderPendingPayment{}
	}
	s.BuilderPendingPayments = payments

	initializeAttestingSets(s)

	// the proposers and PTCs of the upgrade epoch and the lookahead are drawn again
	lookahead := make([]phase0.ValidatorIndex, 0, (s.specs.MinSeedLookahead+1)*s.specs.SlotsPerEpoch)
	for i := uint64(0); i <= s.specs.MinSeedLookahead; i++ {
		lookahead = append(lookahead, getBeaconProposerIndices(s, epoch+phase0.Epoch(i))...)
	}
	s.ProposerLookahead = lookahead

	// the PTCs of the previous epoch keep their first PTC_SIZE_IZAR members
	slotsPerEpoch := s.specs.SlotsPerEpoch
	ptcWindow := make([][]phase0.ValidatorIndex, len(prePtcWindow))
	for offset := range ptcWindow {
		if uint64(offset) < slotsPerEpoch {
			ptc := prePtcWindow[offset]
			if uint64(len(ptc)) > s.specs.PtcSizeIzar {
				ptc = ptc[:s.specs.PtcSizeIzar]
			}
			ptcWindow[offset] = ptc

			continue
		}

		slot := phase0.Slot(uint64(epoch)*slotsPerEpoch + uint64(offset) - slotsPerEpoch)
		ptcWindow[offset] = computePtc(s, slot)
	}
	s.PTCWindow = ptcWindow
}

// saturatingSub implements saturating_sub.
func saturatingSub(a, b phase0.Gwei) phase0.Gwei {
	if a < b {
		return 0
	}

	return a - b
}

// upgradeValidatorsToIzar implements upgrade_validators_to_izar. It also returns which
// validators are legacy validators (is_legacy_validator): those left with the XMSS key
// derived from their BLS key.
func upgradeValidatorsToIzar(s *stateAccessor, pre []*all.Validator, registrations []*heze.ValidatorPQRegistration, finalizedSlot phase0.Slot) ([]*all.Validator, []bool) {
	validators := make([]*all.Validator, len(pre))
	legacyKeys := make([]all.PubKey, len(pre))

	for i, validator := range pre {
		pubkey := phase0.BLSPubKey(validator.PublicKey)
		legacyKeys[i] = izarStateKey(ComputeLegacyXMSSPubkey(pubkey))

		var executionAddress bellatrix.ExecutionAddress
		if hasExecutionWithdrawalCredential(validator) {
			copy(executionAddress[:], validator.WithdrawalCredentials[12:])
		}

		validators[i] = &all.Validator{
			Version:                    spec.DataVersionIzar,
			PublicKey:                  legacyKeys[i],
			VRFRoot:                    izar.VRFRoot(legacyKey(pubkey[:], []byte{legacyVRFRootDomain})),
			ExecutionAddress:           executionAddress,
			MaxEffectiveBalance:        s.getMaxEffectiveBalance(validator),
			EffectiveBalance:           validator.EffectiveBalance,
			Slashed:                    validator.Slashed,
			ActivationEligibilityEpoch: validator.ActivationEligibilityEpoch,
			ActivationEpoch:            validator.ActivationEpoch,
			ExitEpoch:                  validator.ExitEpoch,
			WithdrawableEpoch:          validator.WithdrawableEpoch,
		}
	}

	// a registration for the validator itself counts once finalized
	for _, registration := range registrations {
		if registration.Slot > finalizedSlot || registration.ValidatorIndex != registration.TargetIndex {
			continue
		}

		preValidator := pre[registration.ValidatorIndex]
		validator := validators[registration.ValidatorIndex]
		validator.PublicKey = izarStateKey(izar.XMSSPubKey(registration.PQData[:izar.XMSSPubKeySize]))
		validator.VRFRoot = izar.VRFRoot(registration.PQData[izar.XMSSPubKeySize:])

		// get_upgrade_sweep_threshold
		sweepThreshold := phase0.Gwei(registration.SweepThreshold) * phase0.Gwei(s.specs.EffectiveBalanceIncrement)
		if sweepThreshold < phase0.Gwei(s.specs.MinActivationBalance) || sweepThreshold > phase0.Gwei(s.specs.MaxEffectiveBalanceIzar) {
			sweepThreshold = s.getMaxEffectiveBalance(preValidator)
		}
		validator.MaxEffectiveBalance = max(sweepThreshold, preValidator.EffectiveBalance)
	}

	isLegacy := make([]bool, len(validators))
	for i, validator := range validators {
		isLegacy[i] = validator.PublicKey == legacyKeys[i]
	}

	return validators, isLegacy
}

// upgradeBuildersToIzar implements upgrade_builders_to_izar. It also returns the BLS keys of
// the builders with an eligible registration (get_eligible_builder_pq_registrations), mapped
// to their PQ data.
func upgradeBuildersToIzar(pre []*all.Builder, registrations []*heze.BuilderPQRegistration, epoch phase0.Epoch) ([]*all.Builder, map[phase0.BLSPubKey][izar.XMSSPubKeySize]byte) {
	notExiting := make(map[phase0.BLSPubKey]struct{}, len(pre))
	for _, builder := range pre {
		if builder.WithdrawableEpoch == FarFutureEpoch {
			notExiting[phase0.BLSPubKey(builder.PublicKey)] = struct{}{}
		}
	}

	registered := make(map[phase0.BLSPubKey][izar.XMSSPubKeySize]byte, len(registrations))
	for _, registration := range registrations {
		if _, ok := notExiting[registration.BuilderPubkey]; ok {
			registered[registration.BuilderPubkey] = registration.PQData
		}
	}

	builders := make([]*all.Builder, len(pre))
	for i, builder := range pre {
		pubkey := phase0.BLSPubKey(builder.PublicKey)

		upgraded := *builder
		upgraded.Version = spec.DataVersionIzar

		if pqData, ok := registered[pubkey]; ok {
			upgraded.PublicKey = izarStateKey(izar.XMSSPubKey(pqData))
		} else {
			upgraded.PublicKey = izarStateKey(ComputeLegacyXMSSPubkey(pubkey))
			upgraded.WithdrawableEpoch = min(builder.WithdrawableEpoch, epoch)
		}

		builders[i] = &upgraded
	}

	return builders, registered
}

// upgradePendingDepositsToIzar implements process_legacy_deposits: a deposit for an existing
// validator is moved to its XMSS key, one for a new validator keeps its BLS key, and one
// naming an XMSS key is removed.
func upgradePendingDepositsToIzar(pre []*electra.PendingDeposit, preValidators, validators []*all.Validator) []*electra.PendingDeposit {
	deposits := make([]*electra.PendingDeposit, 0, len(pre))
	if len(pre) == 0 {
		return deposits
	}

	// the first validator of each BLS key named by a deposit
	validatorIndex := make(map[phase0.BLSPubKey]int, len(pre))
	for _, deposit := range pre {
		validatorIndex[deposit.Pubkey] = -1
	}
	for i, validator := range preValidators {
		if index, ok := validatorIndex[phase0.BLSPubKey(validator.PublicKey)]; ok && index < 0 {
			validatorIndex[phase0.BLSPubKey(validator.PublicKey)] = i
		}
	}

	for _, deposit := range pre {
		pubkey := deposit.Pubkey

		if index := validatorIndex[deposit.Pubkey]; index >= 0 {
			pubkey = phase0.BLSPubKey(validatorKey(validators[index]))
		} else if !isLegacyPubkey(deposit.Pubkey) {
			continue
		}

		deposits = append(deposits, &electra.PendingDeposit{
			Pubkey:                pubkey,
			WithdrawalCredentials: deposit.WithdrawalCredentials,
			Amount:                deposit.Amount,
			Signature:             deposit.Signature,
			Slot:                  deposit.Slot,
		})
	}

	return deposits
}
