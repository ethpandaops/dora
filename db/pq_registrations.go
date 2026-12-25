package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/jmoiron/sqlx"
)

const pqRegistrationFields = "slot_number, slot_root, slot_index, orphaned, fork_id, builder, source_address, public_key, owner_index, pq_data, tx_hash, block_number, result, sweep_threshold, target_index"

func InsertPQRegistrations(ctx context.Context, tx *sqlx.Tx, registrations []*dbtypes.PQRegistration) error {
	const fieldCount = 15

	return insertChunks(registrations, fieldCount, func(chunk []*dbtypes.PQRegistration) error {
		var sql strings.Builder
		fmt.Fprint(&sql,
			"INSERT INTO pq_registrations ",
			"(", pqRegistrationFields, ")",
			" VALUES ",
		)

		args := make([]any, 0, len(chunk)*fieldCount)
		for i, registration := range chunk {
			if i > 0 {
				fmt.Fprint(&sql, ", ")
			}
			fmt.Fprint(&sql, "(")
			appendDollarPlaceholders(&sql, len(args)+1, fieldCount, ", ")
			fmt.Fprint(&sql, ")")

			args = append(args,
				registration.SlotNumber,
				registration.SlotRoot,
				registration.SlotIndex,
				registration.Orphaned,
				registration.ForkId,
				registration.Builder,
				registration.SourceAddress,
				registration.PublicKey,
				registration.OwnerIndex,
				registration.PQData,
				registration.TxHash,
				registration.BlockNumber,
				registration.Result,
				registration.SweepThreshold,
				registration.TargetIndex,
			)
		}
		// a replay without the registration state must not replace a precise result
		fmt.Fprintf(&sql, ` ON CONFLICT (slot_root, builder, slot_index) DO UPDATE SET
			orphaned = excluded.orphaned,
			fork_id = excluded.fork_id,
			owner_index = excluded.owner_index,
			target_index = COALESCE(excluded.target_index, pq_registrations.target_index),
			result = CASE WHEN excluded.result = %[1]d AND pq_registrations.result NOT IN (%[2]d, %[1]d) THEN pq_registrations.result ELSE excluded.result END`,
			dbtypes.PQRegistrationResultAccepted, dbtypes.PQRegistrationResultUnknown)

		_, err := tx.ExecContext(ctx, sql.String(), args...)
		return err
	})
}

func GetPQRegistrationsFiltered(ctx context.Context, offset uint64, limit uint32, canonicalForkIds []uint64, filter *dbtypes.PQRegistrationFilter) ([]*dbtypes.PQRegistration, uint64, error) {
	var sql strings.Builder
	args := []any{filter.Builder}
	fmt.Fprintf(&sql, `
	WITH cte AS (
		SELECT
			%v
		FROM pq_registrations
	`, pqRegistrationFields)

	if filter.OwnerName != "" && !filter.Builder {
		fmt.Fprint(&sql, `
		LEFT JOIN validator_names AS owner_names ON owner_names."index" = pq_registrations.owner_index
		`)
	}

	fmt.Fprint(&sql, " WHERE builder = $1")
	filterOp := "AND"
	if filter.MinSlot > 0 {
		args = append(args, filter.MinSlot)
		fmt.Fprintf(&sql, " %v slot_number >= $%v", filterOp, len(args))
	}
	if filter.MaxSlot > 0 {
		args = append(args, filter.MaxSlot)
		fmt.Fprintf(&sql, " %v slot_number <= $%v", filterOp, len(args))
	}
	if len(filter.PublicKey) > 0 {
		args = append(args, filter.PublicKey)
		fmt.Fprintf(&sql, " %v public_key = $%v", filterOp, len(args))
	}
	if len(filter.SourceAddress) > 0 {
		args = append(args, filter.SourceAddress)
		fmt.Fprintf(&sql, " %v source_address = $%v", filterOp, len(args))
	}
	if filter.MinIndex > 0 {
		args = append(args, filter.MinIndex)
		fmt.Fprintf(&sql, " %v owner_index >= $%v", filterOp, len(args))
	}
	if filter.MaxIndex > 0 {
		args = append(args, filter.MaxIndex)
		fmt.Fprintf(&sql, " %v owner_index <= $%v", filterOp, len(args))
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
	if len(filter.Results) > 0 {
		fmt.Fprintf(&sql, " %v result IN (", filterOp)
		for i, result := range filter.Results {
			if i > 0 {
				fmt.Fprint(&sql, ", ")
			}
			args = append(args, result)
			fmt.Fprintf(&sql, "$%v", len(args))
		}
		fmt.Fprint(&sql, ")")
	}
	if filter.OwnerName != "" && !filter.Builder {
		var namePredicate string
		namePredicate, args = AppendValidatorNameHistoryFilter(args, "pq_registrations.owner_index", "pq_registrations.slot_number", "",
			"owner_names.name", "%"+filter.OwnerName+"%", false)
		fmt.Fprintf(&sql, " %v %v ", filterOp, namePredicate)
	}

	appendWithOrphanedFilter(&sql, &args, &filterOp, filter.WithOrphaned, canonicalForkIds, "fork_id")

	args = append(args, limit)
	fmt.Fprintf(&sql, `)
	SELECT
		count(*) AS slot_number,
		null AS slot_root,
		0 AS slot_index,
		false AS orphaned,
		0 AS fork_id,
		false AS builder,
		null AS source_address,
		null AS public_key,
		0 AS owner_index,
		null AS pq_data,
		null AS tx_hash,
		0 AS block_number,
		0 AS result,
		0 AS sweep_threshold,
		0 AS target_index
	FROM cte
	UNION ALL SELECT * FROM (
	SELECT * FROM cte
	ORDER BY slot_number DESC, slot_index DESC
	LIMIT $%v
	`, len(args))

	if offset > 0 {
		args = append(args, offset)
		fmt.Fprintf(&sql, " OFFSET $%v ", len(args))
	}
	fmt.Fprint(&sql, ") AS t1")

	registrations := []*dbtypes.PQRegistration{}
	err := ReaderDb.SelectContext(ctx, &registrations, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching filtered pq registrations: %v", err)
		return nil, 0, err
	}

	return registrations[1:], registrations[0].SlotNumber, nil
}

func GetPQRegistrationsByElBlockRange(ctx context.Context, builder bool, firstBlock uint64, lastBlock uint64) []*dbtypes.PQRegistration {
	registrations := []*dbtypes.PQRegistration{}

	err := ReaderDb.SelectContext(ctx, &registrations, `
		SELECT `+pqRegistrationFields+`
		FROM pq_registrations
		WHERE builder = $1 AND block_number >= $2 AND block_number <= $3
		ORDER BY block_number ASC, slot_index ASC
	`, builder, firstBlock, lastBlock)
	if err != nil {
		logger.Errorf("Error while fetching pq registrations: %v", err)
		return nil
	}

	return registrations
}

func GetPQRegistrationsByTxHashes(ctx context.Context, txHashes [][]byte) []*dbtypes.PQRegistration {
	if len(txHashes) == 0 {
		return nil
	}

	var sql strings.Builder
	args := make([]any, len(txHashes))
	for idx, txHash := range txHashes {
		args[idx] = txHash
	}

	fmt.Fprintf(&sql, `SELECT %v
		FROM pq_registrations
		WHERE tx_hash IN (`, pqRegistrationFields)
	appendDollarPlaceholders(&sql, 1, len(txHashes), ", ")
	fmt.Fprint(&sql, ") ORDER BY slot_number DESC")

	registrations := []*dbtypes.PQRegistration{}
	err := ReaderDb.SelectContext(ctx, &registrations, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching pq registrations by tx hashes: %v", err)
		return nil
	}

	return registrations
}

func UpdatePQRegistrationTxHash(ctx context.Context, tx *sqlx.Tx, slotRoot []byte, builder bool, slotIndex uint64, txHash []byte) error {
	_, err := tx.ExecContext(ctx, `UPDATE pq_registrations SET tx_hash = $1 WHERE slot_root = $2 AND builder = $3 AND slot_index = $4`, txHash, slotRoot, builder, slotIndex)
	return err
}
