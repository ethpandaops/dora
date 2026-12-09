package db

import (
	"context"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/dbtypes"
)

// The slot metadata columns are only known to the live indexer; a writer that
// cannot know them (the synchronizer) must not overwrite them.
func TestInsertSlotKeepsUnknownMetadata(t *testing.T) {
	newTestDB(t)
	ctx := context.Background()
	root := []byte{0xaa, 0xbb}

	insert := func(slot *dbtypes.Slot) {
		t.Helper()
		require.NoError(t, RunDBTransaction(func(tx *sqlx.Tx) error {
			return InsertSlot(ctx, tx, slot)
		}))
	}
	read := func() *dbtypes.Slot {
		t.Helper()
		row := &dbtypes.Slot{}
		require.NoError(t, ReaderDb.GetContext(ctx, row, `SELECT slot, root, status, proof_count FROM slots WHERE root = $1`, root))
		return row
	}

	// a first write of unknown values starts at zero
	insert(&dbtypes.Slot{Slot: 7, Root: root, Status: dbtypes.Canonical, ProofCount: dbtypes.MetadataUnknown})
	row := read()
	require.Equal(t, int16(0), row.ProofCount)

	// the live indexer writes the proof count
	insert(&dbtypes.Slot{Slot: 7, Root: root, Status: dbtypes.Canonical, ProofCount: 2})
	row = read()
	require.Equal(t, int16(2), row.ProofCount)

	// a resync keeps it while updating the rest of the row
	insert(&dbtypes.Slot{Slot: 7, Root: root, Status: dbtypes.Orphaned, ProofCount: dbtypes.MetadataUnknown})
	row = read()
	require.Equal(t, dbtypes.Orphaned, row.Status)
	require.Equal(t, int16(2), row.ProofCount)
}
