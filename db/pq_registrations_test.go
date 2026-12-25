package db

import (
	"context"
	"testing"

	"github.com/jmoiron/sqlx"

	"github.com/ethpandaops/dora/dbtypes"
)

func TestPQRegistrationsRoundTrip(t *testing.T) {
	newTestDB(t)
	ctx := context.Background()

	ownerIndex := uint64(4204)
	zeroIndex := uint64(0)
	fee := uint64(500000000000000)
	txHash := append([]byte{0xaa}, make([]byte, 31)...)
	sourceAddress := append([]byte{0x11}, make([]byte, 19)...)

	registrations := []*dbtypes.PQRegistration{
		{SlotNumber: 10, SlotRoot: make([]byte, 32), SlotIndex: 0, SourceAddress: sourceAddress, PublicKey: make([]byte, 48), OwnerIndex: &ownerIndex, PQData: make([]byte, 80), BlockNumber: 9, Result: dbtypes.PQRegistrationResultRegistered},
		{SlotNumber: 10, SlotRoot: make([]byte, 32), SlotIndex: 1, SourceAddress: make([]byte, 20), PublicKey: make([]byte, 48), OwnerIndex: &zeroIndex, TargetIndex: &ownerIndex, PQData: make([]byte, 80), BlockNumber: 9, Result: dbtypes.PQRegistrationResultExited, SweepThreshold: 2048},
		{SlotNumber: 10, SlotRoot: make([]byte, 32), SlotIndex: 0, Builder: true, SourceAddress: make([]byte, 20), PublicKey: make([]byte, 48), PQData: make([]byte, 40), BlockNumber: 9, Result: dbtypes.PQRegistrationResultRegistered},
	}
	registrationTxs := []*dbtypes.PQRegistrationTx{
		{BlockNumber: 5, BlockIndex: 0, BlockTime: 1000, BlockRoot: make([]byte, 32), SourceAddress: sourceAddress, PublicKey: make([]byte, 48), OwnerIndex: &ownerIndex, PQData: make([]byte, 80), Fee: &fee, TxHash: txHash, TxSender: sourceAddress, TxTarget: make([]byte, 20), DequeueBlock: 9},
	}

	err := RunDBTransaction(func(tx *sqlx.Tx) error {
		if err := InsertPQRegistrations(ctx, tx, registrations); err != nil {
			return err
		}
		if err := InsertPQRegistrationTxs(ctx, tx, registrationTxs); err != nil {
			return err
		}
		return UpdatePQRegistrationTxHash(ctx, tx, make([]byte, 32), false, 0, txHash)
	})
	if err != nil {
		t.Fatalf("insert pq registrations: %v", err)
	}

	rows, total, err := GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{WithOrphaned: 1})
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("validator registrations: got %d/%d rows (err %v), want 2", len(rows), total, err)
	}

	rows, total, _ = GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{
		SourceAddress: sourceAddress,
		MinIndex:      4000,
		Results:       []uint8{dbtypes.PQRegistrationResultRegistered},
		WithOrphaned:  0,
	})
	if total != 1 || len(rows) != 1 || string(rows[0].TxHash) != string(txHash) {
		t.Fatalf("filtered validator registrations: got %d/%d rows, want the matched registration", len(rows), total)
	}

	rows, total, _ = GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{OwnerIndex: &zeroIndex, WithOrphaned: 1})
	if total != 1 || len(rows) != 1 || rows[0].SlotIndex != 1 || rows[0].SweepThreshold != 2048 {
		t.Fatalf("registrations of owner 0: got %d/%d rows, want the second registration", len(rows), total)
	}

	rows, total, _ = GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{TargetIndex: &ownerIndex, WithOrphaned: 1})
	if total != 1 || len(rows) != 1 || rows[0].TargetIndex == nil || *rows[0].TargetIndex != ownerIndex {
		t.Fatalf("registrations by target: got %d/%d rows, want the consolidation", len(rows), total)
	}

	rows, total, _ = GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{Builder: true, WithOrphaned: 1})
	if total != 1 || len(rows) != 1 || len(rows[0].PQData) != 40 {
		t.Fatalf("builder registrations: got %d/%d rows, want 1", len(rows), total)
	}

	txs, total, _ := GetPQRegistrationTxsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationTxFilter{WithOrphaned: 1})
	if total != 1 || len(txs) != 1 || txs[0].Fee == nil || *txs[0].Fee != fee {
		t.Fatalf("registration txs: got %d/%d rows, want 1 with fee", len(txs), total)
	}

	// a replay without the registration state keeps the precise result and the tx hash
	registrations[0].Result = dbtypes.PQRegistrationResultAccepted
	registrations[1].Result = dbtypes.PQRegistrationResultInvalidTarget
	if err := RunDBTransaction(func(tx *sqlx.Tx) error {
		return InsertPQRegistrations(ctx, tx, registrations[:2])
	}); err != nil {
		t.Fatalf("reinsert pq registrations: %v", err)
	}

	rows, _, _ = GetPQRegistrationsFiltered(ctx, 0, 10, []uint64{0}, &dbtypes.PQRegistrationFilter{WithOrphaned: 1})
	for _, row := range rows {
		want := dbtypes.PQRegistrationResultRegistered
		if row.SlotIndex == 1 {
			want = dbtypes.PQRegistrationResultInvalidTarget
		}
		if row.Result != want || (row.SlotIndex == 0 && string(row.TxHash) != string(txHash)) {
			t.Fatalf("reinserted registration %d: result %d, tx hash %x", row.SlotIndex, row.Result, row.TxHash)
		}
	}

	if matched := GetPQRegistrationsByTxHashes(ctx, [][]byte{txHash}); len(matched) != 1 {
		t.Fatalf("registrations by tx hash: got %d, want 1", len(matched))
	}
	if dequeued := GetPQRegistrationTxsByDequeueRange(ctx, false, 9, 9); len(dequeued) != 1 {
		t.Fatalf("registration txs by dequeue block: got %d, want 1", len(dequeued))
	}
}
