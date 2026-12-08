package db

import (
	"bytes"
	"context"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/ethpandaops/dora/dbtypes"
)

func TestValidatorVrfRootRoundTrips(t *testing.T) {
	newTestDB(t)

	vrfRoot := bytes.Repeat([]byte{0xab}, 32)
	validators := []*dbtypes.Validator{
		{ValidatorIndex: 0, Pubkey: bytes.Repeat([]byte{0x01}, 48), WithdrawalCredentials: make([]byte, 32)},
		{ValidatorIndex: 1, Pubkey: bytes.Repeat([]byte{0x02}, 48), WithdrawalCredentials: make([]byte, 32), VrfRoot: vrfRoot},
	}

	if err := RunDBTransaction(func(tx *sqlx.Tx) error {
		return InsertValidatorBatch(context.Background(), tx, validators)
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	if stored := GetValidatorByIndex(context.Background(), 1); stored == nil || !bytes.Equal(stored.VrfRoot, vrfRoot) {
		t.Fatalf("validator 1 = %+v", stored)
	}

	streamed := map[uint64][]byte{}
	if err := StreamValidatorsByIndexes(context.Background(), []uint64{0, 1}, func(validator *dbtypes.Validator) bool {
		streamed[validator.ValidatorIndex] = validator.VrfRoot
		return true
	}); err != nil {
		t.Fatalf("stream: %v", err)
	}

	if len(streamed) != 2 || len(streamed[0]) != 0 || !bytes.Equal(streamed[1], vrfRoot) {
		t.Errorf("streamed = %x", streamed)
	}
}
