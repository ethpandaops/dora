package statetransition

import (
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

	vrfRoot := phase0.Root{0xaa, 0xbb}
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
