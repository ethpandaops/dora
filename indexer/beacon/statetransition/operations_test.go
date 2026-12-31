package statetransition

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestIzarConsolidationRequest(t *testing.T) {
	s := newIzarTestState(10, 3)
	s.specs.ShardCommitteePeriod = 0
	s.specs.PendingConsolidationsLimit = 8
	s.specs.ConsolidationChurnLimitQuotient = 1
	s.Validators[1].MaxEffectiveBalance = 64 * gwei

	request := func(source, target byte) *electra.ConsolidationRequest {
		return &electra.ConsolidationRequest{
			SourceAddress: s.Validators[source-1].ExecutionAddress,
			SourcePubkey:  xmssTestKey(source).DepositPubKey(),
			TargetPubkey:  xmssTestKey(target).DepositPubKey(),
		}
	}

	// source == target is no longer a switch to compounding
	processConsolidationRequest(s, request(1, 1))

	if len(s.PendingConsolidations) != 0 {
		t.Fatalf("pending consolidations = %d, want 0", len(s.PendingConsolidations))
	}

	// Izar accepts a consolidation even above the target sweep threshold.
	s.Balances[0], s.Balances[1] = 34*gwei, 32*gwei
	processConsolidationRequest(s, request(1, 2))

	if len(s.PendingConsolidations) != 1 || s.Validators[0].ExitEpoch == FarFutureEpoch {
		t.Fatalf("consolidation was not accepted: %d pending, exit %d", len(s.PendingConsolidations), s.Validators[0].ExitEpoch)
	}
}

func TestIzarValidatorFromDeposit(t *testing.T) {
	s := newIzarTestState(10, 1)

	address := bellatrix.ExecutionAddress{19: 0xaa}

	for _, tc := range []struct {
		increments uint16
		want       phase0.Gwei
	}{
		{0, 8192 * gwei},  // below MIN_ACTIVATION_BALANCE: the maximum
		{31, 8192 * gwei}, // below MIN_ACTIVATION_BALANCE: the maximum
		{32, 32 * gwei},
		{2048, 2048 * gwei},
		{8193, 8192 * gwei}, // above the maximum
	} {
		validator := ValidatorFromIzarDeposit(s.specs, &izar.PendingValidatorDeposit{PublicKey: xmssTestKey(9), ExecutionAddress: address, Amount: 4096 * gwei, MaxEffectiveBalance: phase0.Gwei(tc.increments)*gwei + 1})
		if validator.MaxEffectiveBalance != tc.want || validator.EffectiveBalance != min(tc.want, 4096*gwei) {
			t.Errorf("%d increments: max %d, effective %d", tc.increments, validator.MaxEffectiveBalance, validator.EffectiveBalance)
		}

		if validator.ExecutionAddress[19] != 0xaa || validator.WithdrawalCredentials != nil {
			t.Errorf("%d increments: address %x, credentials %x", tc.increments, validator.ExecutionAddress, validator.WithdrawalCredentials)
		}
	}
}
