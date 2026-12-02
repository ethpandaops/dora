package txindexer

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/jmoiron/sqlx"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/analytics"
	"github.com/ethpandaops/dora/blockdb"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/clients/execution"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
)

const (
	// maxRetries is the number of retries for data fetching.
	maxRetries = 3
)

// blockData holds the fetched EL block data.
type blockData struct {
	BlockNumber       uint64
	BlockHash         common.Hash
	Transactions      []*txtypes.Transaction
	Receipts          []*txtypes.Receipt
	FeeRecipient      common.Address   // Fee recipient from beacon block
	Withdrawals       []WithdrawalData // Withdrawals from beacon block
	TotalPriorityFees *big.Int         // Total priority fees in the block
	GasUsed           uint64           // Header gas_used
	GasLimit          uint64           // Header gas_limit
	BaseFeePerGas     uint64           // Header base_fee_per_gas (wei)
	Timestamp         uint64           // Header timestamp
	RLPBlockBytes     uint64           // Exact EIP-7934 len(rlp(block))
	TxBytes           uint64           // Summed raw EIP-2718 tx bytes (beacon block path)
	Stats             *blockStats
	MetricsRow        *analytics.BlockMetricsRow // Populated only when analytics.GlobalStore != nil

	// Call traces per transaction (Mode Full + tracesEnabled only, nil otherwise).
	// Indexed by position matching Transactions slice.
	TraceResults []exerpc.CallTraceResult

	// State diffs per transaction (Mode Full + tracesEnabled only, nil otherwise).
	// Indexed by position matching Transactions slice.
	StateDiffResults []exerpc.StateDiffResult
}

// processing stats
type blockStats struct {
	client       *execution.Client
	events       uint32
	transactions uint32
	transfers    uint32
	processing   []time.Duration
}

// WithdrawalData represents a withdrawal from the beacon chain
type WithdrawalData struct {
	Index     uint64
	Validator uint64
	Address   common.Address
	Amount    uint64 // Amount in Gwei
}

type dbCommitCallback func(ctx context.Context, tx *sqlx.Tx) error

// processElBlock processes a single block reference for EL transaction indexing.
// Each processing phase uses its own context to prevent cascading timeouts.
func (t *TxIndexer) processElBlock(ref *BlockRef) (*blockStats, error) {
	t2 := time.Now()
	stats := &blockStats{}

	defer func() {
		stats.processing = append(stats.processing, time.Since(t2))
	}()

	// Phase 1: Fetch block data (transactions and receipts)
	fetchCtx, fetchCancel := context.WithTimeout(t.ctx, 60*time.Second)
	data, client, err := t.fetchBlockData(fetchCtx, ref)
	fetchCancel()

	if err != nil {
		return nil, fmt.Errorf("failed to fetch block data: %w", err)
	}

	stats.client = client

	if data == nil {
		// No data to process (e.g., pre-merge block)
		t.logger.WithFields(logrus.Fields{
			"slot":      ref.Slot,
			"blockUid":  ref.BlockUID,
			"blockHash": fmt.Sprintf("%x", ref.BlockHash),
		}).Debug("no EL data for block")
		return stats, nil
	}

	data.Stats = stats

	// No client left had the content some transaction's type carries, so it is indexed
	// with the generic fields the nodes reported and nothing of what it actually does.
	if undecodedTransactions(data.Transactions) {
		t.logger.WithFields(logrus.Fields{
			"slot":        ref.Slot,
			"blockNumber": data.BlockNumber,
			"client":      client.GetName(),
		}).Warn("indexing transactions no client reported in full")
	}

	t.logger.WithFields(logrus.Fields{
		"slot":         ref.Slot,
		"blockUid":     ref.BlockUID,
		"blockHash":    data.BlockHash.Hex(),
		"blockNumber":  data.BlockNumber,
		"transactions": len(data.Transactions),
		"receipts":     len(data.Receipts),
	}).Debug("fetched EL block data")

	// Fetch call traces if in Full mode with traces enabled
	tracesFetched := false
	if t.mode == ModeFull && utils.Config.ExecutionIndexer.TracesEnabled {
		traceCtx, traceCancel := context.WithTimeout(t.ctx, 5*time.Minute)
		traceResults, traceErr := t.fetchBlockTraces(traceCtx, client, ref, data.BlockHash)
		traceCancel()

		if traceErr != nil {
			t.logger.WithError(traceErr).Debug("trace fetch failed, proceeding without traces")
		} else if traceResults != nil {
			tracesFetched = true
			data.TraceResults = traceResults
		}

		stateCtx, stateCancel := context.WithTimeout(t.ctx, 5*time.Minute)
		stateResults, stateErr := t.fetchBlockStateDiffs(stateCtx, client, ref, data.BlockHash)
		stateCancel()
		if stateErr != nil {
			t.logger.WithError(stateErr).Debug("state diff fetch failed, proceeding without state diffs")
		} else if stateResults != nil {
			data.StateDiffResults = stateResults
		}
	}

	// Build trace lookup map (txHash → top-level call frames) for O(1) access per tx
	traceMap := make(map[common.Hash][]*exerpc.CallTraceCall, len(data.TraceResults))
	for i := range data.TraceResults {
		tr := &data.TraceResults[i]
		if len(tr.Roots) > 0 {
			traceMap[tr.TxHash] = tr.Roots
		}
	}

	// Build state diff lookup map (txHash → state diff) for O(1) access per tx
	stateDiffMap := make(map[common.Hash]*exerpc.StateDiff, len(data.StateDiffResults))
	for i := range data.StateDiffResults {
		dr := &data.StateDiffResults[i]
		if dr.Result != nil {
			stateDiffMap[dr.TxHash] = dr.Result
		}
	}

	// Release original trace/state-diff slices now that the lookup maps
	// hold references to the inner result pointers. This allows GC to
	// collect the slice backing arrays and wrapper structs.
	data.TraceResults = nil
	data.StateDiffResults = nil

	// Phase 2: Process transactions (pure computation, no I/O)
	analyticsStore := analytics.GetGlobalStore()
	if analyticsStore != nil {
		var epoch uint64
		if t.indexerCtx != nil && t.indexerCtx.ChainState != nil {
			epoch = uint64(t.indexerCtx.ChainState.EpochOfSlot(ref.Slot))
		}
		row := newBlockMetricsRow(ref, epoch, data, tracesFetched)
		if row != nil {
			row.MetaNetworkName = resolveAnalyticsNetworkName(t.indexerCtx)
			if t.indexerCtx != nil && t.indexerCtx.ChainState != nil {
				if gen := t.indexerCtx.ChainState.GetGenesis(); gen != nil && !gen.GenesisTime.IsZero() {
					row.SlotStartDateTime = t.indexerCtx.ChainState.SlotToTime(ref.Slot).UTC()
				}
			}
		}
		data.MetricsRow = row
	}
	procCtx := newTxProcessingContext(t.ctx, client, t, ref, data)

	// Receipts are matched by transaction hash rather than by position: the transaction
	// list can be sparse when a transaction fails to decode, and a receipt carries the
	// authoritative transaction index that the tx UID is built from.
	receiptMap := make(map[common.Hash]*txtypes.Receipt, len(data.Receipts))
	for _, receipt := range data.Receipts {
		receiptMap[receipt.TxHash] = receipt
	}

	unmatchedTxs := 0
	dbCommitCallbacks := make([]dbCommitCallback, 0, len(data.Transactions))
	for idx, tx := range data.Transactions {
		// A transaction is only indexed together with its own receipt. Pairing it with any
		// other receipt would file it under a foreign transaction index and attach foreign
		// gas, status and event data to it.
		receipt := receiptMap[tx.Hash()]
		if receipt == nil {
			unmatchedTxs++

			t.logger.WithFields(logrus.Fields{
				"blockNumber": data.BlockNumber,
				"blockHash":   data.BlockHash.Hex(),
				"txIndex":     idx,
				"txHash":      tx.Hash().Hex(),
				"client":      client.GetName(),
			}).Warn("no receipt matches transaction, skipping transaction")

			continue
		}

		// Look up trace for this transaction (may be nil)
		callTrace := traceMap[tx.Hash()]
		stateDiff := stateDiffMap[tx.Hash()]

		dbCommitCallback, err := procCtx.processTransaction(tx, receipt, callTrace, stateDiff)
		if err != nil {
			return stats, fmt.Errorf("failed to process EL transaction: %w", err)
		}
		if dbCommitCallback != nil {
			dbCommitCallbacks = append(dbCommitCallbacks, dbCommitCallback)
		}
	}

	// An incomplete block is committed rather than dropped, so the indexer keeps making
	// progress, but it must be visible: the block is stored short of transactions and
	// nothing revisits it once it carries a status.
	if unmatchedTxs > 0 || len(data.Transactions) != len(data.Receipts) {
		t.logger.WithFields(logrus.Fields{
			"blockNumber":  data.BlockNumber,
			"blockHash":    data.BlockHash.Hex(),
			"transactions": len(data.Transactions),
			"receipts":     len(data.Receipts),
			"unmatched":    unmatchedTxs,
			"client":       client.GetName(),
		}).Warn("block indexed with incomplete transaction set")
	}

	// Process fee recipient and withdrawals if beacon block data is available
	// (this must happen before batch resolution so these accounts are included)
	if err := t.processBlockRewards(procCtx, data); err != nil {
		return stats, fmt.Errorf("failed to process block rewards: %w", err)
	}

	// Phase 3: Resolve accounts and tokens (DB + RPC lookups, own context)
	resolveCtx, resolveCancel := context.WithTimeout(t.ctx, 60*time.Second)
	procCtx.ctx = resolveCtx

	var blockErr error
	if err := procCtx.resolveAccountsFromDB(); err != nil {
		blockErr = fmt.Errorf("failed to resolve accounts: %w", err)
	}

	if blockErr == nil {
		if err := procCtx.resolveTokensFromDB(); err != nil {
			blockErr = fmt.Errorf("failed to resolve tokens: %w", err)
		}
	}
	resolveCancel()

	// Get account nonce updates (only meaningful if resolve succeeded)
	var accountNonceUpdates []*dbtypes.ElAccount
	if blockErr == nil {
		accountNonceUpdates = procCtx.getAccountNonceUpdates()
	}

	// Phase 4: Process pending balance lookups (independent of block resolution).
	// These are balance verification requests queued from previous blocks.
	// They must be committed even if the current block's resolution failed.
	var balanceCommitCallback dbCommitCallback
	if t.balanceLookup != nil && t.balanceLookup.HasPendingLookups() {
		balanceCtx, balanceCancel := context.WithTimeout(t.ctx, 45*time.Second)
		callback, balanceErr := t.balanceLookup.ProcessPendingLookups(balanceCtx)
		balanceCancel()

		if balanceErr != nil {
			t.logger.WithError(balanceErr).Debug("failed to process pending balance lookups")
		}
		balanceCommitCallback = callback
	}

	stats.processing = append(stats.processing, time.Since(t2))
	t2 = time.Now()

	// If block resolution failed, still commit pending balance lookups, then return error
	if blockErr != nil {
		if balanceCommitCallback != nil {
			balCommitCtx, balCommitCancel := context.WithTimeout(t.ctx, 45*time.Second)
			commitErr := db.RunDBTransaction(func(tx *sqlx.Tx) error {
				return balanceCommitCallback(balCommitCtx, tx)
			})
			balCommitCancel()

			if commitErr != nil {
				t.logger.WithError(commitErr).Warn("failed to commit balance lookups after block error")
			}
		}
		return stats, blockErr
	}

	// Phase 5: Commit to database (fresh context, independent of earlier phases)
	commitCtx, commitCancel := context.WithTimeout(t.ctx, 45*time.Second)
	defer commitCancel()

	// Update procCtx to use commit context for getBalanceUpdates (reads from DB)
	procCtx.ctx = commitCtx

	// Build tx-hash index entries for this block. The relational store is written
	// inside the block transaction below (atomic with el_transactions); the
	// native (pebble) store is written post-commit (best-effort), like exec data.
	var txHashEntries []bdbtypes.TxHashEntry
	txHashIndexNative := false
	if blockdb.GlobalBlockDb != nil && blockdb.GlobalBlockDb.SupportsTxHashIndex() {
		txHashEntries = collectTxHashEntries(procCtx.txResults)
		txHashIndexNative = blockdb.GlobalBlockDb.TxHashIndexNative()
	}

	err = db.RunDBTransaction(func(tx *sqlx.Tx) error {
		for _, cb := range dbCommitCallbacks {
			if err := cb(commitCtx, tx); err != nil {
				return err
			}
		}

		// Relational tx-hash index: atomic with the el_transactions rows just
		// committed by the callbacks above.
		if len(txHashEntries) > 0 && !txHashIndexNative {
			rows := make([]dbtypes.ElTxHash, len(txHashEntries))
			for i, e := range txHashEntries {
				rows[i] = dbtypes.ElTxHash{Hash10: e.Prefix, TxUid: e.TxUid}
			}
			if err := db.InsertElTxHashes(commitCtx, tx, rows); err != nil {
				return err
			}
		}

		if balanceCommitCallback != nil {
			if err := balanceCommitCallback(commitCtx, tx); err != nil {
				return err
			}
		}

		// Batch update account nonces at the end of block processing
		if len(accountNonceUpdates) > 0 {
			if err := db.UpdateElAccountsLastNonce(commitCtx, tx, accountNonceUpdates); err != nil {
				return err
			}
		}

		// Build balance deltas from pending transfers (IDs are now resolved)
		procCtx.buildBalanceDeltas()

		// Get balance updates and lookup requests
		balanceUpdates, lookupRequests := procCtx.getBalanceUpdates()

		// Insert balance updates
		if len(balanceUpdates) > 0 {
			if err := db.InsertElBalances(commitCtx, tx, balanceUpdates); err != nil {
				t.logger.WithError(err).Warn("failed to insert balance updates")
			}
		}

		// Queue lookup requests for verification (outside transaction)
		if t.balanceLookup != nil && len(lookupRequests) > 0 {
			for _, req := range lookupRequests {
				t.balanceLookup.QueueBalanceLookup(req)
			}
		}

		// Build el_block with fee data
		elBlock := &dbtypes.ElBlock{
			BlockUid:     ref.BlockUID,
			Status:       0x01,
			Events:       data.Stats.events,
			Transactions: data.Stats.transactions,
			Transfers:    data.Stats.transfers,
		}

		// Add fee recipient data to the block
		for _, pending := range procCtx.systemDeposits {
			if pending.account.id == 0 {
				continue
			}
			accountID := pending.account.id
			elBlock.FeeAmount = pending.amount
			elBlock.FeeAmountRaw = pending.amountRaw
			elBlock.FeeAccountID = &accountID
		}

		return db.InsertElBlock(commitCtx, tx, elBlock)
	})

	if err != nil {
		return stats, fmt.Errorf("failed to insert block: %w", err)
	}

	// Record columnar analytics row into the hot buffer (zero extra DB/S3 I/O).
	if analyticsStore != nil && data.MetricsRow != nil {
		analyticsStore.RecordBlockMetrics(*data.MetricsRow)
	}

	// Native (pebble/tiered) tx-hash index: written post-commit, best-effort
	// (Pebble cannot join the SQL transaction), mirroring the exec-data write.
	if len(txHashEntries) > 0 && txHashIndexNative {
		idxCtx, idxCancel := context.WithTimeout(t.ctx, 30*time.Second)
		if err := blockdb.GlobalBlockDb.PutTxHashes(idxCtx, txHashEntries); err != nil {
			t.logger.WithError(err).WithField("blockUid", ref.BlockUID).Warn("failed to write tx-hash index")
		}
		idxCancel()
	}

	// Build and write execution data object to blockdb (Mode Full only)
	if t.mode == ModeFull {
		execData, dataStatus := procCtx.buildExecDataObject()
		if execData != nil && blockdb.GlobalBlockDb != nil && blockdb.GlobalBlockDb.SupportsExecData() {
			blockdbCtx, blockdbCancel := context.WithTimeout(t.ctx, 30*time.Second)
			dataSize, writeErr := blockdb.GlobalBlockDb.AddExecData(
				blockdbCtx, uint64(ref.Slot), ref.BlockRoot, execData,
			)
			blockdbCancel()

			if writeErr != nil {
				t.logger.WithError(writeErr).WithFields(logrus.Fields{
					"slot":     ref.Slot,
					"blockUid": ref.BlockUID,
				}).Warn("failed to write exec data to blockdb")
			} else {
				// Update el_block with data_status and data_size
				updateCtx, updateCancel := context.WithTimeout(t.ctx, 30*time.Second)
				updateErr := db.RunDBTransaction(func(tx *sqlx.Tx) error {
					return db.UpdateElBlockDataStatus(updateCtx, tx, ref.BlockUID, dataStatus, dataSize)
				})
				updateCancel()
				if updateErr != nil {
					t.logger.WithError(updateErr).Warn("failed to update block data status")
				}
			}
		}
	}

	return stats, nil
}

// collectTxHashEntries builds tx-hash index entries from processed transaction
// results (those that produced an el_transactions row).
func collectTxHashEntries(results []*txProcessingResult) []bdbtypes.TxHashEntry {
	entries := make([]bdbtypes.TxHashEntry, 0, len(results))
	for _, result := range results {
		if result.transaction == nil {
			continue
		}
		entries = append(entries, bdbtypes.TxHashEntry{
			Prefix: bdbtypes.HashPrefix(result.transaction.TxHash),
			TxUid:  result.transaction.TxUid,
		})
	}
	return entries
}

// processBlockRewards processes fee recipient rewards from beacon block data.
// CL withdrawals are now handled by the beacon indexer.
func (t *TxIndexer) processBlockRewards(procCtx *txProcessingContext, data *blockData) error {
	// Process fee recipient if we have priority fees
	if data.TotalPriorityFees != nil && data.TotalPriorityFees.Sign() > 0 {
		// Ensure fee recipient account exists
		feeRecipientAccount := procCtx.ensureAccount(data.FeeRecipient, nil, false)

		// Store fee data for inclusion in el_blocks record
		feeAmount := weiToFloat(data.TotalPriorityFees, 18) // ETH uses 18 decimals
		procCtx.systemDeposits = append(procCtx.systemDeposits, &pendingSystemDeposit{
			account:   feeRecipientAccount,
			amount:    feeAmount,
			amountRaw: data.TotalPriorityFees.Bytes(),
		})
	}

	return nil
}
