package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/jmoiron/sqlx"
)

const pqRegistrationTxFields = "block_number, block_index, block_time, block_root, fork_id, builder, source_address, public_key, owner_index, pq_data, fee, tx_hash, tx_sender, tx_target, dequeue_block, sweep_threshold, target_index"

func InsertPQRegistrationTxs(ctx context.Context, tx *sqlx.Tx, registrationTxs []*dbtypes.PQRegistrationTx) error {
	const fieldCount = 17

	return insertChunks(registrationTxs, fieldCount, func(chunk []*dbtypes.PQRegistrationTx) error {
		var sql strings.Builder
		fmt.Fprint(&sql,
			EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  "INSERT INTO pq_registration_txs ",
				dbtypes.DBEngineSqlite: "INSERT OR REPLACE INTO pq_registration_txs ",
			}),
			"(", pqRegistrationTxFields, ")",
			" VALUES ",
		)

		args := make([]any, 0, len(chunk)*fieldCount)
		for i, registrationTx := range chunk {
			if i > 0 {
				fmt.Fprint(&sql, ", ")
			}
			fmt.Fprint(&sql, "(")
			appendDollarPlaceholders(&sql, len(args)+1, fieldCount, ", ")
			fmt.Fprint(&sql, ")")

			args = append(args,
				registrationTx.BlockNumber,
				registrationTx.BlockIndex,
				registrationTx.BlockTime,
				registrationTx.BlockRoot,
				registrationTx.ForkId,
				registrationTx.Builder,
				registrationTx.SourceAddress,
				registrationTx.PublicKey,
				registrationTx.OwnerIndex,
				registrationTx.PQData,
				registrationTx.Fee,
				registrationTx.TxHash,
				registrationTx.TxSender,
				registrationTx.TxTarget,
				registrationTx.DequeueBlock,
				registrationTx.SweepThreshold,
				registrationTx.TargetIndex,
			)
		}
		fmt.Fprint(&sql, EngineQuery(map[dbtypes.DBEngineType]string{
			dbtypes.DBEnginePgsql:  " ON CONFLICT (block_root, block_index) DO UPDATE SET owner_index = excluded.owner_index, target_index = COALESCE(excluded.target_index, pq_registration_txs.target_index), dequeue_block = excluded.dequeue_block, fork_id = excluded.fork_id",
			dbtypes.DBEngineSqlite: "",
		}))

		_, err := tx.ExecContext(ctx, sql.String(), args...)
		return err
	})
}

func GetPQRegistrationTxsByDequeueRange(ctx context.Context, builder bool, dequeueFirst uint64, dequeueLast uint64) []*dbtypes.PQRegistrationTx {
	registrationTxs := []*dbtypes.PQRegistrationTx{}

	err := ReaderDb.SelectContext(ctx, &registrationTxs, `SELECT `+pqRegistrationTxFields+`
		FROM pq_registration_txs
		WHERE builder = $1 AND dequeue_block >= $2 AND dequeue_block <= $3
		ORDER BY dequeue_block ASC, block_number ASC, block_index ASC
	`, builder, dequeueFirst, dequeueLast)
	if err != nil {
		logger.Errorf("Error while fetching pq registration txs: %v", err)
		return nil
	}

	return registrationTxs
}

func GetPQRegistrationTxsUpToBlock(ctx context.Context, builder bool, maxBlockNumber uint64) []*dbtypes.PQRegistrationTx {
	registrationTxs := []*dbtypes.PQRegistrationTx{}

	err := ReaderDb.SelectContext(ctx, &registrationTxs, `SELECT `+pqRegistrationTxFields+`
		FROM pq_registration_txs
		WHERE builder = $1 AND block_number <= $2
		ORDER BY block_number ASC, block_index ASC
	`, builder, maxBlockNumber)
	if err != nil {
		logger.Errorf("Error while fetching pq registration txs: %v", err)
		return nil
	}

	return registrationTxs
}

func UpdatePQRegistrationTxDequeueBlock(ctx context.Context, tx *sqlx.Tx, blockRoot []byte, blockIndex uint64, dequeueBlock uint64) error {
	_, err := tx.ExecContext(ctx, `UPDATE pq_registration_txs
		SET dequeue_block = $1
		WHERE block_root = $2 AND block_index = $3
	`, dequeueBlock, blockRoot, blockIndex)

	return err
}

func GetPQRegistrationTxsByTxHashes(ctx context.Context, txHashes [][]byte) []*dbtypes.PQRegistrationTx {
	if len(txHashes) == 0 {
		return nil
	}

	var sql strings.Builder
	args := make([]any, len(txHashes))
	for idx, txHash := range txHashes {
		args[idx] = txHash
	}

	fmt.Fprintf(&sql, `SELECT %v
		FROM pq_registration_txs
		WHERE tx_hash IN (`, pqRegistrationTxFields)
	appendDollarPlaceholders(&sql, 1, len(txHashes), ", ")
	fmt.Fprint(&sql, ")")

	registrationTxs := []*dbtypes.PQRegistrationTx{}
	err := ReaderDb.SelectContext(ctx, &registrationTxs, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching pq registration txs: %v", err)
		return nil
	}

	return registrationTxs
}

func GetPQRegistrationTxsFiltered(ctx context.Context, offset uint64, limit uint32, canonicalForkIds []uint64, filter *dbtypes.PQRegistrationTxFilter) ([]*dbtypes.PQRegistrationTx, uint64, error) {
	var sql strings.Builder
	args := []any{filter.Builder}
	fmt.Fprintf(&sql, `
	WITH cte AS (
		SELECT
			%v
		FROM pq_registration_txs
	`, pqRegistrationTxFields)

	if filter.OwnerName != "" && !filter.Builder {
		fmt.Fprint(&sql, `
		LEFT JOIN validator_names AS owner_names ON owner_names."index" = pq_registration_txs.owner_index
		`)
	}

	fmt.Fprint(&sql, " WHERE builder = $1")
	filterOp := "AND"
	if filter.MinBlock > 0 {
		args = append(args, filter.MinBlock)
		fmt.Fprintf(&sql, " %v block_number >= $%v", filterOp, len(args))
	}
	if filter.MaxBlock > 0 {
		args = append(args, filter.MaxBlock)
		fmt.Fprintf(&sql, " %v block_number <= $%v", filterOp, len(args))
	}
	if len(filter.PublicKey) > 0 {
		args = append(args, filter.PublicKey)
		fmt.Fprintf(&sql, " %v public_key = $%v", filterOp, len(args))
	}
	if len(filter.SourceAddress) > 0 {
		args = append(args, filter.SourceAddress)
		fmt.Fprintf(&sql, " %v source_address = $%v", filterOp, len(args))
	}
	if filter.OwnerIndex != nil {
		args = append(args, *filter.OwnerIndex)
		fmt.Fprintf(&sql, " %v owner_index = $%v", filterOp, len(args))
	}
	if filter.TargetIndex != nil {
		args = append(args, *filter.TargetIndex)
		fmt.Fprintf(&sql, " %v target_index = $%v", filterOp, len(args))
	}
	if len(filter.PQData) > 0 {
		args = append(args, filter.PQData)
		fmt.Fprintf(&sql, " %v pq_data = $%v", filterOp, len(args))
	}
	if filter.MinIndex > 0 {
		args = append(args, filter.MinIndex)
		fmt.Fprintf(&sql, " %v owner_index >= $%v", filterOp, len(args))
	}
	if filter.MaxIndex > 0 {
		args = append(args, filter.MaxIndex)
		fmt.Fprintf(&sql, " %v owner_index <= $%v", filterOp, len(args))
	}
	if filter.OwnerName != "" && !filter.Builder {
		var namePredicate string
		namePredicate, args = AppendValidatorNameHistoryFilter(args, "pq_registration_txs.owner_index", "", "pq_registration_txs.block_time",
			"owner_names.name", "%"+filter.OwnerName+"%", false)
		fmt.Fprintf(&sql, " %v %v ", filterOp, namePredicate)
	}

	appendWithOrphanedFilter(&sql, &args, &filterOp, filter.WithOrphaned, canonicalForkIds, "fork_id")

	args = append(args, limit)
	fmt.Fprintf(&sql, `)
	SELECT
		count(*) AS block_number,
		0 AS block_index,
		0 AS block_time,
		null AS block_root,
		0 AS fork_id,
		false AS builder,
		null AS source_address,
		null AS public_key,
		0 AS owner_index,
		null AS pq_data,
		0 AS fee,
		null AS tx_hash,
		null AS tx_sender,
		null AS tx_target,
		0 AS dequeue_block,
		0 AS sweep_threshold,
		0 AS target_index
	FROM cte
	UNION ALL SELECT * FROM (
	SELECT * FROM cte
	ORDER BY block_number DESC, block_index DESC
	LIMIT $%v
	`, len(args))

	if offset > 0 {
		args = append(args, offset)
		fmt.Fprintf(&sql, " OFFSET $%v ", len(args))
	}
	fmt.Fprint(&sql, ") AS t1")

	registrationTxs := []*dbtypes.PQRegistrationTx{}
	err := ReaderDb.SelectContext(ctx, &registrationTxs, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching filtered pq registration txs: %v", err)
		return nil, 0, err
	}

	return registrationTxs[1:], registrationTxs[0].BlockNumber, nil
}
