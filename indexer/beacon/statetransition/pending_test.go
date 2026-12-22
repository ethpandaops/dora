package statetransition

import (
	"encoding/hex"
	"testing"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestIzarPendingDepositCreatesValidatorWithoutSignature(t *testing.T) {
	s := newIzarTestState(10, 2)
	pubkeyIndex := map[phase0.BLSPubKey]phase0.ValidatorIndex{}

	for i, validator := range s.Validators {
		pubkeyIndex[validatorKey(validator)] = phase0.ValidatorIndex(i)
	}

	vrfRoot := izar.VRFRoot{0xaa, 0xbb}
	deposit := &electra.PendingDeposit{
		Pubkey:                xmssTestKey(9).DepositPubKey(),
		WithdrawalCredentials: append([]byte{0x01}, make([]byte, 31)...),
		Amount:                32 * gwei,
	}
	copy(deposit.Signature[:], vrfRoot[:])

	applyPendingDeposit(s, deposit, pubkeyIndex, [32]byte{})

	if len(s.Validators) != 3 {
		t.Fatalf("validators = %d, want 3", len(s.Validators))
	}

	created := s.Validators[2]
	if types.ValidatorKey(created) != types.PubKey(deposit.Pubkey) || created.VRFRoot != vrfRoot || created.Version != spec.DataVersionIzar {
		t.Errorf("created validator = %+v", created)
	}

	// a second deposit for the same key is a top-up
	applyPendingDeposit(s, deposit, pubkeyIndex, [32]byte{})

	if len(s.Validators) != 3 || s.Balances[2] != 64*gwei {
		t.Errorf("after top-up: %d validators, balance %d", len(s.Validators), s.Balances[2])
	}
}

func TestIzarPreregistrationExpiry(t *testing.T) {
	s := newIzarTestState(10, 1)
	s.ValidatorPreregistrations = []*izar.ValidatorPreregistration{
		{PublicKey: xmssTestKey(7), ExpiryEpoch: 10},
		{PublicKey: xmssTestKey(8), ExpiryEpoch: 11},
	}
	s.BuilderPreregistrations = []*izar.BuilderPreregistration{{PublicKey: xmssTestKey(9), ExpiryEpoch: 9}}
	s.LatestExecutionPayloadBid.Slot = phase0.Slot(10 * s.specs.SlotsPerEpoch)

	processPreregistrationExpiry(s)

	if len(s.ValidatorPreregistrations) != 1 || s.ValidatorPreregistrations[0].PublicKey != xmssTestKey(8) || len(s.BuilderPreregistrations) != 0 {
		t.Errorf("after expiry: %+v, %+v", s.ValidatorPreregistrations, s.BuilderPreregistrations)
	}
}

func TestIzarLegacyDepositCreatesExitedValidator(t *testing.T) {
	s := newIzarTestState(10, 1)
	s.specs.MaxPendingDepositsPerEpoch = 16
	s.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 9}

	legacy := phase0.BLSPubKey{0x8f, 0x01}
	credentials := append([]byte{0x01}, make([]byte, 31)...)
	s.PendingDeposits = []*electra.PendingDeposit{{
		Pubkey:                legacy,
		WithdrawalCredentials: credentials,
		Amount:                32 * gwei,
		Slot:                  1,
	}}

	if err := processPendingDeposits(s); err != nil {
		t.Fatalf("process_pending_deposits: %v", err)
	}

	if len(s.Validators) != 2 || len(s.PendingDeposits) != 0 {
		t.Fatalf("%d validators, %d pending deposits", len(s.Validators), len(s.PendingDeposits))
	}

	created := s.Validators[1]
	if validatorKey(created) != ComputeDepositPubkey(legacy, credentials) || isLegacyPubkey(validatorKey(created)) {
		t.Errorf("created key = %x", validatorKey(created))
	}

	if created.ExitEpoch != 10 || created.WithdrawableEpoch != 10+phase0.Epoch(s.specs.MinValidatorWithdrawbilityDelay) {
		t.Errorf("exit %d, withdrawable %d", created.ExitEpoch, created.WithdrawableEpoch)
	}

}

func TestIzarLegacyDepositConsumesChurn(t *testing.T) {
	s := newIzarTestState(10, 1)
	s.specs.MaxPendingDepositsPerEpoch = 16
	s.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 9}

	s.PendingDeposits = []*electra.PendingDeposit{{
		Pubkey:                phase0.BLSPubKey{0x8f, 0x01},
		WithdrawalCredentials: append([]byte{0x01}, make([]byte, 31)...),
		Amount:                1 << 50,
		Slot:                  1,
	}}

	if err := processPendingDeposits(s); err != nil {
		t.Fatalf("process_pending_deposits: %v", err)
	}

	// larger than the churn: stays queued while the churn accumulates
	if len(s.Validators) != 1 || len(s.PendingDeposits) != 1 || s.DepositBalanceToConsume == 0 {
		t.Errorf("%d validators, %d pending deposits, %d to consume", len(s.Validators), len(s.PendingDeposits), s.DepositBalanceToConsume)
	}
}

func TestIzarDepositWithBLSCredentialsCreatesNoValidator(t *testing.T) {
	s := newIzarTestState(10, 1)
	pubkeyIndex := map[phase0.BLSPubKey]phase0.ValidatorIndex{validatorKey(s.Validators[0]): 0}

	deposit := &electra.PendingDeposit{
		Pubkey:                xmssTestKey(9).DepositPubKey(),
		WithdrawalCredentials: make([]byte, 32),
		Amount:                32 * gwei,
	}

	applyPendingDeposit(s, deposit, pubkeyIndex, [32]byte{})

	if len(s.Validators) != 1 {
		t.Fatalf("validators = %d, want 1", len(s.Validators))
	}

	// a top-up of an existing validator is still applied
	deposit.Pubkey = validatorKey(s.Validators[0])
	balance := s.Balances[0]

	applyPendingDeposit(s, deposit, pubkeyIndex, [32]byte{})

	if s.Balances[0] != balance+32*gwei {
		t.Errorf("balance = %d, want %d", s.Balances[0], balance+32*gwei)
	}
}

func TestIzarLegacyKeyDerivation(t *testing.T) {
	legacy := phase0.BLSPubKey{0x8f, 0x01}
	credentials := append([]byte{0x01}, make([]byte, 31)...)

	// keccak256 of the key (and credentials) followed by the domain byte, padded to 40 bytes
	wantKey := "932f6d5d71fd2023456f63547110d29722cf2fa1331dd7fe92ffb137cd1cd3f90000000000000000"
	wantRoot := "b2c41d46f12e66bcaa52d3f08304ff553beadbf6225d1500f15a38d582772c240000000000000000"
	wantDepositKey := "fda90354ae52e8b7de412c728b572b8b1cf56e61b2931e5558dd49749774f0020000000000000000"

	key := ComputeLegacyXMSSPubkey(legacy)
	if got := hex.EncodeToString(key[:]); got != wantKey {
		t.Errorf("legacy xmss key = %s, want %s", got, wantKey)
	}

	root := ComputeDepositVRFRoot(&electra.PendingDeposit{Pubkey: legacy})
	if got := hex.EncodeToString(root[:]); got != wantRoot {
		t.Errorf("legacy vrf root = %s, want %s", got, wantRoot)
	}

	depositKey := xmssKey(ComputeDepositPubkey(legacy, credentials))
	if got := hex.EncodeToString(depositKey[:]); got != wantDepositKey {
		t.Errorf("legacy deposit key = %s, want %s", got, wantDepositKey)
	}
}
