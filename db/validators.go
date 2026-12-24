package db

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
)

// InsertValidator inserts a single validator into the database
func InsertValidator(ctx context.Context, tx *sqlx.Tx, validator *dbtypes.Validator) error {
	_, err := tx.ExecContext(ctx, EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql: `
			INSERT INTO validators (
				validator_index, pubkey, withdrawal_credentials, effective_balance,
				slashed, activation_eligibility_epoch, activation_epoch,
				exit_epoch, withdrawable_epoch, cred_type, vrf_root, max_effective_balance
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (validator_index) DO UPDATE SET
				pubkey = excluded.pubkey,
				withdrawal_credentials = excluded.withdrawal_credentials,
				effective_balance = excluded.effective_balance,
				slashed = excluded.slashed,
				activation_eligibility_epoch = excluded.activation_eligibility_epoch,
				activation_epoch = excluded.activation_epoch,
				exit_epoch = excluded.exit_epoch,
				withdrawable_epoch = excluded.withdrawable_epoch,
				cred_type = excluded.cred_type,
				vrf_root = excluded.vrf_root,
				max_effective_balance = excluded.max_effective_balance`,
		dbtypes.DBEngineSqlite: `
			INSERT OR REPLACE INTO validators (
				validator_index, pubkey, withdrawal_credentials, effective_balance,
				slashed, activation_eligibility_epoch, activation_epoch,
				exit_epoch, withdrawable_epoch, cred_type, vrf_root, max_effective_balance
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
	}),
		validator.ValidatorIndex,
		validator.Pubkey,
		validator.WithdrawalCredentials,
		validator.EffectiveBalance,
		validator.Slashed,
		validator.ActivationEligibilityEpoch,
		validator.ActivationEpoch,
		validator.ExitEpoch,
		validator.WithdrawableEpoch,
		validator.CredType,
		validator.VrfRoot,
		validator.MaxEffectiveBalance)

	if err != nil {
		return fmt.Errorf("error inserting validator: %v", err)
	}
	return nil
}

// InsertValidatorBatch inserts multiple validators in a batch
func InsertValidatorBatch(ctx context.Context, tx *sqlx.Tx, validators []*dbtypes.Validator) error {
	if len(validators) == 0 {
		return nil
	}

	valueArgs := make([]interface{}, 0, len(validators)*12)
	var values strings.Builder
	for i, validator := range validators {
		if i > 0 {
			values.WriteByte(',')
		}
		values.WriteByte('(')
		appendDollarPlaceholders(&values, i*12+1, 12, ", ")
		values.WriteByte(')')
		valueArgs = append(valueArgs,
			validator.ValidatorIndex,
			validator.Pubkey,
			validator.WithdrawalCredentials,
			validator.EffectiveBalance,
			validator.Slashed,
			validator.ActivationEligibilityEpoch,
			validator.ActivationEpoch,
			validator.ExitEpoch,
			validator.WithdrawableEpoch,
			validator.CredType,
			validator.VrfRoot,
			validator.MaxEffectiveBalance)
	}

	stmt := fmt.Sprintf(EngineQuery(map[dbtypes.DBEngineType]string{
		dbtypes.DBEnginePgsql: `
			INSERT INTO validators (
				validator_index, pubkey, withdrawal_credentials, effective_balance,
				slashed, activation_eligibility_epoch, activation_epoch,
				exit_epoch, withdrawable_epoch, cred_type, vrf_root, max_effective_balance
			) VALUES %s
			ON CONFLICT (validator_index) DO UPDATE SET
				pubkey = excluded.pubkey,
				withdrawal_credentials = excluded.withdrawal_credentials,
				effective_balance = excluded.effective_balance,
				slashed = excluded.slashed,
				activation_eligibility_epoch = excluded.activation_eligibility_epoch,
				activation_epoch = excluded.activation_epoch,
				exit_epoch = excluded.exit_epoch,
				withdrawable_epoch = excluded.withdrawable_epoch,
				cred_type = excluded.cred_type,
				vrf_root = excluded.vrf_root,
				max_effective_balance = excluded.max_effective_balance`,
		dbtypes.DBEngineSqlite: `
			INSERT OR REPLACE INTO validators (
				validator_index, pubkey, withdrawal_credentials, effective_balance,
				slashed, activation_eligibility_epoch, activation_epoch,
				exit_epoch, withdrawable_epoch, cred_type, vrf_root, max_effective_balance
			) VALUES %s`,
	}), values.String())

	_, err := tx.ExecContext(ctx, stmt, valueArgs...)
	if err != nil {
		return fmt.Errorf("error inserting validator batch: %v", err)
	}

	return nil
}

// GetValidatorByIndex returns a validator by index
func GetValidatorByIndex(ctx context.Context, index phase0.ValidatorIndex) *dbtypes.Validator {
	validator := dbtypes.Validator{}
	err := ReaderDb.GetContext(ctx, &validator, `
		SELECT * FROM validators WHERE validator_index = $1
	`, index)
	if err != nil {
		return nil
	}
	return &validator
}

// GetValidatorByPubkey returns a validator by pubkey
func GetValidatorByPubkey(ctx context.Context, pubkey []byte) *dbtypes.Validator {
	validator := dbtypes.Validator{}
	err := ReaderDb.GetContext(ctx, &validator, `
		SELECT * FROM validators WHERE pubkey = $1
	`, pubkey)
	if err != nil {
		return nil
	}
	return &validator
}

// GetValidatorRange returns validators in a given index range
func GetValidatorRange(ctx context.Context, startIndex uint64, endIndex uint64) []*dbtypes.Validator {
	validators := []*dbtypes.Validator{}
	err := ReaderDb.SelectContext(ctx, &validators, `
		SELECT * FROM validators 
		WHERE validator_index >= $1 AND validator_index <= $2
		ORDER BY validator_index ASC
	`, startIndex, endIndex)
	if err != nil {
		logger.Errorf("Error while fetching validator range: %v", err)
		return nil
	}
	return validators
}

// GetMaxValidatorIndex returns the highest validator index in the database
func GetMaxValidatorIndex(ctx context.Context) (uint64, error) {
	var maxIndex uint64
	err := ReaderDb.GetContext(ctx, &maxIndex, "SELECT COALESCE(MAX(validator_index), 0) FROM validators")
	if err != nil {
		return 0, fmt.Errorf("error getting max validator index: %v", err)
	}
	return maxIndex, nil
}

// GetValidatorCountByFilter returns the number of validators matching the filter.
func GetValidatorCountByFilter(ctx context.Context, filter dbtypes.ValidatorFilter, currentEpoch uint64) (uint64, error) {
	var sql strings.Builder
	args := []interface{}{}
	fmt.Fprint(&sql, `
	SELECT
		COUNT(*)
	FROM validators
	`)

	args = buildValidatorFilterSql(filter, currentEpoch, &sql, args)

	count := uint64(0)
	err := ReaderDb.GetContext(ctx, &count, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while counting validators by filter: %v", err)
		return 0, err
	}

	return count, nil
}

// GetValidatorIndexesByFilter returns the indexes of the validators matching the filter in
// the requested order. A limit greater than zero caps the number of returned indexes. Every
// order breaks ties by validator index, since a bounded top-N sort would otherwise return
// tied rows in an order that changes with the limit, so pages would overlap or skip rows.
func GetValidatorIndexesByFilter(ctx context.Context, filter dbtypes.ValidatorFilter, currentEpoch uint64, limit uint64) ([]uint64, error) {
	var sql strings.Builder
	args := []interface{}{}
	fmt.Fprint(&sql, `
	SELECT
		validator_index
	FROM validators
	`)

	args = buildValidatorFilterSql(filter, currentEpoch, &sql, args)

	switch filter.OrderBy {
	case dbtypes.ValidatorOrderIndexAsc:
		fmt.Fprintf(&sql, " ORDER BY validator_index ASC")
	case dbtypes.ValidatorOrderIndexDesc:
		fmt.Fprintf(&sql, " ORDER BY validator_index DESC")
	case dbtypes.ValidatorOrderPubKeyAsc:
		fmt.Fprintf(&sql, " ORDER BY pubkey ASC, validator_index ASC")
	case dbtypes.ValidatorOrderPubKeyDesc:
		fmt.Fprintf(&sql, " ORDER BY pubkey DESC, validator_index DESC")
	case dbtypes.ValidatorOrderBalanceAsc:
		fmt.Fprintf(&sql, " ORDER BY effective_balance ASC, validator_index ASC")
	case dbtypes.ValidatorOrderBalanceDesc:
		fmt.Fprintf(&sql, " ORDER BY effective_balance DESC, validator_index DESC")
	case dbtypes.ValidatorOrderActivationEpochAsc:
		fmt.Fprintf(&sql, " ORDER BY activation_epoch ASC, validator_index ASC")
	case dbtypes.ValidatorOrderActivationEpochDesc:
		fmt.Fprintf(&sql, " ORDER BY activation_epoch DESC, validator_index DESC")
	case dbtypes.ValidatorOrderExitEpochAsc:
		fmt.Fprintf(&sql, " ORDER BY exit_epoch ASC, validator_index ASC")
	case dbtypes.ValidatorOrderExitEpochDesc:
		fmt.Fprintf(&sql, " ORDER BY exit_epoch DESC, validator_index DESC")
	case dbtypes.ValidatorOrderWithdrawableEpochAsc:
		fmt.Fprintf(&sql, " ORDER BY withdrawable_epoch ASC, validator_index ASC")
	case dbtypes.ValidatorOrderWithdrawableEpochDesc:
		fmt.Fprintf(&sql, " ORDER BY withdrawable_epoch DESC, validator_index DESC")
	}

	if limit > 0 {
		args = append(args, limit)
		fmt.Fprintf(&sql, " LIMIT $%v", len(args))
	}

	validatorIds := []uint64{}
	err := ReaderDb.SelectContext(ctx, &validatorIds, sql.String(), args...)
	if err != nil {
		logger.Errorf("Error while fetching validators by filter: %v", err)
		return nil, err
	}

	return validatorIds, nil
}

func buildValidatorFilterSql(filter dbtypes.ValidatorFilter, currentEpoch uint64, sql *strings.Builder, args []interface{}) []interface{} {
	if filter.ValidatorName != "" {
		fmt.Fprintf(sql, ` LEFT JOIN validator_names ON validator_names."index" = validators.validator_index `)
	}

	filterOp := "WHERE"
	if filter.MinIndex != nil {
		args = append(args, *filter.MinIndex)
		fmt.Fprintf(sql, " %v validator_index >= $%v", filterOp, len(args))
		filterOp = "AND"
	}
	if filter.MaxIndex != nil {
		args = append(args, *filter.MaxIndex)
		fmt.Fprintf(sql, " %v validator_index <= $%v", filterOp, len(args))
		filterOp = "AND"
	}
	if len(filter.Indices) > 0 {
		for _, index := range filter.Indices {
			args = append(args, index)
		}
		fmt.Fprintf(sql, " %v validator_index IN (", filterOp)
		appendDollarPlaceholders(sql, len(args)-len(filter.Indices)+1, len(filter.Indices), ",")
		fmt.Fprint(sql, ")")
		filterOp = "AND"
	}
	if len(filter.PubKey) > 0 {
		pubkeylen := len(filter.PubKey)
		if pubkeylen > 48 {
			pubkeylen = 48
		}

		if pubkeylen == 48 {
			args = append(args, filter.PubKey)
			fmt.Fprintf(sql, " %v pubkey = $%v", filterOp, len(args))
			filterOp = "AND"
		} else {
			args = append(args, filter.PubKey)
			fmt.Fprintf(sql, " %v SUBSTRING(pubkey, 1, %v) = $%v", filterOp, pubkeylen, len(args))
			filterOp = "AND"
		}
	}
	if filter.WithdrawalAddress != nil {
		wdcreds1 := make([]byte, 32)
		wdcreds1[0] = 0x01
		copy(wdcreds1[12:], filter.WithdrawalAddress)
		wdcreds2 := make([]byte, 32)
		wdcreds2[0] = 0x02
		copy(wdcreds2[12:], filter.WithdrawalAddress)
		args = append(args, wdcreds1, wdcreds2)
		fmt.Fprintf(sql, " %v (withdrawal_credentials = $%v OR withdrawal_credentials = $%v)", filterOp, len(args)-1, len(args))
		filterOp = "AND"
	}
	if filter.WithdrawalCreds != nil {
		args = append(args, filter.WithdrawalCreds)
		fmt.Fprintf(sql, " %v withdrawal_credentials = $%v", filterOp, len(args))
		filterOp = "AND"
	}
	if len(filter.WithdrawalCredTypes) > 0 {
		fmt.Fprintf(sql, " %v cred_type IN (", filterOp)
		for i, credType := range filter.WithdrawalCredTypes {
			if i > 0 {
				fmt.Fprintf(sql, ", ")
			}
			args = append(args, uint16(credType))
			fmt.Fprintf(sql, "$%v", len(args))
		}
		fmt.Fprintf(sql, ")")
		filterOp = "AND"
	}
	if filter.ValidatorName != "" {
		args = append(args, "%"+filter.ValidatorName+"%")
		fmt.Fprintf(sql, EngineQuery(map[dbtypes.DBEngineType]string{
			dbtypes.DBEnginePgsql:  ` %v validator_names.name ilike $%v `,
			dbtypes.DBEngineSqlite: ` %v validator_names.name LIKE $%v `,
		}), filterOp, len(args))
		filterOp = "AND"
	}
	if len(filter.Status) > 0 {
		for _, status := range filter.Status {
			args = append(args, status)
		}
		fmt.Fprintf(sql, " %v %v IN (", filterOp, buildValidatorStatusSql(currentEpoch))
		appendDollarPlaceholders(sql, len(args)-len(filter.Status)+1, len(filter.Status), ",")
		fmt.Fprint(sql, ")")
		filterOp = "AND"
	}

	return args
}

func buildValidatorStatusSql(currentEpoch uint64) string {
	return fmt.Sprintf(`
		CASE
			WHEN activation_eligibility_epoch = %v THEN 1
			WHEN activation_epoch > %v THEN 2
			WHEN exit_epoch = %v THEN 3
			WHEN exit_epoch > %v AND slashed THEN 5
			WHEN exit_epoch > %v THEN 4
			WHEN slashed THEN 7
			ELSE 6
		END
	`, math.MaxInt64, ConvertUint64ToInt64(currentEpoch), math.MaxInt64, ConvertUint64ToInt64(currentEpoch), ConvertUint64ToInt64(currentEpoch))
}

func StreamValidatorsByIndexes(ctx context.Context, indexes []uint64, cb func(validator *dbtypes.Validator) bool) error {
	const batchSize = 1000

	// Process in batches
	for i := 0; i < len(indexes); i += batchSize {
		end := i + batchSize
		if end > len(indexes) {
			end = len(indexes)
		}
		batch := indexes[i:end]

		var sql strings.Builder
		fmt.Fprintf(&sql, `
		SELECT
			validator_index, pubkey, withdrawal_credentials, effective_balance,
			slashed, activation_eligibility_epoch, activation_epoch,
			exit_epoch, withdrawable_epoch, vrf_root, max_effective_balance
		FROM validators
		WHERE validator_index in (`)

		args := make([]any, len(batch))
		for j, index := range batch {
			args[j] = index
		}
		appendDollarPlaceholders(&sql, 1, len(batch), ", ")
		fmt.Fprintf(&sql, ")")

		// Create index map for ordering
		indexMap := make(map[uint64]int, len(batch))
		for pos, idx := range batch {
			indexMap[idx] = pos
		}

		// Fetch all validators for this batch
		validators := make([]*dbtypes.Validator, len(batch))
		rows, err := ReaderDb.QueryContext(ctx, sql.String(), args...)
		if err != nil {
			return fmt.Errorf("error querying validators: %v", err)
		}
		defer rows.Close()

		for rows.Next() {
			validator := &dbtypes.Validator{}
			err := rows.Scan(
				&validator.ValidatorIndex,
				&validator.Pubkey,
				&validator.WithdrawalCredentials,
				&validator.EffectiveBalance,
				&validator.Slashed,
				&validator.ActivationEligibilityEpoch,
				&validator.ActivationEpoch,
				&validator.ExitEpoch,
				&validator.WithdrawableEpoch,
				&validator.VrfRoot,
				&validator.MaxEffectiveBalance,
			)
			if err != nil {
				return fmt.Errorf("error scanning validator: %v", err)
			}
			pos := indexMap[uint64(validator.ValidatorIndex)]
			validators[pos] = validator
		}

		if err = rows.Err(); err != nil {
			return fmt.Errorf("error iterating rows: %v", err)
		}

		// Stream in original order
		for _, v := range validators {
			if v != nil && !cb(v) {
				return nil
			}
		}
	}

	return nil
}

// DeleteValidators removes the given validator indexes. Real validators are never removed
// from the registry, so this only exists to clean up rows that should not have been written
// in the first place (see the projected-validator cleanup in the validator cache).
func DeleteValidators(ctx context.Context, tx *sqlx.Tx, indexes []uint64) error {
	return insertChunks(indexes, 1, func(chunk []uint64) error {
		var sql strings.Builder
		args := make([]any, 0, len(chunk))

		fmt.Fprint(&sql, "DELETE FROM validators WHERE validator_index IN (")
		appendUint64ListPlaceholders(&sql, &args, chunk, ", ")
		fmt.Fprint(&sql, ")")

		_, err := tx.ExecContext(ctx, sql.String(), args...)

		return err
	})
}
