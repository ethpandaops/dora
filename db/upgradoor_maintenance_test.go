package db

import (
	"context"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/dbtypes"
)

func TestUpgradoorWindowsKeepFirstInsert(t *testing.T) {
	newTestDB(t)

	insert := func(w *dbtypes.UpgradoorWindow) {
		require.NoError(t, RunDBTransaction(func(tx *sqlx.Tx) error {
			return InsertUpgradoorWindow(context.Background(), tx, w)
		}))
	}

	insert(&dbtypes.UpgradoorWindow{Lease: "a", Host: "prysm-geth-1", Validators: `[{"start":0,"end":100}]`, FromSlot: 10, ToSlot: 20, Work: "image"})
	insert(&dbtypes.UpgradoorWindow{Lease: "a", Host: "other", Validators: `[]`, FromSlot: 11, ToSlot: 99, Work: "reboot", Failed: true})
	insert(&dbtypes.UpgradoorWindow{Lease: "b", Host: "teku-besu-1", Validators: `[]`, FromSlot: 30, ToSlot: 40, Work: "reboot", Failed: true})

	windows, err := GetUpgradoorWindows(context.Background())
	require.NoError(t, err)
	require.Len(t, windows, 2)

	byLease := map[string]*dbtypes.UpgradoorWindow{}
	for _, w := range windows {
		byLease[w.Lease] = w
	}

	require.Equal(t, &dbtypes.UpgradoorWindow{Lease: "a", Host: "prysm-geth-1", Validators: `[{"start":0,"end":100}]`, FromSlot: 10, ToSlot: 20, Work: "image"}, byLease["a"])
	require.True(t, byLease["b"].Failed)
}
