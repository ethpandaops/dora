package db

import (
	"context"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/jmoiron/sqlx"
)

func GetUpgradoorWindows(ctx context.Context) ([]*dbtypes.UpgradoorWindow, error) {
	windows := []*dbtypes.UpgradoorWindow{}
	err := ReaderDb.SelectContext(ctx, &windows, `SELECT "lease", "host", "validators", "from_slot", "to_slot", "work", "failed" FROM upgradoor_windows`)
	if err != nil {
		return nil, err
	}
	return windows, nil
}

func InsertUpgradoorWindow(ctx context.Context, tx *sqlx.Tx, window *dbtypes.UpgradoorWindow) error {
	_, err := tx.ExecContext(ctx, EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql:  `INSERT INTO upgradoor_windows ("lease", "host", "validators", "from_slot", "to_slot", "work", "failed") VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT ("lease") DO NOTHING`,
		dbtypes.DBEngineSqlite: `INSERT OR IGNORE INTO upgradoor_windows ("lease", "host", "validators", "from_slot", "to_slot", "work", "failed") VALUES ($1, $2, $3, $4, $5, $6, $7)`,
	}), window.Lease, window.Host, window.Validators, window.FromSlot, window.ToSlot, window.Work, window.Failed)
	return err
}
