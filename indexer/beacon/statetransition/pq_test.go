package statetransition

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"

	"github.com/ethpandaops/dora/types"
)

// newPQTestState builds a pq state whose validator i holds the XMSS key {i+1}.
func newPQTestState(epoch phase0.Epoch, validatorCount int) *stateAccessor {
	specs := testSpecs()
	specs.PreregistrationsLimit = 16
	specs.PreregistrationExpiryEpochs = 4

	s := newTestState(specs, epoch, validatorCount)
	s.Version = spec.DataVersionPQ
	s.LatestExecutionPayloadBid = &all.ExecutionPayloadBid{Version: spec.DataVersionPQ}

	for i, validator := range s.Validators {
		validator.Version = spec.DataVersionPQ
		validator.PublicKey = all.PubKey{byte(i + 1)}
	}

	return s
}

func xmssTestKey(id byte) pq.XMSSPubKey {
	return pq.XMSSPubKey{id}
}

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

func TestPQDepositRequestHonoursPreregistration(t *testing.T) {
	s := newPQTestState(10, 2)
	key := xmssTestKey(9)
	credentials := append([]byte{0x01}, make([]byte, 31)...)
	vrfRoot := phase0.Root{0x11}

	processValidatorPreregistrationRequest(s, &pq.ValidatorPreregistrationRequest{
		PublicKey: key, WithdrawalCredentials: credentials, VRFRoot: vrfRoot,
	})

	if len(s.ValidatorPreregistrations) != 1 || s.ValidatorPreregistrations[0].ExpiryEpoch != 14 {
		t.Fatalf("preregistrations = %+v", s.ValidatorPreregistrations)
	}

	// a key that is already a validator cannot preregister
	processValidatorPreregistrationRequest(s, &pq.ValidatorPreregistrationRequest{PublicKey: xmssTestKey(1)})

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

func TestPQVoluntaryExitRequest(t *testing.T) {
	s := newPQTestState(10, 2)
	s.specs.ShardCommitteePeriod = 256

	// too young to exit
	processVoluntaryExitRequest(s, &pq.VoluntaryExitRequest{PublicKey: xmssTestKey(1)})

	if s.Validators[0].ExitEpoch != FarFutureEpoch {
		t.Fatal("a validator exited before the shard committee period")
	}

	s.specs.ShardCommitteePeriod = 0

	processVoluntaryExitRequest(s, &pq.VoluntaryExitRequest{PublicKey: xmssTestKey(5)})
	processVoluntaryExitRequest(s, &pq.VoluntaryExitRequest{PublicKey: xmssTestKey(1)})

	if s.Validators[0].ExitEpoch == FarFutureEpoch || s.Validators[1].ExitEpoch != FarFutureEpoch {
		t.Errorf("exit epochs = %d, %d", s.Validators[0].ExitEpoch, s.Validators[1].ExitEpoch)
	}
}
