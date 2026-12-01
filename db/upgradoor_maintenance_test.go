package db

import (
	"context"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/dbtypes"
)

func TestUpgradoorWindows(t *testing.T) {
	newTestDB(t)

	ctx := context.Background()
	insert := func(w *dbtypes.UpgradoorWindow) {
		require.NoError(t, RunDBTransaction(func(tx *sqlx.Tx) error {
			return InsertUpgradoorWindow(ctx, tx, w)
		}))
	}

	first := &dbtypes.UpgradoorWindow{Lease: "a", ValStart: 0, ValEnd: 100, Host: "prysm-geth-1", FromSlot: 10, ToSlot: 20, Work: "image"}
	insert(first)
	insert(&dbtypes.UpgradoorWindow{Lease: "a", ValStart: 0, ValEnd: 999, Host: "other", FromSlot: 11, ToSlot: 99, Work: "reboot", Failed: true})
	insert(&dbtypes.UpgradoorWindow{Lease: "a", ValStart: 500, ValEnd: 600, Host: "prysm-geth-1", FromSlot: 10, ToSlot: 20, Work: "image"})
	insert(&dbtypes.UpgradoorWindow{Lease: "b", ValStart: 100, ValEnd: 200, Host: "teku-besu-1", FromSlot: 30, ToSlot: 40, Work: "reboot", Failed: true})

	leases := func(minSlot, maxSlot uint64, validator *uint64) []string {
		windows, err := GetUpgradoorWindows(ctx, minSlot, maxSlot, validator)
		require.NoError(t, err)

		out := []string{}
		for _, w := range windows {
			out = append(out, w.Lease)
		}

		return out
	}

	require.ElementsMatch(t, []string{"a", "a", "b"}, leases(0, 100, nil))
	require.ElementsMatch(t, []string{"a", "a"}, leases(20, 29, nil))
	require.ElementsMatch(t, []string{"b"}, leases(21, 30, nil))
	require.Empty(t, leases(21, 29, nil))
	require.Empty(t, leases(41, 100, nil))

	validator := uint64(550)
	require.ElementsMatch(t, []string{"a"}, leases(0, 100, &validator))

	validator = 100
	require.ElementsMatch(t, []string{"b"}, leases(0, 100, &validator))

	validator = 50
	windows, err := GetUpgradoorWindows(ctx, 0, 100, &validator)
	require.NoError(t, err)
	require.Equal(t, []*dbtypes.UpgradoorWindow{first}, windows)
}
