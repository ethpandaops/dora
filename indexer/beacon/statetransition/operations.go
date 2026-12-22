package statetransition

import (
	"bytes"
	"slices"

	"github.com/ethpandaops/dora/indexer/beacon/depositsig"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/altair"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/capella"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// processOperations implements process_operations.
// Processes all block body operations: slashings, attestations, deposits, exits, etc.
// parentSlot is the slot of the parent block (Gloas+), passed to processAttestation
// for the payload availability lookup; unused pre-Gloas.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#operations
// Modified in Gloas: https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#modified-process_operations
func processOperations(s *stateAccessor, block *all.SignedBeaconBlock, parentSlot phase0.Slot) {
	if block == nil || block.Message == nil || block.Message.Body == nil {
		return
	}

	body := block.Message.Body

	for _, slashing := range body.ProposerSlashings {
		processProposerSlashing(s, slashing)
	}

	for _, slashing := range body.AttesterSlashings {
		processAttesterSlashing(s, slashing)
	}

	processAttestations(s, block, parentSlot)

	// Eth1 bridge deposits — the body no longer carries them from Heze on (EIP-8015).
	if !isHeze(s.Version) {
		for _, deposit := range body.Deposits {
			processDeposit(s, deposit)
		}
	}

	for _, exit := range body.VoluntaryExits {
		processVoluntaryExit(s, exit)
	}

	for _, change := range body.BLSToExecutionChanges {
		processBLSToExecutionChange(s, change)
	}

	// Process execution requests (Electra+/Fulu): deposits, withdrawals, consolidations.
	// Gloas moves these out of process_operations — the parent payload's requests
	// are processed at the start of block processing via processParentExecutionPayload.
	// https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-process_execution_requests
	if s.Version < spec.DataVersionGloas {
		applyExecutionRequests(s, body.ExecutionRequests)
	}
}

// applyExecutionRequests processes a block/payload's execution-layer requests
// into the state. Shared by processOperations (pre-Gloas) and
// processParentExecutionPayload (Gloas+).
//
// Gloas (EIP-8282) adds two dedicated request lists — builder deposits and
// builder exits — processed after the validator-facing requests, mirroring the
// for_ops order in apply_parent_execution_payload.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func applyExecutionRequests(s *stateAccessor, requests *all.ExecutionRequests) {
	if requests == nil {
		return
	}
	for _, deposit := range requests.Deposits {
		processDepositRequest(s, deposit)
	}
	for _, withdrawal := range requests.Withdrawals {
		processWithdrawalRequest(s, withdrawal)
	}
	for _, consolidation := range requests.Consolidations {
		processConsolidationRequest(s, consolidation)
	}

	if s.Version >= spec.DataVersionGloas {
		for _, builderDeposit := range requests.BuilderDeposits {
			processBuilderDepositRequest(s, builderDeposit)
		}
		for _, builderExit := range requests.BuilderExits {
			processBuilderExitRequest(s, builderExit)
		}
	}

	// Izar keeps the registration lists of Heze in the requests but no longer processes them
	if isHeze(s.Version) && !s.isIzar() {
		if len(requests.ValidatorPQRegistrations) > 0 {
			pqIdx := newValidatorPQRegistrationIndex(s, requests.ValidatorPQRegistrations)
			for _, reg := range requests.ValidatorPQRegistrations {
				processValidatorPQRegistrationRequestWithIndex(s, reg, pqIdx)
			}
		}
		for _, reg := range requests.BuilderPQRegistrations {
			processBuilderPQRegistrationRequest(s, reg)
		}
	}

	if s.isIzar() {
		for _, preregistration := range requests.ValidatorPreregistrations {
			processValidatorPreregistrationRequest(s, preregistration)
		}
		for _, preregistration := range requests.BuilderPreregistrations {
			processBuilderPreregistrationRequest(s, preregistration)
		}
		for _, exit := range requests.VoluntaryExits {
			processVoluntaryExitRequest(s, exit)
		}
		for _, request := range requests.SweepThresholds {
			processSetSweepThresholdRequest(s, request)
		}
	}
}

// processDeposit implements process_deposit: the Eth1 bridge deposit path, which
// stays open until the deposit contract's requests take over
// (state.eth1_deposit_index reaching state.deposit_requests_start_index).
//
// The Merkle branch is not verified — a block carrying an invalid proof is
// rejected by the beacon node before it gets here — but the deposit index
// bookkeeping and the signature gate below are state-changing and are not.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#deposits
func processDeposit(s *stateAccessor, deposit *phase0.Deposit) {
	if deposit == nil || deposit.Data == nil {
		return
	}

	// Deposits must be processed in order
	s.ETH1DepositIndex++

	applyDeposit(s, deposit.Data.PublicKey, deposit.Data.WithdrawalCredentials, deposit.Data.Amount, deposit.Data.Signature)
}

// applyDeposit implements apply_deposit. A deposit for an unknown pubkey only
// creates a validator when it carries a valid proof-of-possession — the deposit
// contract does not check it — and is dropped entirely otherwise. The amount is
// never credited directly: it goes through the pending_deposits queue, marked with
// GENESIS_SLOT to distinguish it from a deposit request.
//
// Modified in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#modified-apply_deposit
func applyDeposit(s *stateAccessor, pubkey phase0.BLSPubKey, withdrawalCredentials []byte, amount phase0.Gwei, signature phase0.BLSSignature) {
	if findValidatorByPubkeyInRegistry(s, pubkey) == nil {
		if !depositsig.Valid(pubkey, withdrawalCredentials, amount, signature, depositsig.Domain(s.specs.GenesisForkVersion)) {
			return
		}

		addValidatorToRegistry(s, pubkey, withdrawalCredentials, 0)
	}

	s.PendingDeposits = append(s.PendingDeposits, &electra.PendingDeposit{
		Pubkey:                pubkey,
		WithdrawalCredentials: append([]byte(nil), withdrawalCredentials...),
		Amount:                amount,
		Signature:             signature,
		Slot:                  0, // GENESIS_SLOT, distinguishes from a deposit request
	})
}

// findValidatorByPubkeyInRegistry scans the whole registry for a pubkey. Unlike
// findValidatorByPubkey it does not use the lookup cache, which only holds the
// validators that can still be active or on a sync committee — a deposit may well
// be a top-up for a long-exited validator.
func findValidatorByPubkeyInRegistry(s *stateAccessor, pubkey phase0.BLSPubKey) *phase0.ValidatorIndex {
	for i, validator := range s.Validators {
		if validatorKey(validator) == pubkey {
			index := phase0.ValidatorIndex(i)
			return &index
		}
	}

	return nil
}

// processDepositRequest implements process_deposit_request.
//
// The request is appended to the pending_deposits queue. Gloas (EIP-8282)
// removed the builder branch entirely: builder deposits now arrive via the
// dedicated builder deposit contract (processBuilderDepositRequest), so a
// 0xB0-credential deposit via the regular deposit contract is queued as an
// ordinary validator deposit like any other.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func processDepositRequest(s *stateAccessor, deposit *electra.DepositRequest) {
	// The first deposit request marks where the Eth1 bridge deposits end (Electra only).
	if s.Version < spec.DataVersionFulu && s.DepositRequestsStartIndex == unsetDepositRequestsStartIndex {
		s.DepositRequestsStartIndex = deposit.Index
	}

	if s.isIzar() {
		// deposits naming a BLS key are ignored
		if isLegacyPubkey(deposit.Pubkey) {
			return
		}

		// a preregistered key only accepts the deposit it was bound to
		if i := validatorPreregistrationIndex(s, xmssKey(deposit.Pubkey)); i >= 0 {
			preregistration := s.ValidatorPreregistrations[i]
			if !bytes.Equal(deposit.WithdrawalCredentials, preregistration.WithdrawalCredentials) {
				return
			}
			if !bytes.Equal(deposit.Signature[:izar.VRFRootSize], preregistration.VRFRoot[:]) {
				return
			}

			s.ValidatorPreregistrations = append(s.ValidatorPreregistrations[:i:i], s.ValidatorPreregistrations[i+1:]...)
		}
	}

	s.PendingDeposits = append(s.PendingDeposits, &electra.PendingDeposit{
		Pubkey:                deposit.Pubkey,
		WithdrawalCredentials: deposit.WithdrawalCredentials,
		Amount:                deposit.Amount,
		Signature:             deposit.Signature,
		Slot:                  s.Slot,
	})
}

// findBuilderByPubkey returns the builder registry index for a pubkey, if present.
func findBuilderByPubkey(s *stateAccessor, pubkey phase0.BLSPubKey) (uint64, bool) {
	for i, builder := range s.Builders {
		if builderKey(builder) == pubkey {
			return uint64(i), true
		}
	}
	return 0, false
}

// processBuilderDepositRequest implements process_builder_deposit_request
// (Gloas/EIP-8282). For an existing builder pubkey the amount tops up its
// balance. For a new pubkey a builder is registered ONLY if the deposit carries a
// valid proof-of-possession under DOMAIN_BUILDER_DEPOSIT; otherwise it is silently
// dropped.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func processBuilderDepositRequest(s *stateAccessor, request *gloas.BuilderDepositRequest) {
	if request == nil {
		return
	}

	// Deposits with any other withdrawal credential prefix are ignored.
	if !isBuilderWithdrawalCredential(request.WithdrawalCredentials) {
		return
	}

	pubkey := request.Pubkey

	if s.isIzar() {
		pubkey = ComputeDepositPubkey(request.Pubkey, request.WithdrawalCredentials)

		// a preregistered key only accepts the deposit it was bound to
		if i := builderPreregistrationIndex(s, xmssKey(pubkey)); i >= 0 {
			if !bytes.Equal(request.WithdrawalCredentials, s.BuilderPreregistrations[i].WithdrawalCredentials) {
				return
			}

			s.BuilderPreregistrations = append(s.BuilderPreregistrations[:i:i], s.BuilderPreregistrations[i+1:]...)
		}
	}

	if builderIndex, isBuilder := findBuilderByPubkey(s, pubkey); isBuilder {
		builder := s.Builders[builderIndex]

		// Izar: a legacy deposit tops up only a builder with its own address
		if s.isIzar() && isLegacyPubkey(request.Pubkey) &&
			!bytes.Equal(builder.ExecutionAddress[:], request.WithdrawalCredentials[12:]) {
			return
		}

		// The builder exited and its balance has been swept: put it back into the
		// withdrawal delay so the top-up isn't swept out again right away.
		if builder.WithdrawableEpoch != FarFutureEpoch && builder.Balance == 0 {
			builder.WithdrawableEpoch = s.currentEpoch() + phase0.Epoch(s.specs.MinBuilderWithdrawabilityDelay)
		}

		builder.Balance += request.Amount
		return
	}

	// New builder: register only if the builder-deposit signature is valid.
	// Izar builder deposits carry no signature.
	if !s.isIzar() && !isValidBuilderDepositSignature(s, request) {
		return
	}

	builderIndex := getIndexForNewBuilder(s)

	var execAddr bellatrix.ExecutionAddress
	copy(execAddr[:], request.WithdrawalCredentials[12:])
	addBuilderToRegistry(s, pubkey, payloadBuilderVersion, execAddr, request.Amount, s.Slot)

	// Izar: the builder of a legacy deposit, which names a BLS key, exits at once
	if s.isIzar() && isLegacyPubkey(request.Pubkey) {
		initiateBuilderExit(s, builderIndex)
	}
}

// isValidBuilderDepositSignature implements is_valid_builder_deposit_signature
// (Gloas): the proof-of-possession is verified over the DepositMessage under the
// dedicated DOMAIN_BUILDER_DEPOSIT.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func isValidBuilderDepositSignature(s *stateAccessor, request *gloas.BuilderDepositRequest) bool {
	domain := depositsig.BuilderDomain(s.specs.GenesisForkVersion)
	return depositsig.Valid(request.Pubkey, request.WithdrawalCredentials, request.Amount, request.Signature, domain)
}

// processBuilderExitRequest implements process_builder_exit_request
// (Gloas/EIP-8282). It initiates a builder exit when the pubkey maps to an active
// builder, the source address matches the builder's execution address, and the
// builder has no pending withdrawals queued.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func processBuilderExitRequest(s *stateAccessor, request *gloas.BuilderExitRequest) {
	if request == nil {
		return
	}
	// Izar: exit requests naming a BLS key are ignored
	if s.isIzar() && isLegacyPubkey(request.Pubkey) {
		return
	}

	pubkey := request.Pubkey

	builderIndex, isBuilder := findBuilderByPubkey(s, pubkey)
	if !isBuilder {
		return
	}
	if !isActiveBuilder(s, builderIndex) {
		return
	}
	if s.Builders[builderIndex].ExecutionAddress != request.SourceAddress {
		return
	}
	if getPendingBalanceToWithdrawForBuilder(s, builderIndex) != 0 {
		return
	}
	initiateBuilderExit(s, builderIndex)
}

// isActiveBuilder implements is_active_builder (Gloas): the builder's placement in
// the registry is finalized and it has not initiated exit.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#new-is_active_builder
func isActiveBuilder(s *stateAccessor, builderIndex uint64) bool {
	builder := s.Builders[builderIndex]
	return builder.DepositEpoch < s.FinalizedCheckpoint.Epoch &&
		builder.WithdrawableEpoch == FarFutureEpoch
}

// getPendingBalanceToWithdrawForBuilder implements
// get_pending_balance_to_withdraw_for_builder (Gloas): the sum of queued builder
// pending withdrawals and pending-payment withdrawals for the builder.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#new-get_pending_balance_to_withdraw_for_builder
func getPendingBalanceToWithdrawForBuilder(s *stateAccessor, builderIndex uint64) phase0.Gwei {
	var total phase0.Gwei
	for _, withdrawal := range s.BuilderPendingWithdrawals {
		if withdrawal != nil && uint64(withdrawal.BuilderIndex) == builderIndex {
			total += withdrawal.Amount
		}
	}
	for _, payment := range s.BuilderPendingPayments {
		if payment != nil && payment.Withdrawal != nil && uint64(payment.Withdrawal.BuilderIndex) == builderIndex {
			total += payment.Withdrawal.Amount
		}
	}
	return total
}

// initiateBuilderExit implements initiate_builder_exit (Gloas): the builder
// becomes withdrawable after MIN_BUILDER_WITHDRAWABILITY_DELAY epochs.
// Modified in Heze (EIP-8483): removes the builder's PQ registration.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/heze/beacon-chain.md#modified-initiate_builder_exit
func initiateBuilderExit(s *stateAccessor, builderIndex uint64) {
	builder := s.Builders[builderIndex]
	builder.WithdrawableEpoch = s.currentEpoch() + phase0.Epoch(s.specs.MinBuilderWithdrawabilityDelay)

	if s.Version >= spec.DataVersionHeze {
		removeBuilderPQRegistration(s, phase0.BLSPubKey(builder.PublicKey))
	}
}

// removeValidatorPQRegistration implements remove_validator_pq_registration (Heze/EIP-8483).
// Uses swap-and-pop removal per consensus-specs#5978.
// https://github.com/ethereum/consensus-specs/blob/master/specs/heze/beacon-chain.md#new-remove_validator_pq_registration
func removeValidatorPQRegistration(s *stateAccessor, validatorIndex phase0.ValidatorIndex) {
	regs := s.ValidatorPQRegistrations
	for i, reg := range regs {
		if reg != nil && reg.ValidatorIndex == validatorIndex {
			last := len(regs) - 1
			regs[i] = regs[last]
			regs[last] = nil
			s.ValidatorPQRegistrations = regs[:last]
			return
		}
	}
}

// removeBuilderPQRegistration implements remove_builder_pq_registration (Heze/EIP-8483).
// Uses swap-and-pop removal per consensus-specs#5978.
// https://github.com/ethereum/consensus-specs/blob/master/specs/heze/beacon-chain.md#new-remove_builder_pq_registration
func removeBuilderPQRegistration(s *stateAccessor, builderPubkey phase0.BLSPubKey) {
	regs := s.BuilderPQRegistrations
	for i, reg := range regs {
		if reg != nil && reg.BuilderPubkey == builderPubkey {
			last := len(regs) - 1
			regs[i] = regs[last]
			regs[last] = nil
			s.BuilderPQRegistrations = regs[:last]
			return
		}
	}
}

// pqKeySize is the size of the PQ public key that leads the PQ data of a registration.
const pqKeySize = 40

// validatorPQRegistrationIndex caches O(1) lookups across a batch of validator
// PQ registration requests within a single block so up to 1024 requests do not
// scan s.Validators or s.ValidatorPQRegistrations linearly per request.
//
// All maps are demand-driven and sized to the batch rather than the full validator
// registry or full PQ registration list.
type validatorPQRegistrationIndex struct {
	pubkeyToIndex map[phase0.BLSPubKey]phase0.ValidatorIndex
	prefixOwner   map[[pqKeySize]byte]phase0.ValidatorIndex
	regPos        map[phase0.ValidatorIndex]int
}

// isPQConsolidationRequest reports whether the request registers a consolidation:
// the first 32 bytes of its PQ data are zero.
func isPQConsolidationRequest(request *heze.ValidatorPQRegistrationRequest) bool {
	return [32]byte(request.PQData[:32]) == [32]byte{}
}

func newValidatorPQRegistrationIndex(s *stateAccessor, requests []*heze.ValidatorPQRegistrationRequest) *validatorPQRegistrationIndex {
	neededPubkeys := make(map[phase0.BLSPubKey]struct{}, len(requests))
	neededPrefixes := make(map[[pqKeySize]byte]struct{}, len(requests))
	for _, req := range requests {
		if req == nil {
			continue
		}
		neededPubkeys[req.ValidatorPubkey] = struct{}{}
		if isPQConsolidationRequest(req) {
			neededPubkeys[phase0.BLSPubKey(req.PQData[32:])] = struct{}{}
		} else {
			neededPrefixes[[pqKeySize]byte(req.PQData[:pqKeySize])] = struct{}{}
		}
	}

	pubkeyToIndex := make(map[phase0.BLSPubKey]phase0.ValidatorIndex, len(neededPubkeys))
	if len(neededPubkeys) > 0 {
		for i, validator := range s.Validators {
			if validator == nil {
				continue
			}
			pk := phase0.BLSPubKey(validator.PublicKey)
			if _, needed := neededPubkeys[pk]; !needed {
				continue
			}
			if _, exists := pubkeyToIndex[pk]; !exists {
				pubkeyToIndex[pk] = phase0.ValidatorIndex(i)
				if len(pubkeyToIndex) == len(neededPubkeys) {
					break
				}
			}
		}
	}

	prefixOwner := make(map[[pqKeySize]byte]phase0.ValidatorIndex, len(neededPrefixes))
	regPos := make(map[phase0.ValidatorIndex]int, len(pubkeyToIndex))
	if len(pubkeyToIndex) > 0 {
		neededValIndices := make(map[phase0.ValidatorIndex]struct{}, len(pubkeyToIndex))
		for _, valIdx := range pubkeyToIndex {
			neededValIndices[valIdx] = struct{}{}
		}

		for i, reg := range s.ValidatorPQRegistrations {
			if reg == nil {
				continue
			}
			prefix := [pqKeySize]byte(reg.PQData[:pqKeySize])
			if _, needed := neededPrefixes[prefix]; needed {
				prefixOwner[prefix] = reg.ValidatorIndex
			}
			if _, needed := neededValIndices[reg.ValidatorIndex]; needed {
				regPos[reg.ValidatorIndex] = i
			}
		}
	}

	return &validatorPQRegistrationIndex{
		pubkeyToIndex: pubkeyToIndex,
		prefixOwner:   prefixOwner,
		regPos:        regPos,
	}
}

// validatorIndex returns the registry index of a public key.
func (idx *validatorPQRegistrationIndex) validatorIndex(s *stateAccessor, pubkey phase0.BLSPubKey) *phase0.ValidatorIndex {
	if idx == nil {
		return findValidatorByPubkeyInRegistry(s, pubkey)
	}

	if i, ok := idx.pubkeyToIndex[pubkey]; ok {
		return &i
	}

	return nil
}

// registrationPos returns the position of a validator's registration, -1 if it has none.
func (idx *validatorPQRegistrationIndex) registrationPos(s *stateAccessor, validatorIndex phase0.ValidatorIndex) int {
	if idx != nil {
		if pos, ok := idx.regPos[validatorIndex]; ok {
			return pos
		}

		return -1
	}

	for i, reg := range s.ValidatorPQRegistrations {
		if reg != nil && reg.ValidatorIndex == validatorIndex {
			return i
		}
	}

	return -1
}

// isPrefixTaken reports whether another validator registered the PQ public key.
func (idx *validatorPQRegistrationIndex) isPrefixTaken(s *stateAccessor, validatorIndex phase0.ValidatorIndex, prefix [pqKeySize]byte) bool {
	if idx != nil {
		owner, exists := idx.prefixOwner[prefix]
		return exists && owner != validatorIndex
	}

	for _, reg := range s.ValidatorPQRegistrations {
		if reg != nil && reg.ValidatorIndex != validatorIndex && [pqKeySize]byte(reg.PQData[:pqKeySize]) == prefix {
			return true
		}
	}

	return false
}

// processValidatorPQRegistrationRequest implements process_validator_pq_registration_request
// (Heze/EIP-8483, consensus-specs v1.7.0).
// https://github.com/ethereum/consensus-specs/blob/master/specs/heze/beacon-chain.md#new-process_validator_pq_registration_request
func processValidatorPQRegistrationRequest(s *stateAccessor, request *heze.ValidatorPQRegistrationRequest) {
	processValidatorPQRegistrationRequestWithIndex(s, request, nil)
}

func processValidatorPQRegistrationRequestWithIndex(s *stateAccessor, request *heze.ValidatorPQRegistrationRequest, idx *validatorPQRegistrationIndex) {
	if request == nil {
		return
	}

	validatorIndex := idx.validatorIndex(s, request.ValidatorPubkey)
	if validatorIndex == nil {
		return
	}
	validator := s.Validators[*validatorIndex]

	// Verify the validator has not initiated an exit.
	if validator.ExitEpoch != FarFutureEpoch {
		return
	}

	// Verify the validator has execution withdrawal credentials (0x01 or 0x02).
	if !hasExecutionWithdrawalCredential(validator) {
		return
	}

	// Verify the request comes from the validator's withdrawal address.
	if len(validator.WithdrawalCredentials) < 32 || !bytes.Equal(validator.WithdrawalCredentials[12:], request.SourceAddress[:]) {
		return
	}

	targetIndex := *validatorIndex
	pqData := request.PQData

	// A request is a consolidation if the first 32 bytes of its PQ data are zero.
	if !isPQConsolidationRequest(request) {
		// Verify the first 40 bytes of the PQ data are not already registered.
		if idx.isPrefixTaken(s, *validatorIndex, [pqKeySize]byte(request.PQData[:pqKeySize])) {
			return
		}
	} else {
		// The last 48 bytes of the PQ data are the public key of the target.
		target := idx.validatorIndex(s, phase0.BLSPubKey(request.PQData[32:]))
		if target == nil {
			return
		}
		targetIndex = *target
		pqData = [80]byte{}

		// Verify the target is another validator.
		if targetIndex == *validatorIndex {
			return
		}
		// Verify the sweep threshold is zero.
		if request.SweepThreshold != 0 {
			return
		}
		// Verify the target is active.
		if !isActiveValidator(s.Validators[targetIndex], s.currentEpoch()) {
			return
		}
		// Verify the target has registered for itself.
		targetPos := idx.registrationPos(s, targetIndex)
		if targetPos < 0 || s.ValidatorPQRegistrations[targetPos].TargetIndex != targetIndex {
			return
		}
	}

	pos := idx.registrationPos(s, *validatorIndex)

	if idx != nil {
		if pos >= 0 {
			old := s.ValidatorPQRegistrations[pos]
			oldPrefix := [pqKeySize]byte(old.PQData[:pqKeySize])
			if owner, ok := idx.prefixOwner[oldPrefix]; ok && owner == *validatorIndex {
				delete(idx.prefixOwner, oldPrefix)
			}
		}
		if targetIndex == *validatorIndex {
			idx.prefixOwner[[pqKeySize]byte(pqData[:pqKeySize])] = *validatorIndex
		}
	}

	// Overwrite an existing registration for the validator.
	if pos >= 0 {
		registration := s.ValidatorPQRegistrations[pos]
		registration.PQData = pqData
		registration.TargetIndex = targetIndex
		registration.SweepThreshold = request.SweepThreshold
		registration.Slot = s.Slot

		return
	}

	if idx != nil {
		idx.regPos[*validatorIndex] = len(s.ValidatorPQRegistrations)
	}

	s.ValidatorPQRegistrations = append(s.ValidatorPQRegistrations, &heze.ValidatorPQRegistration{
		ValidatorIndex: *validatorIndex,
		PQData:         pqData,
		TargetIndex:    targetIndex,
		SweepThreshold: request.SweepThreshold,
		Slot:           s.Slot,
	})
}

// processBuilderPQRegistrationRequest implements process_builder_pq_registration_request
// (Heze/EIP-8483, consensus-specs v1.7.0).
// https://github.com/ethereum/consensus-specs/blob/master/specs/heze/beacon-chain.md#new-process_builder_pq_registration_request
func processBuilderPQRegistrationRequest(s *stateAccessor, request *heze.BuilderPQRegistrationRequest) {
	if request == nil {
		return
	}

	builderIndex, isBuilder := findBuilderByPubkey(s, request.BuilderPubkey)
	if !isBuilder {
		return
	}
	builder := s.Builders[builderIndex]

	// Verify the builder has not initiated an exit.
	if builder.WithdrawableEpoch != FarFutureEpoch {
		return
	}

	// Verify the request comes from the builder's execution address.
	if builder.ExecutionAddress != request.SourceAddress {
		return
	}

	// Verify the PQ data is not already registered.
	for _, reg := range s.BuilderPQRegistrations {
		if reg != nil && reg.PQData == request.PQData {
			return
		}
	}

	// Overwrite an existing registration for this builder.
	for _, reg := range s.BuilderPQRegistrations {
		if reg != nil && reg.BuilderPubkey == request.BuilderPubkey {
			reg.PQData = request.PQData
			reg.Slot = s.Slot
			return
		}
	}

	s.BuilderPQRegistrations = append(s.BuilderPQRegistrations, &heze.BuilderPQRegistration{
		BuilderPubkey: request.BuilderPubkey,
		PQData:        request.PQData,
		Slot:          s.Slot,
	})
}

// addBuilderToRegistry implements add_builder_to_registry (Gloas). The new builder
// reuses the first slot of a fully-withdrawn (withdrawable, zero-balance) builder,
// or is appended when no such slot exists.
//
// https://github.com/ethereum/consensus-specs/pull/5359
func addBuilderToRegistry(s *stateAccessor, pubkey phase0.BLSPubKey, version byte, execAddr bellatrix.ExecutionAddress, amount phase0.Gwei, slot phase0.Slot) {
	builder := &all.Builder{
		Version:           s.Version,
		PublicKey:         s.stateKey(pubkey),
		BuilderVersion:    version,
		ExecutionAddress:  execAddr,
		Balance:           amount,
		DepositEpoch:      phase0.Epoch(uint64(slot) / s.specs.SlotsPerEpoch),
		WithdrawableEpoch: FarFutureEpoch,
	}

	index := getIndexForNewBuilder(s)
	if index == uint64(len(s.Builders)) {
		s.Builders = append(s.Builders, builder)
	} else {
		s.Builders[index] = builder
	}
}

// getIndexForNewBuilder implements get_index_for_new_builder (Gloas): the index of
// the first fully-withdrawn builder slot to recycle, or the registry length.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#new-get_index_for_new_builder
func getIndexForNewBuilder(s *stateAccessor) uint64 {
	currentEpoch := s.currentEpoch()
	for i, builder := range s.Builders {
		if builder.WithdrawableEpoch <= currentEpoch && builder.Balance == 0 {
			return uint64(i)
		}
	}
	return uint64(len(s.Builders))
}

// processProposerSlashing processes a proposer slashing.
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#proposer-slashings
func processProposerSlashing(s *stateAccessor, slashing *all.ProposerSlashing) {
	if slashing == nil || slashing.SignedHeader1 == nil || slashing.SignedHeader1.Message == nil {
		return
	}
	header := slashing.SignedHeader1.Message
	proposerIndex := header.ProposerIndex
	if int(proposerIndex) >= len(s.Validators) {
		return
	}

	slashValidator(s, proposerIndex)
}

// processAttesterSlashing processes an attester slashing.
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#attester-slashings
func processAttesterSlashing(s *stateAccessor, slashing *all.AttesterSlashing) {
	if slashing == nil || slashing.Attestation1 == nil || slashing.Attestation2 == nil {
		return
	}

	att1Indices := slashing.Attestation1.AttestingIndices
	att2Indices := slashing.Attestation2.AttestingIndices
	if att1Indices == nil || att2Indices == nil {
		return
	}

	att2Set := make(map[uint64]bool, len(att2Indices))
	for _, idx := range att2Indices {
		att2Set[idx] = true
	}

	// The intersection may contain validators that are not slashable any more (already
	// slashed, or already withdrawable); the block stays valid as long as one of them is.
	epoch := s.currentEpoch()
	for _, idx := range att1Indices {
		if !att2Set[idx] || phase0.ValidatorIndex(idx) >= phase0.ValidatorIndex(len(s.Validators)) {
			continue
		}
		if !isSlashableValidator(s.Validators[idx], epoch) {
			continue
		}

		slashValidator(s, phase0.ValidatorIndex(idx))
	}
}

// processAttestations processes all attestations in the block.
// Modified in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#modified-process_attestation
func processAttestations(s *stateAccessor, block *all.SignedBeaconBlock, parentSlot phase0.Slot) {
	if block == nil || block.Message == nil || block.Message.Body == nil {
		return
	}

	for _, att := range block.Message.Body.Attestations {
		processAttestation(s, att, s.caches.committeeCache, parentSlot)
	}
}

// processAttestation processes a single Electra+ attestation, updating participation flags.
// parentSlot is the slot of the parent block (Gloas+), where the payload
// availability of the attested block is looked up.
// Modified in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#modified-process_attestation
// Modified in Gloas: https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#modified-process_attestation
func processAttestation(s *stateAccessor, att *all.Attestation, cc *committeeCache, parentSlot phase0.Slot) {
	if att == nil || att.Data == nil {
		return
	}

	data := att.Data
	currentEpoch := s.currentEpoch()
	previousEpoch := s.previousEpoch()

	if data.Target.Epoch != currentEpoch && data.Target.Epoch != previousEpoch {
		return
	}

	attestingIndices := s.getAttestingIndices(data.Slot, []byte(att.CommitteeBits), []byte(att.AggregationBits), cc)

	// Determine which participation flags to set based on attestation properties.
	isCurrentEpoch := data.Target.Epoch == currentEpoch
	inclusionDelay := uint64(s.Slot) - uint64(data.Slot)

	// Check correctness of source, target, head
	justifiedCheckpoint := s.PreviousJustifiedCheckpoint
	if isCurrentEpoch {
		justifiedCheckpoint = s.CurrentJustifiedCheckpoint
	}

	// Spec variable mapping (Deneb+):
	//   is_matching_source = data.source == justified_checkpoint
	//   is_matching_target = is_matching_source and target_root_matches
	//   is_matching_head   = is_matching_target and head_root_matches
	isMatchingSource := data.Source.Epoch == justifiedCheckpoint.Epoch && data.Source.Root == justifiedCheckpoint.Root
	isMatchingTarget := isMatchingSource && data.Target.Root == getBlockRoot(s, data.Target.Epoch)
	isMatchingHead := isMatchingTarget && data.BeaconBlockRoot == getBlockRootAtSlot(s, data.Slot)

	// Gloas: payload_matches check for head attestation. The availability of
	// the attested block's payload is tracked at the parent block's slot, even
	// when data.slot is a skipped slot.
	// https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#modified-get_attestation_participation_flag_indices
	payloadMatches := true
	if s.Version >= spec.DataVersionGloas {
		if isAttestationSameSlot(s, data) {
			payloadMatches = true
		} else {
			var payloadIndex uint64
			if s.getAvailabilityBit(parentSlot) {
				payloadIndex = 1
			}
			payloadMatches = uint64(data.Index) == payloadIndex
		}
	}

	// Determine which flags to set.
	// Modified in Deneb (EIP-7045): TIMELY_TARGET has no delay constraint.
	// https://github.com/ethereum/consensus-specs/blob/master/specs/deneb/beacon-chain.md#modified-get_attestation_participation_flag_indices
	var participationFlags [3]bool
	if isMatchingSource && inclusionDelay <= intSqrt(s.specs.SlotsPerEpoch) {
		participationFlags[TimelySourceFlagIndex] = true
	}
	if isMatchingTarget {
		participationFlags[TimelyTargetFlagIndex] = true
	}
	if isMatchingHead && payloadMatches && inclusionDelay == s.specs.MinAttestationInclusionDelay {
		participationFlags[TimelyHeadFlagIndex] = true
	}

	// Select the right participation array and (Gloas) the corresponding
	// builder pending payment slot. The Gloas spec keeps a 2-epoch sliding
	// window of payments — current epoch is the second half, previous epoch
	// the first half.
	var participation []altair.ParticipationFlags
	var builderPayment *gloas.BuilderPendingPayment
	var builderPaymentIdx uint64
	slotsPerEpoch := s.specs.SlotsPerEpoch
	if isCurrentEpoch {
		participation = s.CurrentEpochParticipation
		builderPaymentIdx = slotsPerEpoch + uint64(data.Slot)%slotsPerEpoch
	} else {
		participation = s.PreviousEpochParticipation
		builderPaymentIdx = uint64(data.Slot) % slotsPerEpoch
	}
	if s.Version >= spec.DataVersionGloas && builderPaymentIdx < uint64(len(s.BuilderPendingPayments)) {
		builderPayment = s.BuilderPendingPayments[builderPaymentIdx]
	}

	sameSlot := s.Version >= spec.DataVersionGloas && isAttestationSameSlot(s, data)

	// Update participation flags, compute proposer reward, and (Gloas) accumulate
	// builder payment weight from validators contributing new flags on same-slot
	// attestations.
	proposerRewardNumerator := uint64(0)
	flagWeights := s.participationFlagWeights()
	for _, index := range attestingIndices {
		if int(index) >= len(participation) {
			continue
		}

		hadNoParticipation := participation[index] == 0
		willSetNewFlag := false
		for fi := 0; fi < 3; fi++ {
			if !participationFlags[fi] {
				continue
			}
			if !hasFlag(participation[index], fi) {
				participation[index] |= altair.ParticipationFlags(1 << fi)
				proposerRewardNumerator += uint64(s.getBaseReward(index)) * flagWeights[fi]
				willSetNewFlag = true
			}
		}

		// Gloas: each validator contributes its effective balance to the
		// builder payment weight at most once per slot, when it sets a new flag
		// on a same-slot attestation while holding no prior flags for that
		// epoch. Only counted when the slot actually has a builder payment with
		// non-zero amount.
		if willSetNewFlag && hadNoParticipation && sameSlot && builderPayment != nil &&
			builderPayment.Withdrawal != nil && builderPayment.Withdrawal.Amount > 0 {
			builderPayment.Weight += s.Validators[index].EffectiveBalance
		}
	}

	// Proposer reward
	proposerRewardDenominator := uint64((WeightDenominator - ProposerWeight) * WeightDenominator / ProposerWeight)
	if proposerRewardDenominator > 0 {
		proposerReward := phase0.Gwei(proposerRewardNumerator / proposerRewardDenominator)
		proposerIndex := s.getProposerIndex()
		s.increaseBalance(proposerIndex, proposerReward)
	}
}

// processVoluntaryExit processes a voluntary exit.
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#voluntary-exits
func processVoluntaryExit(s *stateAccessor, exit *phase0.SignedVoluntaryExit) {
	if exit == nil || exit.Message == nil {
		return
	}
	validatorIndex := exit.Message.ValidatorIndex
	if int(validatorIndex) >= len(s.Validators) {
		return
	}
	initiateValidatorExit(s, validatorIndex)
}

// processBLSToExecutionChange updates a validator's withdrawal credentials from BLS to execution.
// https://github.com/ethereum/consensus-specs/blob/master/specs/capella/beacon-chain.md#new-process_bls_to_execution_change
func processBLSToExecutionChange(s *stateAccessor, signed *capella.SignedBLSToExecutionChange) {
	if signed == nil || signed.Message == nil {
		return
	}

	change := signed.Message
	validatorIndex := change.ValidatorIndex
	if int(validatorIndex) >= len(s.Validators) {
		return
	}

	validator := s.Validators[validatorIndex]

	// Only apply if currently BLS credentials (0x00 prefix)
	if len(validator.WithdrawalCredentials) == 0 || validator.WithdrawalCredentials[0] != 0x00 {
		return
	}

	// Update to execution credentials (0x01 prefix)
	newCredentials := make([]byte, 32)
	newCredentials[0] = 0x01
	copy(newCredentials[12:], change.ToExecutionAddress[:])
	validator.WithdrawalCredentials = newCredentials
}

// processWithdrawalRequest processes an EL withdrawal request.
// New in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-process_withdrawal_request
func processWithdrawalRequest(s *stateAccessor, request *electra.WithdrawalRequest) {
	if request == nil {
		return
	}
	if s.isIzar() && isLegacyPubkey(request.ValidatorPubkey) {
		return
	}

	isFullExitRequest := request.Amount == 0

	// If partial withdrawal queue is full, only full exits are processed.
	if uint64(len(s.PendingPartialWithdrawals)) == s.specs.PendingPartialWithdrawalsLimit && !isFullExitRequest {
		return
	}

	// Find validator by pubkey.
	validatorIndex := findValidatorByPubkey(s, request.ValidatorPubkey)
	if validatorIndex == nil {
		return
	}
	validator := s.Validators[*validatorIndex]

	// Verify withdrawal credentials: must be 0x01 or 0x02 (execution prefix) and
	// the source address must match the credential's address bytes.
	// Izar: the source address must match the validator's execution address.
	if s.isIzar() {
		if validator.ExecutionAddress != request.SourceAddress {
			return
		}
	} else {
		if !hasExecutionWithdrawalCredential(validator) {
			return
		}
		if !bytes.Equal(validator.WithdrawalCredentials[12:], request.SourceAddress[:]) {
			return
		}
	}
	// Verify the validator is active and exit has not been initiated.
	if !isActiveValidator(validator, s.currentEpoch()) {
		return
	}
	if validator.ExitEpoch != FarFutureEpoch {
		return
	}
	// Validator must have been active long enough.
	if s.currentEpoch() < validator.ActivationEpoch+phase0.Epoch(s.specs.ShardCommitteePeriod) {
		return
	}

	pendingBalanceToWithdraw := getPendingBalanceToWithdraw(s, *validatorIndex)

	if isFullExitRequest {
		// Only exit if there are no pending partial withdrawals queued.
		if pendingBalanceToWithdraw == 0 {
			initiateValidatorExit(s, *validatorIndex)
		}
		return
	}

	// Partial withdrawal: only allowed for compounding (0x02) validators with
	// effective balance ≥ MIN_ACTIVATION_BALANCE and *actual* balance exceeding
	// MIN_ACTIVATION_BALANCE + already-pending withdrawals.
	// Izar: every validator may withdraw partially.
	if !s.isIzar() && !hasCompoundingWithdrawalCredential(validator) {
		return
	}
	hasSufficientEffectiveBalance := validator.EffectiveBalance >= phase0.Gwei(s.specs.MinActivationBalance)
	hasExcessBalance := s.Balances[*validatorIndex] > phase0.Gwei(s.specs.MinActivationBalance)+pendingBalanceToWithdraw
	if !hasSufficientEffectiveBalance || !hasExcessBalance {
		return
	}

	// Withdraw at most the excess (balance - MIN - pending), capped by request.Amount.
	maxWithdrawable := s.Balances[*validatorIndex] - phase0.Gwei(s.specs.MinActivationBalance) - pendingBalanceToWithdraw
	toWithdraw := phase0.Gwei(request.Amount)
	if maxWithdrawable < toWithdraw {
		toWithdraw = maxWithdrawable
	}

	exitQueueEpoch := computeExitEpochAndUpdateChurn(s, toWithdraw)
	withdrawableEpoch := exitQueueEpoch + phase0.Epoch(s.specs.MinValidatorWithdrawbilityDelay)

	s.PendingPartialWithdrawals = append(s.PendingPartialWithdrawals, &electra.PendingPartialWithdrawal{
		ValidatorIndex:    *validatorIndex,
		Amount:            toWithdraw,
		WithdrawableEpoch: withdrawableEpoch,
	})
}

// blsG2PointAtInfinity is the canonical compressed encoding of the G2 point at
// infinity (0xc0 followed by 95 zero bytes). Used as a placeholder signature
// for synthetic pending deposits created via queueExcessActiveBalance.
var blsG2PointAtInfinity = func() phase0.BLSSignature {
	var sig phase0.BLSSignature
	sig[0] = 0xc0
	return sig
}()

// switchToCompoundingValidator switches a validator's withdrawal credentials to
// compounding (0x02) and moves any balance above MIN_ACTIVATION_BALANCE into the
// pending_deposits queue.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-switch_to_compounding_validator
func switchToCompoundingValidator(s *stateAccessor, index phase0.ValidatorIndex) {
	validator := s.Validators[index]
	validator.WithdrawalCredentials[0] = 0x02
	queueExcessActiveBalance(s, index)
}

// queueExcessActiveBalance moves any balance above MIN_ACTIVATION_BALANCE from
// the validator's balance into a synthetic pending deposit. Used when a
// validator switches to compounding credentials.
//
// https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-queue_excess_active_balance
func queueExcessActiveBalance(s *stateAccessor, index phase0.ValidatorIndex) {
	balance := s.Balances[index]
	minActivation := phase0.Gwei(s.specs.MinActivationBalance)
	if balance <= minActivation {
		return
	}
	excess := balance - minActivation
	s.Balances[index] = minActivation

	validator := s.Validators[index]
	s.PendingDeposits = append(s.PendingDeposits, &electra.PendingDeposit{
		Pubkey:                validatorKey(validator),
		WithdrawalCredentials: append([]byte(nil), validator.WithdrawalCredentials...),
		Amount:                excess,
		Signature:             blsG2PointAtInfinity,
		Slot:                  0, // GENESIS_SLOT, distinguishes from real deposits
	})
}

// processConsolidationRequest processes an EL consolidation request.
// New in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-process_consolidation_request
func processConsolidationRequest(s *stateAccessor, request *electra.ConsolidationRequest) {
	if request == nil {
		return
	}

	if s.isIzar() {
		processConsolidationRequestIzar(s, request)
		return
	}

	sourceIndex := findValidatorByPubkey(s, request.SourcePubkey)
	targetIndex := findValidatorByPubkey(s, request.TargetPubkey)
	if sourceIndex == nil || targetIndex == nil {
		return
	}

	sourceValidator := s.Validators[*sourceIndex]
	targetValidator := s.Validators[*targetIndex]

	// Validate source credentials
	if !hasExecutionWithdrawalCredential(sourceValidator) {
		return
	}
	if !bytes.Equal(sourceValidator.WithdrawalCredentials[12:], request.SourceAddress[:]) {
		return
	}

	// Self-consolidation: switch source to compounding credentials.
	// Per the spec, this also moves any excess balance (above 32 ETH) into the
	// pending_deposits queue via switch_to_compounding_validator.
	// https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#new-process_consolidation_request
	if *sourceIndex == *targetIndex {
		isValidSwitch := sourceValidator.WithdrawalCredentials[0] == 0x01 &&
			isActiveValidator(sourceValidator, s.currentEpoch()) &&
			sourceValidator.ExitEpoch == FarFutureEpoch
		if isValidSwitch {
			switchToCompoundingValidator(s, *sourceIndex)
		}
		return
	}

	// Check queue limit
	if uint64(len(s.PendingConsolidations)) >= s.specs.PendingConsolidationsLimit {
		return
	}

	// Ignore the request if there is too little available consolidation churn limit
	if s.getConsolidationChurnLimit() <= phase0.Gwei(s.specs.MinActivationBalance) {
		return
	}

	// Check target has compounding credentials
	if targetValidator.WithdrawalCredentials[0] != 0x02 {
		return
	}

	// Check both active and not exiting
	epoch := s.currentEpoch()
	if !isActiveValidator(sourceValidator, epoch) || sourceValidator.ExitEpoch != FarFutureEpoch {
		return
	}
	if !isActiveValidator(targetValidator, epoch) || targetValidator.ExitEpoch != FarFutureEpoch {
		return
	}

	// Check source age
	if epoch < sourceValidator.ActivationEpoch+phase0.Epoch(s.specs.ShardCommitteePeriod) {
		return
	}

	// Check no pending partial withdrawals for source
	for _, pw := range s.PendingPartialWithdrawals {
		if pw.ValidatorIndex == *sourceIndex {
			return
		}
	}

	// Initiate source validator exit using the CONSOLIDATION churn (not the
	// activation/exit churn). Spec: source.exit_epoch =
	// compute_consolidation_epoch_and_update_churn(state, source.effective_balance).
	exitEpoch := computeConsolidationEpochAndUpdateChurn(s, sourceValidator.EffectiveBalance)
	sourceValidator.ExitEpoch = exitEpoch
	sourceValidator.WithdrawableEpoch = exitEpoch + phase0.Epoch(s.specs.MinValidatorWithdrawbilityDelay)

	s.PendingConsolidations = append(s.PendingConsolidations, &electra.PendingConsolidation{
		SourceIndex: *sourceIndex,
		TargetIndex: *targetIndex,
	})

	// [New in Heze:EIP8483]
	if s.Version >= spec.DataVersionHeze {
		removeValidatorPQRegistration(s, *sourceIndex)
	}
}

// processConsolidationRequestIzar implements process_consolidation_request (Izar).
// Validators have no withdrawal credentials, so there is no switch to compounding.
func processConsolidationRequestIzar(s *stateAccessor, request *electra.ConsolidationRequest) {
	if isLegacyPubkey(request.SourcePubkey) || isLegacyPubkey(request.TargetPubkey) {
		return
	}
	// Verify that source != target, so a consolidation cannot be used as an exit
	if request.SourcePubkey == request.TargetPubkey {
		return
	}
	// If the pending consolidations queue is full, consolidation requests are ignored
	if uint64(len(s.PendingConsolidations)) == s.specs.PendingConsolidationsLimit {
		return
	}
	// If there is too little available consolidation churn limit, consolidation requests are ignored
	if s.getConsolidationChurnLimit() <= phase0.Gwei(s.specs.MinActivationBalance) {
		return
	}

	// Verify pubkeys exist
	sourceIndex := findValidatorByPubkeyInRegistry(s, request.SourcePubkey)
	targetIndex := findValidatorByPubkeyInRegistry(s, request.TargetPubkey)
	if sourceIndex == nil || targetIndex == nil {
		return
	}

	sourceValidator := s.Validators[*sourceIndex]
	targetValidator := s.Validators[*targetIndex]

	// Verify the source execution address
	if sourceValidator.ExecutionAddress != request.SourceAddress {
		return
	}

	// The target may not end up more than one increment above its maximum effective balance
	consolidatedBalance := s.Balances[*sourceIndex] + s.Balances[*targetIndex]
	if consolidatedBalance > targetValidator.MaxEffectiveBalance+phase0.Gwei(s.specs.EffectiveBalanceIncrement) {
		return
	}

	// Verify the source and the target are active
	epoch := s.currentEpoch()
	if !isActiveValidator(sourceValidator, epoch) || !isActiveValidator(targetValidator, epoch) {
		return
	}
	// Verify exits for source and target have not been initiated
	if sourceValidator.ExitEpoch != FarFutureEpoch || targetValidator.ExitEpoch != FarFutureEpoch {
		return
	}
	// Verify the source has been active long enough
	if epoch < sourceValidator.ActivationEpoch+phase0.Epoch(s.specs.ShardCommitteePeriod) {
		return
	}
	// Verify the source has no pending withdrawals in the queue
	if getPendingBalanceToWithdraw(s, *sourceIndex) > 0 {
		return
	}

	// initiate_validator_consolidation
	exitEpoch := computeConsolidationEpochAndUpdateChurn(s, sourceValidator.EffectiveBalance)
	sourceValidator.ExitEpoch = exitEpoch
	sourceValidator.WithdrawableEpoch = exitEpoch + phase0.Epoch(s.specs.MinValidatorWithdrawbilityDelay)

	s.PendingConsolidations = append(s.PendingConsolidations, &electra.PendingConsolidation{
		SourceIndex: *sourceIndex,
		TargetIndex: *targetIndex,
	})
}

// processSetSweepThresholdRequest implements process_set_sweep_threshold_request (EIP-8148).
func processSetSweepThresholdRequest(s *stateAccessor, request *izar.SetSweepThresholdRequest) {
	if request == nil {
		return
	}

	index := findValidatorByPubkeyInRegistry(s, request.ValidatorPubkey.DepositPubKey())
	if index == nil {
		return
	}

	validator := s.Validators[*index]

	if validator.ExecutionAddress != request.SourceAddress {
		return
	}
	if validator.ExitEpoch != FarFutureEpoch {
		return
	}
	if validator.MaxEffectiveBalance == request.Threshold {
		return
	}
	if request.Threshold < s.Balances[*index] {
		return
	}
	if uint64(request.Threshold)%s.specs.EffectiveBalanceIncrement != 0 {
		return
	}
	if request.Threshold < phase0.Gwei(s.specs.MinActivationBalance) {
		return
	}
	if request.Threshold > phase0.Gwei(s.specs.MaxEffectiveBalanceIzar) {
		return
	}

	validator.MaxEffectiveBalance = request.Threshold
}

// processExecutionPayloadBid records the builder's bid in builder_pending_payments.
// Returns the parent block's slot, read from the previous bid in the state before
// it is overwritten. It is later passed to processAttestation to look up the
// payload availability of the attested block.
// New in Gloas: https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#new-process_execution_payload_bid
func processExecutionPayloadBid(s *stateAccessor, block *all.SignedBeaconBlock) phase0.Slot {
	if s.Version < spec.DataVersionGloas {
		return 0
	}

	if block == nil || block.Message == nil || block.Message.Body == nil {
		return 0
	}

	signedBid := block.Message.Body.SignedExecutionPayloadBid
	if signedBid == nil || signedBid.Message == nil {
		return 0
	}

	bid := signedBid.Message

	// Cache the parent block's slot before overwriting the bid
	var parentSlot phase0.Slot
	if s.LatestExecutionPayloadBid != nil {
		parentSlot = s.LatestExecutionPayloadBid.Slot
	}

	// Cache the signed execution payload bid (always, regardless of amount)
	s.LatestExecutionPayloadBid = bid

	// Record the pending payment if there is some payment
	if bid.Value > 0 {
		slotsPerEpoch := s.specs.SlotsPerEpoch
		paymentIdx := slotsPerEpoch + uint64(s.Slot)%slotsPerEpoch
		if paymentIdx < uint64(len(s.BuilderPendingPayments)) {
			s.BuilderPendingPayments[paymentIdx] = &gloas.BuilderPendingPayment{
				Weight: 0,
				Withdrawal: &gloas.BuilderPendingWithdrawal{
					FeeRecipient: bid.FeeRecipient,
					Amount:       bid.Value,
					BuilderIndex: bid.BuilderIndex,
				},
				ProposerIndex: block.Message.ProposerIndex,
			}
		}
	}

	return parentSlot
}

// processSyncAggregate processes the sync committee aggregate.
// https://github.com/ethereum/consensus-specs/blob/master/specs/altair/beacon-chain.md#sync-aggregate-processing
func processSyncAggregate(s *stateAccessor, block *all.SignedBeaconBlock) {
	if block == nil || block.Message == nil || block.Message.Body == nil {
		return
	}

	syncAggregate := block.Message.Body.SyncAggregate
	if syncAggregate == nil {
		return
	}

	committeeSize := s.specs.SyncCommitteeSize
	if committeeSize == 0 || s.CurrentSyncCommittee == nil {
		return
	}

	totalActiveBalance := s.getTotalActiveBalance()
	totalActiveIncrements := uint64(totalActiveBalance) / s.specs.EffectiveBalanceIncrement
	totalBaseRewards := totalActiveIncrements * uint64(s.getBaseRewardPerIncrement())
	maxParticipantRewards := totalBaseRewards * SyncRewardWeight / WeightDenominator / s.specs.SlotsPerEpoch
	participantReward := phase0.Gwei(maxParticipantRewards / committeeSize)
	proposerReward := participantReward * ProposerWeight / (WeightDenominator - ProposerWeight)

	// Build pubkey → validator index map for the sync committee
	syncCommitteePubkeys := s.CurrentSyncCommittee.Pubkeys
	proposerIndex := s.getProposerIndex()

	for i := uint64(0); i < committeeSize && i < uint64(len(syncCommitteePubkeys)); i++ {
		validatorIndex := findValidatorByPubkey(s, syncCommitteePubkeys[i])
		if validatorIndex == nil {
			continue
		}

		byteIdx := i / 8
		bitIdx := i % 8
		if byteIdx < uint64(len(syncAggregate.SyncCommitteeBits)) &&
			syncAggregate.SyncCommitteeBits[byteIdx]&(1<<bitIdx) != 0 {
			s.increaseBalance(*validatorIndex, participantReward)
			s.increaseBalance(proposerIndex, proposerReward)
		} else {
			s.decreaseBalance(*validatorIndex, participantReward)
		}
	}
}

// slashValidator applies the slashing penalty to a validator.
// Modified in Electra: https://github.com/ethereum/consensus-specs/blob/master/specs/electra/beacon-chain.md#modified-slash_validator
func slashValidator(s *stateAccessor, index phase0.ValidatorIndex) {
	validator := s.Validators[index]
	epoch := s.currentEpoch()

	// The exit is initiated first: it sets withdrawable_epoch to exit_epoch +
	// MIN_VALIDATOR_WITHDRAWABILITY_DELAY, which the slashing delay below then extends.
	initiateValidatorExit(s, index)

	validator.Slashed = true
	validator.WithdrawableEpoch = maxEpoch(validator.WithdrawableEpoch, epoch+phase0.Epoch(s.specs.EpochsPerSlashingVector))

	slashingIdx := uint64(epoch) % s.specs.EpochsPerSlashingVector
	s.Slashings[slashingIdx] += validator.EffectiveBalance

	minPenaltyQuotient := s.specs.MinSlashingPenaltyQuotientElectra
	if minPenaltyQuotient == 0 {
		minPenaltyQuotient = s.specs.MinSlashingPenaltyQuotientBellatrix
	}
	if minPenaltyQuotient == 0 {
		minPenaltyQuotient = s.specs.MinSlashingPenaltyQuotient
	}
	if minPenaltyQuotient > 0 {
		penalty := validator.EffectiveBalance / phase0.Gwei(minPenaltyQuotient)
		s.decreaseBalance(index, penalty)
	}

	// Proposer + whistleblower reward
	proposerIndex := s.getProposerIndex()
	whistleblowerRewardQuotient := s.specs.WhistleblowerRewardQuotientElectra
	if whistleblowerRewardQuotient == 0 {
		whistleblowerRewardQuotient = s.specs.WhitelistRewardQuotient
	}
	if whistleblowerRewardQuotient > 0 {
		// Block processing never names a whistleblower, so the proposer is also the
		// whistleblower and collects both shares of the reward.
		whistleblowerIndex := proposerIndex
		whistleblowerReward := validator.EffectiveBalance / phase0.Gwei(whistleblowerRewardQuotient)
		proposerReward := whistleblowerReward * ProposerWeight / WeightDenominator
		s.increaseBalance(proposerIndex, proposerReward)
		s.increaseBalance(whistleblowerIndex, whistleblowerReward-proposerReward)
	}

	// New in Gloas: remove pending builder payments for blocks proposed by the slashed validator.
	// https://github.com/ethereum/consensus-specs/pull/5719
	if s.Version >= spec.DataVersionGloas {
		for i, payment := range s.BuilderPendingPayments {
			if payment != nil && payment.ProposerIndex == index {
				s.BuilderPendingPayments[i] = &gloas.BuilderPendingPayment{}
			}
		}
	}
}

// getProposerIndex returns the proposer for the current slot from the lookahead.
// Modified in Fulu: https://github.com/ethereum/consensus-specs/blob/master/specs/fulu/beacon-chain.md#modified-get_beacon_proposer_index
func (s *stateAccessor) getProposerIndex() phase0.ValidatorIndex {
	if len(s.ProposerLookahead) > 0 {
		idx := uint64(s.Slot) % s.specs.SlotsPerEpoch
		return s.ProposerLookahead[idx]
	}
	// Fallback: compute directly
	candidates := s.getProposerCandidates(s.currentEpoch())
	return computeProposerIndex(s, candidates, s.currentEpoch(), s.Slot)
}

// getBlockRootAtSlot returns the block root at a specific slot.
// https://github.com/ethereum/consensus-specs/blob/master/specs/phase0/beacon-chain.md#get_block_root_at_slot
func getBlockRootAtSlot(s *stateAccessor, slot phase0.Slot) phase0.Root {
	return s.BlockRoots[uint64(slot)%s.specs.SlotsPerHistoricalRoot]
}

// isAttestationSameSlot checks if the attestation is for the block at the attestation slot.
// New in Gloas: https://github.com/ethereum/consensus-specs/blob/master/specs/gloas/beacon-chain.md#new-is_attestation_same_slot
func isAttestationSameSlot(s *stateAccessor, data *phase0.AttestationData) bool {
	if data.Slot == 0 {
		return true
	}
	blockRoot := data.BeaconBlockRoot
	slotBlockRoot := getBlockRootAtSlot(s, data.Slot)
	prevBlockRoot := getBlockRootAtSlot(s, data.Slot-1)
	return blockRoot == slotBlockRoot && blockRoot != prevBlockRoot
}

// findValidatorByPubkey looks up a validator index by BLS public key.
// Uses a cached map for O(1) lookups after first call.
func findValidatorByPubkey(s *stateAccessor, pubkey phase0.BLSPubKey) *phase0.ValidatorIndex {
	if s.caches.pubkeyCache == nil {
		epoch := s.currentEpoch()

		// Include active validators AND recently-exited validators that could
		// still be serving on a sync committee. Sync committees are recomputed
		// every EPOCHS_PER_SYNC_COMMITTEE_PERIOD epochs; a committee chosen at
		// the start of the current period serves for its full duration, so we
		// need validators that were active at any point in the last 2 periods.
		syncPeriod := phase0.Epoch(s.specs.EpochsPerSyncCommitteePeriod)
		cutoff := phase0.Epoch(0)
		if epoch > 2*syncPeriod {
			cutoff = epoch - 2*syncPeriod
		}

		s.caches.pubkeyCache = make(map[phase0.BLSPubKey]phase0.ValidatorIndex, len(s.Validators))
		for i, v := range s.Validators {
			// Active now, or exited recently enough to still be on a sync committee.
			if isActiveValidator(v, epoch) || v.ExitEpoch >= cutoff {
				s.caches.pubkeyCache[validatorKey(v)] = phase0.ValidatorIndex(i)
			}
		}
	}
	if idx, ok := s.caches.pubkeyCache[pubkey]; ok {
		return &idx
	}
	return nil
}

func maxEpoch(a, b phase0.Epoch) phase0.Epoch {
	if a > b {
		return a
	}
	return b
}

// Unused import guards.
var (
	_ = (*electra.WithdrawalRequest)(nil)
	_ = (*electra.ConsolidationRequest)(nil)
	_ = slices.Contains[[]int]
)

// validatorPreregistrationIndex implements get_validator_preregistration.
func validatorPreregistrationIndex(s *stateAccessor, pubkey izar.XMSSPubKey) int {
	for i, preregistration := range s.ValidatorPreregistrations {
		if preregistration.PublicKey == pubkey {
			return i
		}
	}

	return -1
}

// builderPreregistrationIndex implements get_builder_preregistration.
func builderPreregistrationIndex(s *stateAccessor, pubkey izar.XMSSPubKey) int {
	for i, preregistration := range s.BuilderPreregistrations {
		if preregistration.PublicKey == pubkey {
			return i
		}
	}

	return -1
}

// isPendingValidator implements is_pending_validator (Izar).
func isPendingValidator(s *stateAccessor, pubkey izar.XMSSPubKey) bool {
	for _, deposit := range s.PendingDeposits {
		if xmssKey(ComputeDepositPubkey(deposit.Pubkey, deposit.WithdrawalCredentials)) == pubkey {
			return true
		}
	}

	return false
}

// processValidatorPreregistrationRequest implements process_validator_preregistration_request.
func processValidatorPreregistrationRequest(s *stateAccessor, request *izar.ValidatorPreregistrationRequest) {
	if uint64(len(s.ValidatorPreregistrations)) >= s.specs.PreregistrationsLimit {
		return
	}

	if validatorPreregistrationIndex(s, request.PublicKey) >= 0 {
		return
	}

	if findValidatorByPubkeyInRegistry(s, request.PublicKey.DepositPubKey()) != nil {
		return
	}

	if isPendingValidator(s, request.PublicKey) {
		return
	}

	s.ValidatorPreregistrations = append(s.ValidatorPreregistrations, &izar.ValidatorPreregistration{
		PublicKey:             request.PublicKey,
		WithdrawalCredentials: append([]byte(nil), request.WithdrawalCredentials...),
		VRFRoot:               request.VRFRoot,
		ExpiryEpoch:           s.currentEpoch() + phase0.Epoch(s.specs.PreregistrationExpiryEpochs),
	})
}

// processBuilderPreregistrationRequest implements process_builder_preregistration_request.
func processBuilderPreregistrationRequest(s *stateAccessor, request *izar.BuilderPreregistrationRequest) {
	if uint64(len(s.BuilderPreregistrations)) >= s.specs.PreregistrationsLimit {
		return
	}

	if builderPreregistrationIndex(s, request.PublicKey) >= 0 {
		return
	}

	if _, isBuilder := findBuilderByPubkey(s, request.PublicKey.DepositPubKey()); isBuilder {
		return
	}

	s.BuilderPreregistrations = append(s.BuilderPreregistrations, &izar.BuilderPreregistration{
		PublicKey:             request.PublicKey,
		WithdrawalCredentials: append([]byte(nil), request.WithdrawalCredentials...),
		ExpiryEpoch:           s.currentEpoch() + phase0.Epoch(s.specs.PreregistrationExpiryEpochs),
	})
}

// processVoluntaryExitRequest implements process_voluntary_exit_request.
func processVoluntaryExitRequest(s *stateAccessor, request *izar.VoluntaryExitRequest) {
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
