package statetransition

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestIzarDepositRequestHonoursPreregistration(t *testing.T) {
	s := newIzarTestState(10, 2)
	key := xmssTestKey(9)
	credentials := append([]byte{0x01}, make([]byte, 31)...)
	vrfRoot := izar.VRFRoot{0x11}

	processValidatorPreregistrationRequest(s, &izar.ValidatorPreregistrationRequest{
		PublicKey: key, WithdrawalCredentials: credentials, VRFRoot: vrfRoot,
	})

	if len(s.ValidatorPreregistrations) != 1 || s.ValidatorPreregistrations[0].ExpiryEpoch != 14 {
		t.Fatalf("preregistrations = %+v", s.ValidatorPreregistrations)
	}

	// a key that is already a validator cannot preregister
	processValidatorPreregistrationRequest(s, &izar.ValidatorPreregistrationRequest{PublicKey: xmssTestKey(1)})

	if len(s.ValidatorPreregistrations) != 1 {
		t.Fatalf("an existing validator preregistered")
	}

	request := &electra.DepositRequest{Pubkey: key.DepositPubKey(), WithdrawalCredentials: credentials, Amount: 32 * gwei}

	// wrong VRF root: discarded, binding stays
	processDepositRequest(s, request)

	if len(s.PendingDeposits) != 0 || len(s.ValidatorPreregistrations) != 1 {
		t.Fatalf("a deposit that does not match the binding was queued")
	}

	copy(request.Signature[:], vrfRoot[:])
	processDepositRequest(s, request)

	if len(s.PendingDeposits) != 1 || len(s.ValidatorPreregistrations) != 0 {
		t.Fatalf("matching deposit: %d queued, %d preregistrations", len(s.PendingDeposits), len(s.ValidatorPreregistrations))
	}
}

func TestIzarVoluntaryExitRequest(t *testing.T) {
	s := newIzarTestState(10, 2)
	s.specs.ShardCommitteePeriod = 256

	// too young to exit
	processVoluntaryExitRequest(s, &izar.VoluntaryExitRequest{PublicKey: xmssTestKey(1)})

	if s.Validators[0].ExitEpoch != FarFutureEpoch {
		t.Fatal("a validator exited before the shard committee period")
	}

	s.specs.ShardCommitteePeriod = 0

	processVoluntaryExitRequest(s, &izar.VoluntaryExitRequest{PublicKey: xmssTestKey(5)})
	processVoluntaryExitRequest(s, &izar.VoluntaryExitRequest{PublicKey: xmssTestKey(1)})

	if s.Validators[0].ExitEpoch == FarFutureEpoch || s.Validators[1].ExitEpoch != FarFutureEpoch {
		t.Errorf("exit epochs = %d, %d", s.Validators[0].ExitEpoch, s.Validators[1].ExitEpoch)
	}
}

func TestIzarSetSweepThresholdRequest(t *testing.T) {
	s := newIzarTestState(10, 2)
	s.Balances[0] = 40 * gwei

	request := func(threshold phase0.Gwei) *izar.SetSweepThresholdRequest {
		return &izar.SetSweepThresholdRequest{
			SourceAddress:   s.Validators[0].ExecutionAddress,
			ValidatorPubkey: xmssTestKey(1),
			Threshold:       threshold,
		}
	}

	for _, tc := range []struct {
		name      string
		threshold phase0.Gwei
		accepted  bool
	}{
		{"below the balance", 39 * gwei, false},
		{"not a whole increment", 64*gwei + 1, false},
		{"above the maximum", 8193 * gwei, false},
		{"valid", 64 * gwei, true},
		{"unchanged", 64 * gwei, true},
	} {
		processSetSweepThresholdRequest(s, request(tc.threshold))

		if got := s.Validators[0].MaxEffectiveBalance == tc.threshold; got != tc.accepted {
			t.Errorf("%s: max effective balance = %d", tc.name, s.Validators[0].MaxEffectiveBalance)
		}
	}

	// a request from another address is ignored
	foreign := request(128 * gwei)
	foreign.SourceAddress = s.Validators[1].ExecutionAddress
	processSetSweepThresholdRequest(s, foreign)

	if s.Validators[0].MaxEffectiveBalance != 64*gwei {
		t.Errorf("foreign request changed the threshold to %d", s.Validators[0].MaxEffectiveBalance)
	}
}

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
	// the target would end up more than one increment above its max effective balance
	s.Balances[0], s.Balances[1] = 34*gwei, 32*gwei
	processConsolidationRequest(s, request(1, 2))

	if len(s.PendingConsolidations) != 0 {
		t.Fatalf("pending consolidations = %d, want 0", len(s.PendingConsolidations))
	}

	s.Balances[0] = 33 * gwei
	processConsolidationRequest(s, request(1, 2))

	if len(s.PendingConsolidations) != 1 || s.Validators[0].ExitEpoch == FarFutureEpoch {
		t.Fatalf("consolidation was not accepted: %d pending, exit %d", len(s.PendingConsolidations), s.Validators[0].ExitEpoch)
	}
}

func TestIzarValidatorFromDeposit(t *testing.T) {
	s := newIzarTestState(10, 1)

	credentials := make([]byte, 32)
	credentials[0], credentials[31] = 0x01, 0xaa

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
		credentials[1], credentials[2] = byte(tc.increments), byte(tc.increments>>8)

		validator := getValidatorFromDeposit(s, xmssTestKey(9).DepositPubKey(), credentials, 4096*gwei)
		if validator.MaxEffectiveBalance != tc.want || validator.EffectiveBalance != min(tc.want, 4096*gwei) {
			t.Errorf("%d increments: max %d, effective %d", tc.increments, validator.MaxEffectiveBalance, validator.EffectiveBalance)
		}

		if validator.ExecutionAddress[19] != 0xaa || validator.WithdrawalCredentials != nil {
			t.Errorf("%d increments: address %x, credentials %x", tc.increments, validator.ExecutionAddress, validator.WithdrawalCredentials)
		}
	}
}
