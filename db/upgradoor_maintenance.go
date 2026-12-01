package db

import (
	"context"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/jmoiron/sqlx"
)

func GetUpgradoorWindows(ctx context.Context, minSlot uint64, maxSlot uint64, validator *uint64) ([]*dbtypes.UpgradoorWindow, error) {
	query := `SELECT "lease", "val_start", "val_end", "host", "from_slot", "to_slot", "work", "failed" FROM upgradoor_windows WHERE "to_slot" >= $1 AND "from_slot" <= $2`
	args := []any{minSlot, maxSlot}

	if validator != nil {
		query += ` AND "val_start" <= $3 AND "val_end" > $4`
		args = append(args, *validator, *validator)
	}

	windows := []*dbtypes.UpgradoorWindow{}
	if err := ReaderDb.SelectContext(ctx, &windows, query, args...); err != nil {
		return nil, err
	}

	return windows, nil
}

func InsertUpgradoorWindow(ctx context.Context, tx *sqlx.Tx, window *dbtypes.UpgradoorWindow) error {
	_, err := tx.ExecContext(ctx, EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql:  `INSERT INTO upgradoor_windows ("lease", "val_start", "val_end", "host", "from_slot", "to_slot", "work", "failed") VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT ("lease", "val_start") DO NOTHING`,
		dbtypes.DBEngineSqlite: `INSERT OR IGNORE INTO upgradoor_windows ("lease", "val_start", "val_end", "host", "from_slot", "to_slot", "work", "failed") VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
	}), window.Lease, window.ValStart, window.ValEnd, window.Host, window.FromSlot, window.ToSlot, window.Work, window.Failed)
	return err
}
