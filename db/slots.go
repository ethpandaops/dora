package db

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	"github.com/mitchellh/mapstructure"
)

// InsertSlot stores a block row. The slot metadata columns (il_count,
// il_unsatisfied, proof_count) are left as stored for a writer that cannot know
// them (dbtypes.MetadataUnknown, -2 in the statements), and start at 0.
func InsertSlot(ctx context.Context, tx *sqlx.Tx, slot *dbtypes.Slot) error {
	_, err := tx.ExecContext(ctx, EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql: `
			INSERT INTO slots (
				slot, proposer, status, root, parent_root, state_root, graffiti, graffiti_text,
				attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
				proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
				eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
				eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
				max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40,
				CASE WHEN $41 = -2 THEN 0 ELSE $41 END, CASE WHEN $42 = -2 THEN 0 ELSE $42 END, CASE WHEN $43 = -2 THEN 0 ELSE $43 END)
			ON CONFLICT (slot, root) DO UPDATE SET
				status = excluded.status,
				eth_block_extra = excluded.eth_block_extra,
				eth_block_extra_text = excluded.eth_block_extra_text,
				fork_id = excluded.fork_id,
				payload_status = excluded.payload_status,
				builder_payment_weight = excluded.builder_payment_weight,
				builder_payment_percent = excluded.builder_payment_percent,
				il_count = CASE WHEN $41 = -2 THEN slots.il_count ELSE excluded.il_count END,
				il_unsatisfied = CASE WHEN $42 = -2 THEN slots.il_unsatisfied ELSE excluded.il_unsatisfied END,
				proof_count = CASE WHEN $43 = -2 THEN slots.proof_count ELSE excluded.proof_count END`,
		dbtypes.DBEngineSqlite: `
			INSERT INTO slots (
				slot, proposer, status, root, parent_root, state_root, graffiti, graffiti_text,
				attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
				proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
				eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
				eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
				max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40,
				CASE WHEN $41 = -2 THEN 0 ELSE $41 END, CASE WHEN $42 = -2 THEN 0 ELSE $42 END, CASE WHEN $43 = -2 THEN 0 ELSE $43 END)
			ON CONFLICT (slot, root) DO UPDATE SET
				status = excluded.status,
				eth_block_extra = excluded.eth_block_extra,
				eth_block_extra_text = excluded.eth_block_extra_text,
				fork_id = excluded.fork_id,
				payload_status = excluded.payload_status,
				builder_payment_weight = excluded.builder_payment_weight,
				builder_payment_percent = excluded.builder_payment_percent,
				il_count = CASE WHEN $41 = -2 THEN slots.il_count ELSE excluded.il_count END,
				il_unsatisfied = CASE WHEN $42 = -2 THEN slots.il_unsatisfied ELSE excluded.il_unsatisfied END,
				proof_count = CASE WHEN $43 = -2 THEN slots.proof_count ELSE excluded.proof_count END`,
	}),
		slot.Slot, slot.Proposer, slot.Status, slot.Root, slot.ParentRoot, slot.StateRoot, slot.Graffiti, slot.GraffitiText,
		slot.AttestationCount, slot.DepositCount, slot.ExitCount, slot.WithdrawCount, slot.WithdrawAmount, slot.AttesterSlashingCount,
		slot.ProposerSlashingCount, slot.BLSChangeCount, slot.EthTransactionCount, slot.EthBlockNumber, slot.EthBlockHash,
		slot.EthBlockParentHash, slot.EthBlockExtra, slot.EthBlockExtraText, slot.SyncParticipation, slot.ForkId, slot.BlobCount,
		slot.EthGasUsed, slot.EthGasLimit, slot.EthBaseFee, slot.EthFeeRecipient, slot.BlockSize, slot.RecvDelay, slot.MinExecTime,
		slot.MaxExecTime, slot.ExecTimes, slot.BlockUid, slot.PayloadStatus, slot.BuilderIndex, slot.EthBidValue,
		slot.BuilderPaymentWeight, slot.BuilderPaymentPercent, slot.IlCount, slot.IlUnsatisfied, slot.ProofCount)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx, "DELETE FROM slots WHERE slot = $1 AND proposer = $2 AND status = 0", slot.Slot, slot.Proposer)
	if err != nil {
		return err
	}

	return nil
}

func InsertMissingSlot(ctx context.Context, tx *sqlx.Tx, block *dbtypes.MissedSlot) error {
	var blockCount int
	err := ReaderDb.GetContext(ctx, &blockCount, `
		SELECT
			COUNT(*)
		FROM slots
		WHERE slot = $1 AND proposer = $2
	`, block.Slot, block.Proposer)
	if err != nil {
		return err
	}

	if blockCount > 0 {
		return nil
	}

	_, err = tx.ExecContext(ctx, EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql: `
			INSERT INTO slots (
				slot, proposer, status, root, il_count
			) VALUES ($1, $2, $3, '0x', CASE WHEN $4 = -2 THEN 0 ELSE $4 END)
			ON CONFLICT (slot, root) DO UPDATE SET
			proposer = excluded.proposer,
			il_count = CASE WHEN $4 = -2 THEN slots.il_count ELSE excluded.il_count END`,
		dbtypes.DBEngineSqlite: `
			INSERT INTO slots (
				slot, proposer, status, root, il_count
			) VALUES ($1, $2, $3, '0x', CASE WHEN $4 = -2 THEN 0 ELSE $4 END)
			ON CONFLICT (slot, root) DO UPDATE SET
			proposer = excluded.proposer,
			il_count = CASE WHEN $4 = -2 THEN slots.il_count ELSE excluded.il_count END`,
	}),
		block.Slot, block.Proposer, block.Status, block.IlCount)
	if err != nil {
		return err
	}
	return nil
}

func GetSlotsRange(ctx context.Context, firstSlot uint64, lastSlot uint64, withMissing bool, withOrphaned bool) []*dbtypes.AssignedSlot {
	var sql strings.Builder
	fmt.Fprintf(&sql, `SELECT slots.slot, slots.proposer`)
	blockFields := []string{
		"state_root", "root", "slot", "proposer", "status", "parent_root", "graffiti", "graffiti_text",
		"attestation_count", "deposit_count", "exit_count", "withdraw_count", "withdraw_amount", "attester_slashing_count",
		"proposer_slashing_count", "bls_change_count", "eth_transaction_count", "eth_block_number", "eth_block_hash",
		"eth_block_parent_hash", "eth_block_extra", "eth_block_extra_text", "sync_participation", "fork_id", "blob_count",
		"eth_gas_used", "eth_gas_limit", "eth_base_fee", "eth_fee_recipient", "block_size", "recv_delay", "min_exec_time",
		"max_exec_time", "exec_times", "block_uid", "payload_status", "builder_index", "eth_bid_value",
		"builder_payment_weight", "builder_payment_percent", "il_count", "il_unsatisfied", "proof_count",
	}
	for _, blockField := range blockFields {
		fmt.Fprintf(&sql, ", slots.%v AS \"block.%v\"", blockField, blockField)
	}
	fmt.Fprintf(&sql, ` FROM slots `)
	fmt.Fprintf(&sql, ` WHERE slot <= $1 AND slot >= $2 `)

	if !withMissing {
		fmt.Fprintf(&sql, ` AND slots.status != 0 `)
	}
	if !withOrphaned {
		fmt.Fprintf(&sql, ` AND slots.status != 2 `)
	}
	fmt.Fprintf(&sql, ` ORDER BY slot DESC `)

	rows, err := ReaderDb.QueryContext(ctx, sql.String(), firstSlot, lastSlot)
	if err != nil {
		logger.WithError(err).Errorf("Error while fetching slots range: %v", sql.String())
		return nil
	}

	return parseAssignedSlots(rows, blockFields, 2)
}

func GetSlotsByParentRoot(ctx context.Context, parentRoot []byte) []*dbtypes.Slot {
	slots := []*dbtypes.Slot{}
	err := ReaderDb.SelectContext(ctx, &slots, `
	SELECT
		slot, proposer, status, root, parent_root, state_root, graffiti, graffiti_text,
		attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
		proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
		eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
		eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
		max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
	FROM slots
	WHERE parent_root = $1
	ORDER BY slot DESC
	`, parentRoot)
	if err != nil {
		logger.Errorf("Error while fetching slots by parent root: %v", err)
		return nil
	}
	return slots
}

func GetSlotByRoot(ctx context.Context, root []byte) *dbtypes.Slot {
	block := dbtypes.Slot{}
	err := ReaderDb.GetContext(ctx, &block, `
	SELECT
		root, slot, parent_root, state_root, status, proposer, graffiti, graffiti_text,
		attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
		proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
		eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
		eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
		max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
	FROM slots
	WHERE root = $1
	`, root)
	if err != nil {
		//logger.Errorf("Error while fetching block by root 0x%x: %v", root, err)
		return nil
	}
	return &block
}

func GetSlotsByRoots(ctx context.Context, roots [][]byte) map[phase0.Root]*dbtypes.Slot {
	args := make([]any, len(roots))
	for i, root := range roots {
		args[i] = root
	}

	var sql strings.Builder
	fmt.Fprint(&sql,
		`SELECT
			root, slot, parent_root, state_root, status, proposer, graffiti, graffiti_text,
			attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
			proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
			eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
			eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
			max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
		FROM slots
		WHERE root IN (`)
	appendDollarPlaceholders(&sql, 1, len(roots), ", ")
	fmt.Fprint(&sql, `)
		ORDER BY slot DESC`)

	slots := []*dbtypes.Slot{}
	err := ReaderDb.SelectContext(ctx, &slots, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching block by roots: %v", err)
		return nil
	}

	slotMap := make(map[phase0.Root]*dbtypes.Slot)
	for _, slot := range slots {
		slotMap[phase0.Root(slot.Root)] = slot
	}

	return slotMap
}

func GetBlockHeadByRoot(ctx context.Context, root []byte) *dbtypes.BlockHead {
	blockHead := dbtypes.BlockHead{}
	err := ReaderDb.GetContext(ctx, &blockHead, `
	SELECT
		root, slot, parent_root, fork_id, block_uid
	FROM slots
	WHERE root = $1
	`, root)
	if err != nil {
		return nil
	}
	return &blockHead
}

func GetBlockHeadBySlot(ctx context.Context, slot uint64) *dbtypes.BlockHead {
	blockHead := dbtypes.BlockHead{}
	err := ReaderDb.GetContext(ctx, &blockHead, `
	SELECT
		root, slot, parent_root, fork_id, block_uid
	FROM slots
	ORDER BY status ASC
	WHERE status != 0 AND slot = $1
	LIMIT 1
	`, slot)
	if err != nil {
		return nil
	}
	return &blockHead
}

func GetBlockHeadBySlotRange(ctx context.Context, startSlot uint64, endSlot uint64) []*dbtypes.BlockHead {
	blockHeads := []*dbtypes.BlockHead{}
	err := ReaderDb.SelectContext(ctx, &blockHeads, `
	SELECT
		root, slot, parent_root, fork_id, block_uid
	FROM slots
	WHERE status != 0 AND slot >= $1 AND slot <= $2
	ORDER BY slot DESC
	`, startSlot, endSlot)
	if err != nil {
		return nil
	}
	return blockHeads
}

func GetSlotsByBlockHash(ctx context.Context, blockHash []byte) []*dbtypes.Slot {
	slots := []*dbtypes.Slot{}
	err := ReaderDb.SelectContext(ctx, &slots, `
	SELECT
		slot, proposer, status, root, parent_root, state_root, graffiti, graffiti_text,
		attestation_count, deposit_count, exit_count, withdraw_count, withdraw_amount, attester_slashing_count,
		proposer_slashing_count, bls_change_count, eth_transaction_count, eth_block_number, eth_block_hash,
		eth_block_parent_hash, eth_block_extra, eth_block_extra_text, sync_participation, fork_id, blob_count,
		eth_gas_used, eth_gas_limit, eth_base_fee, eth_fee_recipient, block_size, recv_delay, min_exec_time,
		max_exec_time, exec_times, block_uid, payload_status, builder_index, eth_bid_value, builder_payment_weight, builder_payment_percent,
				il_count, il_unsatisfied, proof_count
	FROM slots
	WHERE eth_block_hash = $1
	ORDER BY slot DESC
	`, blockHash)
	if err != nil {
		logger.Errorf("Error while fetching slots by block hash: %v", err)
		return nil
	}
	return slots
}

func parseAssignedSlots(rows *sql.Rows, fields []string, fieldsOffset int) []*dbtypes.AssignedSlot {
	blockAssignments := []*dbtypes.AssignedSlot{}
	ilCountIdx := slices.Index(fields, "il_count")

	scanArgs := make([]interface{}, len(fields)+fieldsOffset)
	for rows.Next() {
		scanVals := make([]interface{}, len(fields)+fieldsOffset)
		for i := range scanArgs {
			scanArgs[i] = &scanVals[i]
		}
		err := rows.Scan(scanArgs...)
		if err != nil {
			logger.Errorf("Error while parsing assigned block: %v", err)
			continue
		}

		blockAssignment := dbtypes.AssignedSlot{}
		blockAssignment.Slot = uint64(scanVals[0].(int64))
		blockAssignment.Proposer = uint64(scanVals[1].(int64))

		if scanVals[2] != nil {
			blockValMap := map[string]interface{}{}
			for idx, fName := range fields {
				blockValMap[fName] = scanVals[idx+fieldsOffset]
			}
			var block dbtypes.Slot
			cfg := &mapstructure.DecoderConfig{
				Metadata: nil,
				Result:   &block,
				TagName:  "db",
			}
			decoder, _ := mapstructure.NewDecoder(cfg)
			decoder.Decode(blockValMap)
			blockAssignment.Block = &block
		} else if ilCountIdx >= 0 {
			// A missed slot has no block to carry the count of the inclusion
			// lists that were published in it.
			if ilCount, ok := scanVals[ilCountIdx+fieldsOffset].(int64); ok {
				blockAssignment.IlCount = int16(ilCount)
			}
		}

		blockAssignments = append(blockAssignments, &blockAssignment)
	}

	return blockAssignments
}

// maxNameCandidateSlotRows is the largest pre-counted candidate row set for which the
// proposer-name filter restricts the slots scan to the matching validators. Above it the
// matches are dense enough that the plain slot-ordered scan fills the page quickly.
const maxNameCandidateSlotRows = 100000

// countNameCandidateSlots counts the slot rows covered by a resolved name match set,
// capped at maxNameCandidateSlotRows+1 so the probe's index scan work stays bounded.
func countNameCandidateSlots(ctx context.Context, matches *ValidatorNameMatches) uint64 {
	cond, args := AppendValidatorNameCandidatePredicate(nil, matches, `"proposer"`, `"slot"`, "")

	var count uint64
	err := ReaderDb.GetContext(ctx, &count, fmt.Sprintf(
		`SELECT COUNT(*) FROM (SELECT 1 AS c FROM slots WHERE %v LIMIT %v) candidates`,
		cond, maxNameCandidateSlotRows+1), args...)
	if err != nil {
		logger.WithError(err).Errorf("Error while counting proposer name filter candidates")
		return maxNameCandidateSlotRows + 1
	}
	return count
}

func GetFilteredSlots(ctx context.Context, filter *dbtypes.BlockFilter, firstSlot uint64, offset uint64, limit uint32) []*dbtypes.AssignedSlot {
	argIdx := 0
	args := make([]any, 0)

	// For non-inverted proposer name filters, pre-resolve the matching validator
	// identities. A rare name would otherwise degrade the slot-ordered LIMIT scan into a
	// full walk of the slots table (the per-row name predicate is not indexable), so when
	// the candidate row set is small the scan is restricted to it via an optimization-
	// fenced subquery, and a pattern matching no name at all returns without any scan.
	var nameCandidateCond string
	if filter.ProposerName != "" && !filter.InvertProposer {
		matches, err := GetValidatorNameMatches(ctx, "%"+filter.ProposerName+"%")
		switch {
		case err != nil:
			logger.WithError(err).Warnf("Error while resolving proposer name filter candidates")
		case matches.IsEmpty():
			return []*dbtypes.AssignedSlot{}
		case !matches.Truncated && countNameCandidateSlots(ctx, matches) <= maxNameCandidateSlotRows:
			nameCandidateCond, args = AppendValidatorNameCandidatePredicate(args, matches, `"proposer"`, `"slot"`, "")
			argIdx = len(args)
		}
	}

	var sql strings.Builder
	fmt.Fprintf(&sql, `SELECT slots.slot, slots.proposer`)
	blockFields := []string{
		"state_root", "root", "slot", "proposer", "status", "parent_root", "graffiti", "graffiti_text",
		"attestation_count", "deposit_count", "exit_count", "withdraw_count", "withdraw_amount", "attester_slashing_count",
		"proposer_slashing_count", "bls_change_count", "eth_transaction_count", "eth_block_number", "eth_block_hash",
		"eth_block_parent_hash", "eth_block_extra", "eth_block_extra_text", "sync_participation", "fork_id", "blob_count",
		"eth_gas_used", "eth_gas_limit", "eth_base_fee", "eth_fee_recipient", "block_size", "recv_delay", "min_exec_time",
		"max_exec_time", "exec_times", "block_uid", "payload_status", "builder_index", "eth_bid_value",
		"builder_payment_weight", "builder_payment_percent", "il_count", "il_unsatisfied", "proof_count",
	}
	for _, blockField := range blockFields {
		fmt.Fprintf(&sql, ", slots.%v AS \"block.%v\"", blockField, blockField)
	}
	if nameCandidateCond != "" {
		// The fence (OFFSET 0; sqlite needs an explicit LIMIT before it) keeps the planner
		// from flattening the subquery, so the scan is driven by the candidate restriction
		// instead of walking the slot index and testing the name predicate per row.
		fmt.Fprintf(&sql, ` FROM (SELECT * FROM slots WHERE %v %v) slots `, nameCandidateCond,
			EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  `OFFSET 0`,
				dbtypes.DBEngineSqlite: `LIMIT -1 OFFSET 0`,
			}))
	} else {
		fmt.Fprintf(&sql, ` FROM slots `)
	}
	if filter.ProposerName != "" {
		fmt.Fprintf(&sql, ` LEFT JOIN validator_names ON validator_names."index" = slots.proposer `)
	}

	argIdx++
	fmt.Fprintf(&sql, ` WHERE slots.slot < $%v `, argIdx)
	args = append(args, firstSlot)

	if filter.WithMissing == 0 {
		fmt.Fprintf(&sql, ` AND slots.status != 0 `)
	} else if filter.WithMissing == 2 {
		fmt.Fprintf(&sql, ` AND slots.status = 0 `)
	}
	if filter.WithOrphaned == 0 {
		fmt.Fprintf(&sql, ` AND slots.status != 2 `)
	} else if filter.WithOrphaned == 2 {
		fmt.Fprintf(&sql, ` AND slots.status = 2 `)
	}
	if filter.Slot != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.slot = $%v `, argIdx)
		args = append(args, *filter.Slot)
	}
	if len(filter.BlockRoot) > 0 {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.root = $%v `, argIdx)
		args = append(args, filter.BlockRoot)
	}
	if len(filter.BlockUids) > 0 {
		start := argIdx + 1
		for _, blockUid := range filter.BlockUids {
			args = append(args, blockUid)
		}
		argIdx += len(filter.BlockUids)
		fmt.Fprint(&sql, ` AND slots.block_uid IN (`)
		appendDollarPlaceholders(&sql, start, len(filter.BlockUids), ", ")
		fmt.Fprint(&sql, `) `)
	}
	if filter.ProposerIndex != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.proposer = $%v `, argIdx)
		args = append(args, *filter.ProposerIndex)
	}
	if filter.Graffiti != "" {
		argIdx++
		if filter.InvertGraffiti {
			fmt.Fprintf(&sql, EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  ` AND (slots.graffiti_text IS NULL OR slots.graffiti_text = '' OR slots.graffiti_text NOT ilike $%v) `,
				dbtypes.DBEngineSqlite: ` AND (slots.graffiti_text IS NULL OR slots.graffiti_text = '' OR slots.graffiti_text NOT LIKE $%v) `,
			}), argIdx)
		} else {
			fmt.Fprintf(&sql, EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  ` AND slots.graffiti_text ilike $%v `,
				dbtypes.DBEngineSqlite: ` AND slots.graffiti_text LIKE $%v `,
			}), argIdx)
		}
		args = append(args, "%"+filter.Graffiti+"%")
	}
	if filter.ExtraData != "" {
		argIdx++
		if filter.InvertExtraData {
			fmt.Fprintf(&sql, EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  ` AND (slots.eth_block_extra_text IS NULL OR slots.eth_block_extra_text = '' OR slots.eth_block_extra_text NOT ilike $%v) `,
				dbtypes.DBEngineSqlite: ` AND (slots.eth_block_extra_text IS NULL OR slots.eth_block_extra_text = '' OR slots.eth_block_extra_text NOT LIKE $%v) `,
			}), argIdx)
		} else {
			fmt.Fprintf(&sql, EngineQuery(map[dbtypes.DBEngineType]string{
				dbtypes.DBEnginePgsql:  ` AND slots.eth_block_extra_text ilike $%v `,
				dbtypes.DBEngineSqlite: ` AND slots.eth_block_extra_text LIKE $%v `,
			}), argIdx)
		}
		args = append(args, "%"+filter.ExtraData+"%")
	}
	if filter.ProposerName != "" {
		var namePredicate string
		namePredicate, args = AppendValidatorNameHistoryFilter(args, "slots.proposer", "slots.slot", "",
			"validator_names.name", "%"+filter.ProposerName+"%", filter.InvertProposer)
		argIdx = len(args)
		fmt.Fprintf(&sql, ` AND %v `, namePredicate)
	}
	if filter.MinSyncParticipation != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.sync_participation >= $%v `, argIdx)
		args = append(args, *filter.MinSyncParticipation)
	}
	if filter.MaxSyncParticipation != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.sync_participation <= $%v `, argIdx)
		args = append(args, *filter.MaxSyncParticipation)
	}
	if filter.MinExecTime != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.max_exec_time >= $%v `, argIdx)
		args = append(args, *filter.MinExecTime)
	}
	if filter.MaxExecTime != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.max_exec_time <= $%v `, argIdx)
		args = append(args, *filter.MaxExecTime)
	}
	if filter.MinTxCount != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_transaction_count >= $%v `, argIdx)
		args = append(args, *filter.MinTxCount)
	}
	if filter.MaxTxCount != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_transaction_count <= $%v `, argIdx)
		args = append(args, *filter.MaxTxCount)
	}
	if filter.MinBlobCount != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.blob_count >= $%v `, argIdx)
		args = append(args, *filter.MinBlobCount)
	}
	if filter.MaxBlobCount != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.blob_count <= $%v `, argIdx)
		args = append(args, *filter.MaxBlobCount)
	}
	if len(filter.ForkIds) > 0 {
		start := argIdx + 1
		for _, forkId := range filter.ForkIds {
			args = append(args, forkId)
		}
		argIdx += len(filter.ForkIds)
		fmt.Fprint(&sql, ` AND slots.fork_id IN (`)
		appendDollarPlaceholders(&sql, start, len(filter.ForkIds), ", ")
		fmt.Fprint(&sql, `) `)
	}
	if filter.EthBlockNumber != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_block_number = $%v `, argIdx)
		args = append(args, *filter.EthBlockNumber)
	}
	if len(filter.EthBlockHash) > 0 {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_block_hash = $%v `, argIdx)
		args = append(args, filter.EthBlockHash)
	}
	if filter.BuilderIndex != nil {
		argIdx++
		if filter.InvertBuilder {
			fmt.Fprintf(&sql, ` AND slots.builder_index != $%v `, argIdx)
		} else {
			fmt.Fprintf(&sql, ` AND slots.builder_index = $%v `, argIdx)
		}
		args = append(args, *filter.BuilderIndex)
	}
	if filter.WithBuilderBlock == 1 {
		// builder-built blocks only (self-built blocks use builder_index = -1)
		fmt.Fprint(&sql, ` AND slots.builder_index >= 0 `)
	} else if filter.WithBuilderBlock == 2 {
		// self-built blocks only; exclude missing slots (status 0), which also default to builder_index = -1
		fmt.Fprint(&sql, ` AND slots.builder_index = -1 AND slots.status != 0 `)
	}

	if filter.WithPayloadMask != dbtypes.PayloadStatusMaskAll {
		allowedPayloadStatuses := []dbtypes.PayloadStatus{}
		if filter.WithPayloadMask&dbtypes.PayloadStatusMaskMissing != 0 {
			allowedPayloadStatuses = append(allowedPayloadStatuses, dbtypes.PayloadStatusMissing)
		}
		if filter.WithPayloadMask&dbtypes.PayloadStatusMaskCanonical != 0 {
			allowedPayloadStatuses = append(allowedPayloadStatuses, dbtypes.PayloadStatusCanonical)
		}
		if filter.WithPayloadMask&dbtypes.PayloadStatusMaskOrphaned != 0 {
			allowedPayloadStatuses = append(allowedPayloadStatuses, dbtypes.PayloadStatusOrphaned)
		}

		if len(allowedPayloadStatuses) > 0 {
			allowedPayloadStatusesPlaceholders := make([]string, len(allowedPayloadStatuses))
			for i, payloadStatus := range allowedPayloadStatuses {
				allowedPayloadStatusesPlaceholders[i] = fmt.Sprintf("%v", payloadStatus)
			}
			fmt.Fprintf(&sql, ` AND slots.payload_status IN (%s) `, strings.Join(allowedPayloadStatusesPlaceholders, ", "))
		}
	}
	if len(filter.EthBlockParentHash) > 0 {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_block_parent_hash = $%v `, argIdx)
		args = append(args, filter.EthBlockParentHash)
	}
	if filter.MinGasUsed != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_gas_used >= $%v `, argIdx)
		args = append(args, *filter.MinGasUsed)
	}
	if filter.MaxGasUsed != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_gas_used <= $%v `, argIdx)
		args = append(args, *filter.MaxGasUsed)
	}
	if filter.MinGasLimit != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_gas_limit >= $%v `, argIdx)
		args = append(args, *filter.MinGasLimit)
	}
	if filter.MaxGasLimit != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.eth_gas_limit <= $%v `, argIdx)
		args = append(args, *filter.MaxGasLimit)
	}
	if filter.MinBlockSize != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.block_size >= $%v `, argIdx)
		args = append(args, *filter.MinBlockSize)
	}
	if filter.MaxBlockSize != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.block_size <= $%v `, argIdx)
		args = append(args, *filter.MaxBlockSize)
	}
	if filter.MinSlot != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.slot >= $%v `, argIdx)
		args = append(args, *filter.MinSlot)
	}
	if filter.MaxSlot != nil {
		argIdx++
		fmt.Fprintf(&sql, ` AND slots.slot <= $%v `, argIdx)
		args = append(args, *filter.MaxSlot)
	}

	fmt.Fprintf(&sql, `	ORDER BY slots.slot DESC `)
	fmt.Fprintf(&sql, ` LIMIT $%v OFFSET $%v `, argIdx+1, argIdx+2)
	args = append(args, limit)
	args = append(args, offset)

	//fmt.Printf("sql: %v, args: %v\n", sql.String(), args)
	rows, err := ReaderDb.QueryContext(ctx, sql.String(), args...)
	if err != nil {
		logger.WithError(err).Errorf("Error while fetching filtered slots: %v", sql.String())
		return nil
	}

	return parseAssignedSlots(rows, blockFields, 2)
}

func GetSlotStatus(ctx context.Context, blockRoots [][]byte) []*dbtypes.BlockStatus {
	orphanedRefs := []*dbtypes.BlockStatus{}
	if len(blockRoots) == 0 {
		return orphanedRefs
	}
	var sql strings.Builder
	fmt.Fprintf(&sql, `
	SELECT
		root, status
	FROM slots
	WHERE root in (`)
	argIdx := 0
	args := make([]any, len(blockRoots))
	for i, root := range blockRoots {
		if i > 0 {
			fmt.Fprintf(&sql, ", ")
		}
		fmt.Fprintf(&sql, "$%v", argIdx+1)
		args[argIdx] = root
		argIdx += 1
	}
	fmt.Fprintf(&sql, ")")
	err := ReaderDb.SelectContext(ctx, &orphanedRefs, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching orphaned status: %v", err)
		return nil
	}
	return orphanedRefs
}

func GetSlotBlobCountByExecutionHashes(ctx context.Context, blockHashes [][]byte) []*dbtypes.BlockBlobCount {
	blockBlockCounts := []*dbtypes.BlockBlobCount{}
	if len(blockHashes) == 0 {
		return blockBlockCounts
	}
	var sql strings.Builder
	fmt.Fprintf(&sql, `
	SELECT
		root, eth_block_hash, blob_count
	FROM slots
	WHERE eth_block_hash in (`)
	argIdx := 0
	args := make([]any, len(blockHashes))
	for i, root := range blockHashes {
		if i > 0 {
			fmt.Fprintf(&sql, ", ")
		}
		fmt.Fprintf(&sql, "$%v", argIdx+1)
		args[argIdx] = root
		argIdx += 1
	}
	fmt.Fprintf(&sql, ")")
	err := ReaderDb.SelectContext(ctx, &blockBlockCounts, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching block blob counts: %v", err)
		return nil
	}
	return blockBlockCounts
}

func GetHighestRootBeforeSlot(ctx context.Context, slot uint64, withOrphaned bool) []byte {
	var result []byte
	statusFilter := ""
	if !withOrphaned {
		statusFilter = "AND status != 2"
	}

	err := ReaderDb.GetContext(ctx, &result, `
	SELECT root FROM slots WHERE slot < $1 `+statusFilter+` AND status != 0 ORDER BY slot DESC LIMIT 1
	`, slot)
	if err != nil {
		return nil
	}
	return result
}

// GetFirstCanonicalElBlockNumber returns the slot and el block number of the first canonical
// block at or after the given slot that carries an execution payload.
func GetFirstCanonicalElBlockNumber(ctx context.Context, minSlot uint64) (uint64, uint64, bool) {
	result := struct {
		Slot           uint64 `db:"slot"`
		EthBlockNumber uint64 `db:"eth_block_number"`
	}{}

	err := ReaderDb.GetContext(ctx, &result, `
	SELECT slot, eth_block_number FROM slots
	WHERE slot >= $1 AND status = 1 AND eth_block_number IS NOT NULL
	ORDER BY slot ASC LIMIT 1
	`, minSlot)
	if err != nil {
		return 0, 0, false
	}

	return result.Slot, result.EthBlockNumber, true
}

func GetSlotAssignment(ctx context.Context, slot uint64) uint64 {
	proposer := uint64(math.MaxInt64)
	err := ReaderDb.GetContext(ctx, &proposer, `
	SELECT
		proposer
	FROM slots
	WHERE slot = $1 AND status IN (0, 1)
	`, slot)
	if err != nil {
		return math.MaxInt64
	}
	return proposer
}

// GetSlotFinalityByRange returns all persisted (slot, block_uid, status) records in
// [startSlot, endSlot] from the finalized slots table. Used by the columnar Parquet
// flusher to distinguish confirmed-canonical blocks, confirmed-orphaned blocks, and
// slots not yet persisted to SQL (which must be deferred rather than dropped).
func GetSlotFinalityByRange(ctx context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error) {
	if ReaderDb == nil || endSlot < startSlot {
		return nil, nil
	}

	rows := []dbtypes.SlotFinalityRow{}
	err := ReaderDb.SelectContext(ctx, &rows, `
		SELECT slot, block_uid, status
		FROM slots
		WHERE slot >= $1 AND slot <= $2
	`, startSlot, endSlot)
	if err != nil {
		return nil, err
	}
	return rows, nil
}
