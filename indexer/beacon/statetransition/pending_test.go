package statetransition

import (
	"testing"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestIzarDepositProcessing(t *testing.T) {
	s := newIzarTestState(10, 2)
	s.specs.MinPerEpochChurnLimitElectra = 128 * uint64(gwei)
	s.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 9}
	var creds [32]byte
	creds[0], creds[12] = 1, 0xee
	request := &izar.ValidatorDepositRequest{PublicKey: xmssTestKey(9), VRFRoot: izar.VRFRoot{0xaa}, Amount: 32 * gwei, MaxEffectiveBalance: 32*gwei + 1}
	applyExecutionRequests(s, &all.ExecutionRequests{
		Deposits:              []*electra.DepositRequest{{WithdrawalCredentials: creds[:], Amount: 42}},
		LegacyBuilderDeposits: []*gloas.BuilderDepositRequest{{WithdrawalCredentials: make([]byte, 32), Amount: 83}},
		ValidatorDeposits:     []*izar.ValidatorDepositRequest{request, request},
		IzarBuilderDeposits:   []*izar.BuilderDepositRequest{{PublicKey: xmssTestKey(9), Amount: 42}},
	})
	if len(s.BuilderPendingWithdrawals) != 1 || s.BuilderPendingWithdrawals[0].BuilderIndex != BuilderIndexDepositRefund || s.BuilderPendingWithdrawals[0].FeeRecipient[0] != 0xee || s.BuilderPendingWithdrawals[0].Amount != 42 {
		t.Fatalf("wrong refunds: %+v", s.BuilderPendingWithdrawals)
	}
	if len(s.Builders) != 1 || s.Builders[0].Balance != 42 {
		t.Fatalf("native builder deposit was not applied: %+v", s.Builders)
	}
	if err := processPendingDeposits(s); err != nil {
		t.Fatal(err)
	}
	if len(s.Validators) != 2 {
		t.Fatal("deposit applied before finalization")
	}
	s.FinalizedCheckpoint.Epoch = 10
	if err := processPendingDeposits(s); err != nil {
		t.Fatal(err)
	}
	if len(s.Validators) != 3 || s.Balances[2] != 64*gwei {
		t.Fatalf("wrong count or top-up: %d %v", len(s.Validators), s.Balances)
	}
	v := s.Validators[2]
	if types.ValidatorKey(v) != types.PubKey(request.PublicKey.DepositPubKey()) || v.VRFRoot != request.VRFRoot || v.ValidatorVersion != 3 || v.MaxEffectiveBalance != 32*gwei {
		t.Fatalf("wrong new validator: %+v", v)
	}
}

func TestIzarDepositChurnCarry(t *testing.T) {
	s := newIzarTestState(10, 1)
	s.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 9}
	s.PendingValidatorDeposits = []*izar.PendingValidatorDeposit{{PublicKey: xmssTestKey(9), Amount: 1 << 50, Slot: 1}}
	if err := processPendingDeposits(s); err != nil {
		t.Fatal(err)
	}
	if len(s.Validators) != 1 || len(s.PendingValidatorDeposits) != 1 || s.DepositBalanceToConsume == 0 {
		t.Fatalf("oversized deposit should remain queued and carry churn: %d %d %d", len(s.Validators), len(s.PendingValidatorDeposits), s.DepositBalanceToConsume)
	}
}

func TestIzarLegacyKeyDerivation(t *testing.T) {
	legacy := phase0.BLSPubKey{0: 0x8f, 39: 0x01, 40: 0x02}
	if got := ComputeLegacyXMSSPubkey(legacy); got != (izar.XMSSPubKey{0: 0x8f, 39: 0x01}) {
		t.Fatalf("legacy XMSS key = %x", got)
	}
}
