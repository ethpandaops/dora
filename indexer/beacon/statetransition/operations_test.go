package statetransition

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
)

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
