package beacon

import (
	"testing"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestApplyValidatorPQRegistration(t *testing.T) {
	indexer := &Indexer{}
	indexer.pubkeyCache = newPubkeyCache(indexer, "")

	address := bellatrix.ExecutionAddress{0xaa}
	validators := make(map[phase0.ValidatorIndex]*all.Validator, 4)
	pubkey := func(index byte) phase0.BLSPubKey {
		return phase0.BLSPubKey{0x80, index}
	}

	for index := byte(0); index < 4; index++ {
		credentials := make([]byte, 32)
		credentials[0] = 0x01
		copy(credentials[12:], address[:])
		validators[phase0.ValidatorIndex(index)] = &all.Validator{
			PublicKey:             all.PubKey(pubkey(index)),
			WithdrawalCredentials: credentials,
			ExitEpoch:             FarFutureEpoch,
		}
		indexer.pubkeyCache.Add(types.PubKey(pubkey(index)), phase0.ValidatorIndex(index))
	}

	validators[2].WithdrawalCredentials = make([]byte, 32)
	validators[3].ExitEpoch = 5

	sim := &stateSimulator{
		indexer:    indexer,
		epochStats: &EpochStats{epoch: 10},
		prevState: &stateSimulatorState{
			validatorMap: validators,
			pqRegistry: &simPQRegistry{
				validatorRegs: map[phase0.ValidatorIndex]heze.ValidatorPQRegistration{},
				validatorKeys: map[[40]byte]phase0.ValidatorIndex{},
			},
		},
	}

	registration := func(index byte, key byte, threshold uint16) *heze.ValidatorPQRegistrationRequest {
		return &heze.ValidatorPQRegistrationRequest{
			SourceAddress:   address,
			ValidatorPubkey: pubkey(index),
			PQData:          [80]byte{key},
			SweepThreshold:  threshold,
		}
	}
	consolidation := func(source byte, target phase0.BLSPubKey, threshold uint16) *heze.ValidatorPQRegistrationRequest {
		request := registration(source, 0, threshold)
		copy(request.PQData[32:], target[:])

		return request
	}
	foreign := registration(0, 0x11, 0)
	foreign.SourceAddress = bellatrix.ExecutionAddress{0xbb}

	for _, tc := range []struct {
		name    string
		request *heze.ValidatorPQRegistrationRequest
		result  uint8
	}{
		{"unknown validator", registration(9, 0x11, 0), dbtypes.PQRegistrationResultNotFound},
		{"bls credentials", registration(2, 0x11, 0), dbtypes.PQRegistrationResultInvalidCredentials},
		{"exited", registration(3, 0x11, 0), dbtypes.PQRegistrationResultExited},
		{"foreign sender", foreign, dbtypes.PQRegistrationResultInvalidSender},
		{"consolidation into an unregistered target", consolidation(1, pubkey(0), 0), dbtypes.PQRegistrationResultInvalidTarget},
		{"first registration", registration(0, 0x11, 64), dbtypes.PQRegistrationResultRegistered},
		{"repeated registration", registration(0, 0x11, 64), dbtypes.PQRegistrationResultUnchanged},
		{"new sweep threshold", registration(0, 0x11, 128), dbtypes.PQRegistrationResultUpdated},
		{"key of another validator", registration(1, 0x11, 0), dbtypes.PQRegistrationResultDuplicateKey},
		{"consolidation into itself", consolidation(0, pubkey(0), 0), dbtypes.PQRegistrationResultInvalidTarget},
		{"consolidation into an unknown key", consolidation(1, pubkey(9), 0), dbtypes.PQRegistrationResultInvalidTarget},
		{"consolidation with a sweep threshold", consolidation(1, pubkey(0), 64), dbtypes.PQRegistrationResultInvalidSweepThreshold},
		{"consolidation", consolidation(1, pubkey(0), 0), dbtypes.PQRegistrationResultRegistered},
		{"repeated consolidation", consolidation(1, pubkey(0), 0), dbtypes.PQRegistrationResultUnchanged},
		{"consolidation into a consolidated validator", consolidation(0, pubkey(1), 0), dbtypes.PQRegistrationResultInvalidTarget},
		{"registration replacing a consolidation", registration(1, 0x22, 0), dbtypes.PQRegistrationResultUpdated},
	} {
		if result := sim.applyValidatorPQRegistration(tc.request); result != tc.result {
			t.Errorf("%s: result = %d, want %d", tc.name, result, tc.result)
		}
	}

	// without the registration state only the validator checks are possible
	sim.prevState.pqRegistry = nil
	sim.prevState.pqRegistryUnavailable = true

	if result := sim.applyValidatorPQRegistration(registration(0, 0x33, 0)); result != dbtypes.PQRegistrationResultAccepted {
		t.Errorf("without registration state: result = %d", result)
	}
}
