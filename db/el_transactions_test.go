package db

import (
	"context"
	"math"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/ethpandaops/dora/dbtypes"
)

// A nonce uses the whole unsigned 64-bit range - the single-use form of an EIP-8250
// keyed nonce is the maximum - and has to survive a column that holds signed integers.
func TestElTransactionNonceRoundTripsTheFullRange(t *testing.T) {
	newTestDB(t)

	nonces := []uint64{0, 7, math.MaxInt64, math.MaxInt64 + 1, math.MaxUint64}
	txs := make([]*dbtypes.ElTransaction, 0, len(nonces))

	for i, nonce := range nonces {
		txs = append(txs, &dbtypes.ElTransaction{
			TxUid:     1<<16 | uint64(i),
			BlockUid:  1,
			TxHash:    []byte{byte(i)},
			Nonce:     dbtypes.ElNonce(nonce),
			AmountRaw: []byte{},
		})
	}

	if err := RunDBTransaction(func(tx *sqlx.Tx) error {
		return InsertElTransactions(context.Background(), tx, txs)
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}

	stored, err := GetElTransactionsByBlockUid(context.Background(), 1)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	if len(stored) != len(nonces) {
		t.Fatalf("read %d transactions, want %d", len(stored), len(nonces))
	}

	for _, tx := range stored {
		want := nonces[tx.TxUid&0xffff]
		if uint64(tx.Nonce) != want {
			t.Errorf("nonce %d read back as %d", want, uint64(tx.Nonce))
		}
	}
}
