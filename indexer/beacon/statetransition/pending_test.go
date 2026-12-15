package statetransition

import (
	"encoding/hex"
	"testing"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
)

func TestPQPendingDepositCreatesValidatorWithoutSignature(t *testing.T) {
	s := newPQTestState(10, 2)
	pubkeyIndex := map[phase0.BLSPubKey]phase0.ValidatorIndex{}

	for i, validator := range s.Validators {
		pubkeyIndex[validatorKey(validator)] = phase0.ValidatorIndex(i)
	}

	vrfRoot := pq.VRFRoot{0xaa, 0xbb}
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
	if types.ValidatorKey(created) != types.PubKey(deposit.Pubkey) || created.VRFRoot != vrfRoot || created.Version != spec.DataVersionPQ {
		t.Errorf("created validator = %+v", created)
	}

	// a second deposit for the same key is a top-up
	applyPendingDeposit(s, deposit, pubkeyIndex, [32]byte{})

	if len(s.Validators) != 3 || s.Balances[2] != 64*gwei {
		t.Errorf("after top-up: %d validators, balance %d", len(s.Validators), s.Balances[2])
	}
}

func TestPQPreregistrationExpiry(t *testing.T) {
	s := newPQTestState(10, 1)
	s.ValidatorPreregistrations = []*pq.ValidatorPreregistration{
		{PublicKey: xmssTestKey(7), ExpiryEpoch: 10},
		{PublicKey: xmssTestKey(8), ExpiryEpoch: 11},
	}
	s.BuilderPreregistrations = []*pq.BuilderPreregistration{{PublicKey: xmssTestKey(9), ExpiryEpoch: 9}}
	s.LatestExecutionPayloadBid.Slot = phase0.Slot(10 * s.specs.SlotsPerEpoch)

	processPreregistrationExpiry(s)

	if len(s.ValidatorPreregistrations) != 1 || s.ValidatorPreregistrations[0].PublicKey != xmssTestKey(8) || len(s.BuilderPreregistrations) != 0 {
		t.Errorf("after expiry: %+v, %+v", s.ValidatorPreregistrations, s.BuilderPreregistrations)
	}
}

func TestPQLegacyDepositCreatesExitedValidator(t *testing.T) {
	s := newPQTestState(10, 1)
	s.specs.MaxPendingDepositsPerEpoch = 16
	s.FinalizedCheckpoint = &phase0.Checkpoint{Epoch: 9}

	legacy := phase0.BLSPubKey{0x8f, 0x01}
	s.PendingDeposits = []*electra.PendingDeposit{{
		Pubkey:                legacy,
		WithdrawalCredentials: append([]byte{0x01}, make([]byte, 31)...),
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
	if validatorKey(created) != ComputeValidatorDepositPubkey(legacy, created.WithdrawalCredentials) || isLegacyPubkey(validatorKey(created)) {
		t.Errorf("created key = %x", validatorKey(created))
	}

	if created.ExitEpoch != 10 || created.WithdrawableEpoch != 10+phase0.Epoch(s.specs.MinValidatorWithdrawbilityDelay) {
		t.Errorf("exit %d, withdrawable %d", created.ExitEpoch, created.WithdrawableEpoch)
	}

}

func TestPQLegacyDepositConsumesChurn(t *testing.T) {
	s := newPQTestState(10, 1)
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

func TestPQDepositWithBLSCredentialsCreatesNoValidator(t *testing.T) {
	s := newPQTestState(10, 1)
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

func TestPQLegacyKeyDerivation(t *testing.T) {
	legacy := phase0.BLSPubKey{0x8f, 0x01}

	// SHAKE256 of the key followed by the domain byte, 40 bytes of output
	wantKey := "56d686b5ca3fc201bc1918bc6b46b30886b573f6292122e428ccae7cb0471a49facd691e248eed91"
	wantRoot := "58a63ef8918bbd3d788e14c69f0e7eb96893c9c3f935af87604e33c7665de044286a7358c7b298e0"
	// SHAKE256 of the key, the withdrawal credentials and the domain byte
	wantDepositKey := "91b52ea07ea3410825d43be17f7429bb3c906a6cd20858aaa48fc9a04a210f3f9193150615587dc3"

	key := xmssKey(ComputeDepositPubkey(legacy))
	if got := hex.EncodeToString(key[:]); got != wantKey {
		t.Errorf("legacy xmss key = %s, want %s", got, wantKey)
	}

	depositKey := xmssKey(ComputeValidatorDepositPubkey(legacy, append([]byte{0x01}, make([]byte, 31)...)))
	if got := hex.EncodeToString(depositKey[:]); got != wantDepositKey {
		t.Errorf("legacy validator deposit key = %s, want %s", got, wantDepositKey)
	}

	root := ComputeDepositVRFRoot(&electra.PendingDeposit{Pubkey: legacy})
	if got := hex.EncodeToString(root[:]); got != wantRoot {
		t.Errorf("legacy vrf root = %s, want %s", got, wantRoot)
	}
}
