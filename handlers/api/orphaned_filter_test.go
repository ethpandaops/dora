package api

import (
	"context"
	"testing"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestOrphanedFilterFinalizedSlot(t *testing.T) {
	// finalized epoch 3 (slot 96), fork 1 is canonical
	setupSlotsPaginationService(t)
	ctx := context.Background()

	insert := func(slot uint64, orphaned bool, forkID uint64) {
		root := []byte{byte(slot)}
		require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
			if err := db.InsertSlashings(ctx, tx, []*dbtypes.Slashing{{SlotNumber: slot, SlotRoot: root, Orphaned: orphaned, ForkId: forkID, ValidatorIndex: slot, Reason: dbtypes.AttesterSlashing}}); err != nil {
				return err
			}
			if err := db.InsertVoluntaryExits(ctx, tx, []*dbtypes.VoluntaryExit{{SlotNumber: slot, SlotRoot: root, Orphaned: orphaned, ForkId: forkID, ValidatorIndex: slot}}); err != nil {
				return err
			}
			return db.InsertWithdrawals(ctx, tx, []*dbtypes.Withdrawal{{BlockUid: slot << 16, Orphaned: orphaned, ForkId: forkID, Validator: slot, Amount: 1}})
		}))
	}

	// each query returns the slots of the first page (size 3) and the total
	queries := map[string]func(withOrphaned uint8) ([]uint64, uint64){
		"slashings": func(withOrphaned uint8) (slots []uint64, total uint64) {
			rows, total := services.GlobalBeaconService.GetSlashingsByFilter(ctx, &dbtypes.SlashingFilter{WithOrphaned: withOrphaned}, 0, 3)
			for _, row := range rows {
				slots = append(slots, row.SlotNumber)
			}
			return slots, total
		},
		"voluntary exits": func(withOrphaned uint8) (slots []uint64, total uint64) {
			rows, total := services.GlobalBeaconService.GetVoluntaryExitsByFilter(ctx, &dbtypes.VoluntaryExitFilter{WithOrphaned: withOrphaned}, 0, 3)
			for _, row := range rows {
				slots = append(slots, row.SlotNumber)
			}
			return slots, total
		},
		"withdrawals": func(withOrphaned uint8) (slots []uint64, total uint64) {
			rows, total := services.GlobalBeaconService.GetWithdrawalsByFilter(ctx, &dbtypes.WithdrawalFilter{WithOrphaned: withOrphaned}, 0, 3)
			for _, row := range rows {
				slots = append(slots, row.BlockUid>>16)
			}
			return slots, total
		},
	}

	// finalized rows: three canonical and an older orphaned one
	insert(65, true, 7)
	insert(70, false, 1)
	insert(71, false, 1)
	insert(72, false, 1)

	for name, query := range queries {
		slots, total := query(0)
		require.Equal(t, []uint64{72, 71, 70}, slots, "%s: hide orphaned", name)
		require.EqualValues(t, 3, total, "%s: hide orphaned total", name)

		slots, total = query(2)
		require.Equal(t, []uint64{65}, slots, "%s: orphaned only", name)
		require.EqualValues(t, 1, total, "%s: orphaned only total", name)
	}

	// pruned but not yet finalized: stored as orphaned, although on the canonical fork
	insert(96, true, 1)

	// voluntary exits are left out here, their fork id is not stored in the db
	delete(queries, "voluntary exits")
	for name, query := range queries {
		slots, _ := query(0)
		require.Equal(t, []uint64{96, 72, 71}, slots, "%s: hide orphaned", name)

		slots, _ = query(2)
		require.Equal(t, []uint64{65}, slots, "%s: orphaned only", name)
	}
}
