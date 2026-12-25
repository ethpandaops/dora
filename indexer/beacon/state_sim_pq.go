package beacon

import (
	"bytes"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// simPQRegistry tracks the EIP-8483 PQ registrations of the replayed epoch.
type simPQRegistry struct {
	validatorRegs map[phase0.ValidatorIndex]heze.ValidatorPQRegistration
	validatorKeys map[[izar.XMSSPubKeySize]byte]phase0.ValidatorIndex
	builderRegs   map[phase0.BLSPubKey][40]byte
	builderPQData map[[40]byte]bool
}

func (sim *stateSimulator) getPQRegistry() *simPQRegistry {
	if sim.prevState.pqRegistry != nil || sim.prevState.pqRegistryUnavailable {
		return sim.prevState.pqRegistry
	}

	dependentState := sim.epochStats.dependentState
	if dependentState == nil || dependentState.loadingStatus.Load() != 2 {
		sim.prevState.pqRegistryUnavailable = true
		return nil
	}

	registry := &simPQRegistry{
		validatorRegs: make(map[phase0.ValidatorIndex]heze.ValidatorPQRegistration, len(dependentState.validatorPQRegistrations)),
		validatorKeys: make(map[[izar.XMSSPubKeySize]byte]phase0.ValidatorIndex, len(dependentState.validatorPQRegistrations)),
		builderRegs:   make(map[phase0.BLSPubKey][40]byte, len(dependentState.builderPQRegistrations)),
		builderPQData: make(map[[40]byte]bool, len(dependentState.builderPQRegistrations)),
	}

	for index, registration := range dependentState.validatorPQRegistrations {
		registry.validatorRegs[index] = registration
		registry.validatorKeys[validatorPQKey(registration.PQData)] = index
	}

	for pubkey, registration := range dependentState.builderPQRegistrations {
		registry.builderRegs[pubkey] = registration.PQData
		registry.builderPQData[registration.PQData] = true
	}

	sim.prevState.pqRegistry = registry

	return registry
}

func validatorPQKey(pqData [80]byte) [izar.XMSSPubKeySize]byte {
	var key [izar.XMSSPubKeySize]byte
	copy(key[:], pqData[:izar.XMSSPubKeySize])
	return key
}

// applyValidatorPQRegistration mirrors process_validator_pq_registration_request (Heze/EIP-8483).
func (sim *stateSimulator) applyValidatorPQRegistration(request *heze.ValidatorPQRegistrationRequest) uint8 {
	if request == nil {
		return dbtypes.PQRegistrationResultUnknown
	}

	index, found := sim.indexer.pubkeyCache.Get(types.PubKey(request.ValidatorPubkey))
	if !found {
		return dbtypes.PQRegistrationResultNotFound
	}

	validator := sim.getValidator(index)
	if validator == nil {
		return dbtypes.PQRegistrationResultNotFound
	}

	if validator.ExitEpoch != FarFutureEpoch {
		return dbtypes.PQRegistrationResultExited
	}

	if len(validator.WithdrawalCredentials) < 32 || (validator.WithdrawalCredentials[0] != 0x01 && validator.WithdrawalCredentials[0] != 0x02) {
		return dbtypes.PQRegistrationResultInvalidCredentials
	}

	if !bytes.Equal(validator.WithdrawalCredentials[12:], request.SourceAddress[:]) {
		return dbtypes.PQRegistrationResultInvalidSender
	}

	// a request is a consolidation if the first 32 bytes of its PQ data are zero
	isConsolidation := [32]byte(request.PQData[:32]) == [32]byte{}
	targetIndex := index
	pqData := request.PQData

	registry := sim.getPQRegistry()

	if isConsolidation {
		target, targetFound := sim.indexer.pubkeyCache.Get(types.PubKey(request.PQData[32:]))
		if !targetFound || target == index {
			return dbtypes.PQRegistrationResultInvalidTarget
		}

		if request.SweepThreshold != 0 {
			return dbtypes.PQRegistrationResultInvalidSweepThreshold
		}

		targetValidator := sim.getValidator(target)
		if targetValidator == nil || targetValidator.ActivationEpoch > sim.epochStats.epoch || targetValidator.ExitEpoch != FarFutureEpoch {
			return dbtypes.PQRegistrationResultInvalidTarget
		}

		if registry == nil {
			return dbtypes.PQRegistrationResultAccepted
		}

		// the target must have registered for itself
		if targetReg, exists := registry.validatorRegs[target]; !exists || targetReg.TargetIndex != target {
			return dbtypes.PQRegistrationResultInvalidTarget
		}

		targetIndex = target
		pqData = [80]byte{}
	} else {
		if registry == nil {
			return dbtypes.PQRegistrationResultAccepted
		}

		if owner, exists := registry.validatorKeys[validatorPQKey(request.PQData)]; exists && owner != index {
			return dbtypes.PQRegistrationResultDuplicateKey
		}
	}

	result := dbtypes.PQRegistrationResultRegistered
	if existing, exists := registry.validatorRegs[index]; exists {
		if existing.PQData == pqData && existing.TargetIndex == targetIndex && existing.SweepThreshold == request.SweepThreshold {
			result = dbtypes.PQRegistrationResultUnchanged
		} else {
			result = dbtypes.PQRegistrationResultUpdated
		}

		if oldKey := validatorPQKey(existing.PQData); registry.validatorKeys[oldKey] == index {
			delete(registry.validatorKeys, oldKey)
		}
	}

	registry.validatorRegs[index] = heze.ValidatorPQRegistration{
		ValidatorIndex: index,
		PQData:         pqData,
		TargetIndex:    targetIndex,
		SweepThreshold: request.SweepThreshold,
	}
	if targetIndex == index {
		registry.validatorKeys[validatorPQKey(pqData)] = index
	}

	return result
}

// applyBuilderPQRegistration mirrors process_builder_pq_registration_request (Heze/EIP-8483).
func (sim *stateSimulator) applyBuilderPQRegistration(request *heze.BuilderPQRegistrationRequest) uint8 {
	if request == nil {
		return dbtypes.PQRegistrationResultUnknown
	}

	pubkey := types.PubKey(request.BuilderPubkey)
	var builderFound bool
	if index, found := sim.indexer.builderPubkeyCache.Get(pubkey); found {
		builder := sim.indexer.builderCache.getBuilderByIndexAndRoot(gloas.BuilderIndex(index), sim.epochStats.dependentRoot)
		if builder != nil && types.BuilderKey(builder) == pubkey {
			builderFound = true

			if builder.WithdrawableEpoch != FarFutureEpoch {
				return dbtypes.PQRegistrationResultExited
			}

			if builder.ExecutionAddress != request.SourceAddress {
				return dbtypes.PQRegistrationResultInvalidSender
			}
		}
	}

	if !builderFound {
		if sim.prevState.registeredBuilders[pubkey] {
			return dbtypes.PQRegistrationResultUnknown
		}
		return dbtypes.PQRegistrationResultNotFound
	}

	registry := sim.getPQRegistry()
	if registry == nil {
		return dbtypes.PQRegistrationResultAccepted
	}

	if registry.builderPQData[request.PQData] {
		return dbtypes.PQRegistrationResultDuplicateKey
	}

	result := dbtypes.PQRegistrationResultRegistered
	if existing, exists := registry.builderRegs[request.BuilderPubkey]; exists {
		result = dbtypes.PQRegistrationResultUpdated
		delete(registry.builderPQData, existing)
	}

	registry.builderRegs[request.BuilderPubkey] = request.PQData
	registry.builderPQData[request.PQData] = true

	return result
}
