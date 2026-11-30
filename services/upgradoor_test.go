package services

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/types"
)

func TestUpgradoorMaintenanceWindows(t *testing.T) {
	db.MustInitDB(&types.DatabaseConfig{
		Engine: "sqlite",
		Sqlite: &types.SqliteDatabaseConfig{File: filepath.Join(t.TempDir(), "test.sqlite")},
	})
	t.Cleanup(db.MustCloseDB)
	require.NoError(t, db.ApplyEmbeddedDbSchema(-2))

	ctx := context.Background()
	slot := func(s uint64) *uint64 { return &s }
	validators := []upgradoorRange{{Start: 100, End: 200}, {Start: 500, End: 600}}
	finished := upgradoorWindow{Lease: "done", Host: "prysm-geth-1", Validators: validators, FromSlot: slot(10), ToSlot: slot(20), Work: "image"}
	open := upgradoorWindow{Lease: "open", Host: "prysm-geth-1", Validators: validators, FromSlot: slot(50), ToSlot: slot(55), Open: true, Work: "reboot"}

	marked := func(u *UpgradoorMaintenance, s uint64, proposer uint64) bool {
		_, title, _ := u.Windows(ctx, s, s, nil).Marker(s, proposer)
		_, filtered, _ := u.Windows(ctx, s, s, &proposer).Marker(s, proposer)
		require.Equal(t, title, filtered)

		return title != ""
	}

	u := NewUpgradoorMaintenance(ctx)
	require.Nil(t, u.Windows(ctx, 0, 100, nil))

	u.url = "https://upgradoor.example"
	u.refreshInterval = time.Minute
	u.apply([]upgradoorWindow{finished, open})
	require.Len(t, u.pending, 1)
	require.True(t, marked(u, 15, 150))
	require.True(t, marked(u, 15, 550))
	require.False(t, marked(u, 15, 250))
	require.False(t, marked(u, 9, 150))
	require.False(t, marked(u, 21, 150))
	require.True(t, marked(u, 60, 150))

	u.refreshed = time.Now().Add(-upgradoorStaleRefreshes*u.refreshInterval - time.Second)
	require.True(t, marked(u, 55, 150))
	require.False(t, marked(u, 60, 150))

	u.refreshed = time.Now()
	require.True(t, marked(u, 60, 150))

	link, title, icon := u.Windows(ctx, 0, 100, nil).Marker(15, 150)
	require.Equal(t, "https://upgradoor.example/#lease/done", link)
	require.Contains(t, title, "a container upgrade on prysm-geth-1")
	require.Equal(t, "fa-code-merge", icon)

	changed := finished
	changed.Validators = []upgradoorRange{{Start: 300, End: 400}}
	u.apply([]upgradoorWindow{changed})
	require.Empty(t, u.pending)
	require.True(t, marked(u, 15, 150))
	require.False(t, marked(u, 15, 350))
	require.False(t, marked(u, 60, 150))

	restarted := NewUpgradoorMaintenance(ctx)
	restarted.url = u.url
	restarted.refreshInterval = u.refreshInterval
	restarted.apply(nil)
	require.True(t, marked(restarted, 15, 150))
	require.False(t, marked(restarted, 60, 150))
}
