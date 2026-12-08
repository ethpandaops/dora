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

func TestBuilderPubkeyFilterWithZeroPrefixedKeys(t *testing.T) {
	newTestDB(t)

	key := func(id byte) []byte {
		return append(make([]byte, 16), bytes.Repeat([]byte{id}, 32)...)
	}

	builders := []*dbtypes.Builder{
		{Pubkey: key(0xaa), BuilderIndex: 0, ExecutionAddress: make([]byte, 20), WithdrawableEpoch: 1 << 62},
		{Pubkey: key(0xbb), BuilderIndex: 1, ExecutionAddress: make([]byte, 20), WithdrawableEpoch: 1 << 62},
	}

	if err := RunDBTransaction(func(tx *sqlx.Tx) error {
		return InsertBuilderBatch(builders, tx)
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	found, err := GetBuildersByFilter(context.Background(), dbtypes.BuilderFilter{PubKey: key(0xbb)[:18]}, 10)
	if err != nil {
		t.Fatalf("filter: %v", err)
	}

	if len(found) != 1 || found[0].BuilderIndex != 1 {
		t.Errorf("filter matched %d builders", len(found))
	}
}
