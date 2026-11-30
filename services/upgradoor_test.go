package services

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/types"
)

func TestUpgradoorMaintenanceKeepsFinishedWindows(t *testing.T) {
	db.MustInitDB(&types.DatabaseConfig{
		Engine: "sqlite",
		Sqlite: &types.SqliteDatabaseConfig{File: filepath.Join(t.TempDir(), "test.sqlite")},
	})
	t.Cleanup(db.MustCloseDB)
	require.NoError(t, db.ApplyEmbeddedDbSchema(-2))

	slot := func(s uint64) *uint64 { return &s }
	validators := []upgradoorRange{{Start: 100, End: 200}}
	finished := upgradoorWindow{Lease: "done", Host: "prysm-geth-1", Validators: validators, FromSlot: slot(10), ToSlot: slot(20), Work: "image"}
	open := upgradoorWindow{Lease: "open", Host: "prysm-geth-1", Validators: validators, FromSlot: slot(50), Open: true, Work: "reboot"}

	u := NewUpgradoorMaintenance(context.Background())
	u.loadStored()
	u.windows = u.merge([]upgradoorWindow{finished, open})
	require.NotNil(t, u.Lookup(15, 150))
	require.NotNil(t, u.Lookup(60, 150))

	u.windows = u.merge(nil)
	require.NotNil(t, u.Lookup(15, 150))
	require.Nil(t, u.Lookup(60, 150))

	changed := finished
	changed.Validators = []upgradoorRange{{Start: 300, End: 400}}
	u.windows = u.merge([]upgradoorWindow{changed})
	require.Len(t, u.windows, 1)
	require.NotNil(t, u.Lookup(15, 150))
	require.Nil(t, u.Lookup(15, 350))

	restarted := NewUpgradoorMaintenance(context.Background())
	restarted.loadStored()

	w := restarted.Lookup(15, 150)
	require.NotNil(t, w)
	require.Equal(t, "done", w.Lease)
	require.Equal(t, "image", w.Work)
	require.Nil(t, restarted.Lookup(60, 150))
}
