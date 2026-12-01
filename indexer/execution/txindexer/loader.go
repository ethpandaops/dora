package txindexer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethpandaops/dora/analytics"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/clients/execution"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/sirupsen/logrus"
)

type blockHeaderMeta struct {
	gasUsed       uint64
	gasLimit      uint64
	timestamp     uint64
	rlpBlockBytes uint64
	txBytes       uint64
}

// fetchBlockData fetches transactions and receipts for a block with retry logic.
func (t *TxIndexer) fetchBlockData(ctx context.Context, ref *BlockRef) (*blockData, *execution.Client, error) {
	var transactions []*txtypes.Transaction
	var blockNumber uint64
	var blockHash common.Hash
	var baseFee *big.Int
	var headerMeta blockHeaderMeta

	// Try to extract transactions from beacon block if available
	if ref.Block != nil {
		txs, bn, bh, bf, meta := t.extractTransactionsFromBeaconBlock(ref.Block)
		if txs != nil {
			transactions = txs
			blockNumber = bn
			blockHash = bh
			baseFee = bf
			headerMeta = meta
		}
	}

	// Get clients for data fetching
	clients := t.getClientsForBlock(ref)
	if len(clients) == 0 {
		return nil, nil, fmt.Errorf("no available EL clients")
	}

	// Sort clients by priority
	sort.Slice(clients, func(i, j int) bool {
		return t.indexerCtx.SortClients(clients[i], clients[j], false)
	})

	var lastErr error

	// A client whose receipts omit the per-frame results still answers the call, so its
	// answer is kept as a fallback while a client that reports them is looked for.
	var fallback *blockData

	var fallbackClient *execution.Client

	// Retry loop for fetching data
	for retry := 0; retry < maxRetries; retry++ {
		// Select client (cycle through clients on retries)
		client := clients[retry%len(clients)]
		rpcClient := client.GetRPCClient()
		feeRecipient, withdrawals := t.extractBeaconBlockData(ref.Block)

		// Fetch transactions if not already available from beacon block
		if transactions == nil {
			txs, bn, bh, bf, coinbase, wdt, meta, err := t.fetchBlockTransactions(ctx, rpcClient, ref.BlockHash)
			if err != nil {
				lastErr = fmt.Errorf("fetch transactions from %s: %w", client.GetName(), err)
				t.logger.WithError(err).WithFields(logrus.Fields{
					"client": client.GetName(),
					"retry":  retry + 1,
				}).Debug("failed to fetch transactions, retrying")

				continue
			}

			if txs == nil {
				// Block not found, might be pre-merge or not yet propagated
				return nil, nil, nil
			}

			transactions = txs
			blockNumber = bn
			blockHash = bh
			baseFee = bf
			feeRecipient = coinbase
			withdrawals = wdt
			headerMeta = meta
		}
		// blockHash is now set either from beacon block extraction or EL fetch

		// Fetch receipts
		receipts, err := t.fetchBlockReceipts(ctx, rpcClient, blockHash)
		if err != nil {
			lastErr = fmt.Errorf("fetch receipts from %s: %w", client.GetName(), err)
			t.logger.WithError(err).WithFields(logrus.Fields{
				"client": client.GetName(),
				"retry":  retry + 1,
			}).Debug("failed to fetch receipts, retrying")
			continue
		}

		// Extract additional data from beacon block if available
		totalPriorityFees := t.calculateTotalPriorityFees(transactions, receipts, baseFee)

		var baseFeeU64 uint64
		if baseFee != nil && baseFee.IsUint64() {
			baseFeeU64 = baseFee.Uint64()
		}

		data := &blockData{
			BlockNumber:       blockNumber,
			BlockHash:         blockHash,
			Transactions:      transactions,
			Receipts:          receipts,
			FeeRecipient:      feeRecipient,
			Withdrawals:       withdrawals,
			TotalPriorityFees: totalPriorityFees,
			GasUsed:           headerMeta.gasUsed,
			GasLimit:          headerMeta.gasLimit,
			BaseFeePerGas:     baseFeeU64,
			Timestamp:         headerMeta.timestamp,
			RLPBlockBytes:     headerMeta.rlpBlockBytes,
			TxBytes:           headerMeta.txBytes,
		}

		// What a frame transaction is made of is only in the transaction, and what its
		// frames did is only on its receipt. Clients differ on whether they report either,
		// and an answer without them is a well-formed response rather than an error.
		// Indexing it records the transaction without that content for good, so another
		// client is asked first and the poorer answer only taken once none is left.
		if retry+1 < len(clients) {
			incompleteTxs := undecodedTransactions(transactions)

			if incompleteTxs || missingFrameResults(transactions, receipts) {
				if fallback == nil {
					fallback = data
					fallbackClient = client
				}

				t.logger.WithFields(logrus.Fields{
					"client":        client.GetName(),
					"retry":         retry + 1,
					"incompleteTxs": incompleteTxs,
				}).Debug("client reports incomplete frame data, trying another client")

				// The frame content is part of the transaction, so another client's answer
				// only helps if its transactions are read as well.
				if incompleteTxs {
					transactions = nil
					headerMeta = blockHeaderMeta{}
				}

				continue
			}
		}

		// Success
		return data, client, nil
	}

	if fallback != nil {
		return fallback, fallbackClient, nil
	}

	return nil, nil, fmt.Errorf("all retries failed: %w", lastErr)
}

// undecodedTransaction reports whether the transaction is of a type this build can decode
// that nonetheless arrived without the fields that type is made of.
//
// A client may report such a transaction without an error of its own: EIP-8141 specifies
// no JSON-RPC encoding for a frame transaction, so one reported without its frames is a
// well-formed object, and a blob or set-code transaction reported without the recipient
// its type requires is a malformed one. Either way what is left decodes as a transaction
// of an unknown type - the generic fields the node reported, and none of the type's own
// content - so nothing the transaction does can be read off it, and nothing absent from it
// can be taken to mean anything.
func undecodedTransaction(tx *txtypes.Transaction) bool {
	_, unknown := tx.Inner().(*txtypes.UnknownTx)

	return unknown && txtypes.IsTxTypeSupported(tx.Type())
}

// undecodedTransactions reports whether the list holds a transaction that arrived without
// the fields its type is made of. Another client may report the same transaction in full.
func undecodedTransactions(transactions []*txtypes.Transaction) bool {
	for _, tx := range transactions {
		if undecodedTransaction(tx) {
			return true
		}
	}

	return false
}

// missingFrameResults reports whether the block holds a frame transaction with no
// per-frame results to index.
//
// EIP-8141 specifies no JSON-RPC encoding for those results, and clients differ on
// whether they report them at all: an answer without them is a well-formed receipt rather
// than an error, so the difference only shows once the receipt is decoded.
//
// Receipts are paired with transactions by hash, as they are when the block is processed:
// a transaction the client reports in a shape that cannot be decoded is left out of the
// transaction list while its receipt stays in the receipt list, so the two are not
// index-aligned. A frame transaction with no receipt of its own has no frame results
// either, which is the same answer as a receipt that carries none.
func missingFrameResults(transactions []*txtypes.Transaction, receipts []*txtypes.Receipt) bool {
	var byHash map[common.Hash]*txtypes.Receipt

	for _, tx := range transactions {
		if tx.Type() != txtypes.FrameTxType {
			continue
		}

		if byHash == nil {
			byHash = make(map[common.Hash]*txtypes.Receipt, len(receipts))
			for _, receipt := range receipts {
				byHash[receipt.TxHash] = receipt
			}
		}

		receipt := byHash[tx.Hash()]
		if receipt == nil {
			return true
		}

		if extra := receipt.FrameExtra(); extra == nil || len(extra.Frames) == 0 {
			return true
		}
	}

	return false
}

// getClientsForBlock returns appropriate EL clients for fetching block data.
// For blocks with known fork ID, use clients on that fork.
// For historical/unknown blocks, use finalized clients.
func (t *TxIndexer) getClientsForBlock(ref *BlockRef) []*execution.Client {
	if ref.Block != nil {
		forkID := ref.Block.GetForkId()
		clients := t.indexerCtx.GetClientsOnFork(forkID, execution.AnyClient)
		if len(clients) > 0 {
			return clients
		}

		// use clients that saw the block (match by name)
		clClients := ref.Block.GetSeenBy()
		if len(clClients) > 0 {
			allElClients := t.indexerCtx.ExecutionPool.GetAllEndpoints()
			elClientMap := make(map[string]*execution.Client)
			for _, client := range allElClients {
				elClientMap[client.GetName()] = client
			}

			elClients := make([]*execution.Client, 0, len(clClients))
			for _, client := range clClients {
				elClient, ok := elClientMap[client.GetClient().GetName()]
				if ok {
					elClients = append(elClients, elClient)
				}
			}

			if len(elClients) > 0 {
				return elClients
			}
		}
	}

	// Fall back to finalized clients
	return t.indexerCtx.GetFinalizedClients(execution.AnyClient)
}

// extractTransactionsFromBeaconBlock extracts transactions from a beacon block's execution payload.
// Returns nil if the block has no execution payload (pre-merge, or a payload that was never
// revealed) or if any transaction in the payload could not be decoded, in which case the caller
// fetches the block from an EL client instead.
//
// This is the path a block is expected to take: the payload carries the transactions as the
// chain itself encodes them, while an EL client describes them in a JSON shape it chooses,
// which for a type the client renders incompletely loses what the transaction is made of.
func (t *TxIndexer) beaconBlockPayload(block *beacon.Block) *all.ExecutionPayload {
	if block == nil {
		return nil
	}

	beaconBlock := block.GetBlock(t.ctx)
	if beaconBlock == nil || beaconBlock.Message == nil || beaconBlock.Message.Body == nil {
		return nil
	}

	// Up to Gloas the payload is part of the block body. From Gloas on the body commits to
	// it with a bid and the payload is revealed in an envelope of its own, which the beacon
	// indexer resolves while building the block index every block here has gone through.
	payload := beaconBlock.Message.Body.ExecutionPayload
	if payload == nil {
		if envelope := block.GetExecutionPayload(t.ctx); envelope != nil && envelope.Message != nil {
			payload = envelope.Message.Payload
		}
	}

	return payload
}

// payloadBaseFee returns the payload's base fee per gas in wei. Bellatrix and Capella
// payloads carry it as little-endian bytes, later forks as a uint256.
func payloadBaseFee(payload *all.ExecutionPayload) *big.Int {
	if payload.BaseFeePerGas != nil {
		return payload.BaseFeePerGas.ToBig()
	}

	baseFee := make([]byte, len(payload.BaseFeePerGasLE))
	for i, b := range payload.BaseFeePerGasLE {
		baseFee[len(baseFee)-1-i] = b
	}

	return new(big.Int).SetBytes(baseFee)
}

func (t *TxIndexer) extractTransactionsFromBeaconBlock(block *beacon.Block) ([]*txtypes.Transaction, uint64, common.Hash, *big.Int, blockHeaderMeta) {
	payload := t.beaconBlockPayload(block)
	if payload == nil {
		t.logger.WithFields(logrus.Fields{
			"slot": block.Slot,
			"root": fmt.Sprintf("%x", block.Root[:]),
		}).Debug("beacon block carries no execution payload, falling back to EL client")

		return nil, 0, common.Hash{}, nil, blockHeaderMeta{}
	}

	var txBytes uint64
	transactions := make([]*txtypes.Transaction, 0, len(payload.Transactions))
	for idx, rawTx := range payload.Transactions {
		txBytes += uint64(len(rawTx))
		tx, err := txtypes.DecodeTx(rawTx)
		if err != nil {
			// The payload carries a transaction this build cannot parse from its wire
			// bytes. Keeping the rest would index the block short of transactions, so
			// the payload is discarded in favour of asking an EL client, where a type
			// with no decoder still yields the generic fields the node reports.
			t.logger.WithError(err).WithFields(logrus.Fields{
				"blockNumber": payload.BlockNumber,
				"txIndex":     idx,
			}).Debug("cannot decode transaction from beacon block, falling back to EL client")

			return nil, 0, common.Hash{}, nil, blockHeaderMeta{}
		}

		transactions = append(transactions, tx)
	}

	meta := blockHeaderMeta{
		gasUsed:   payload.GasUsed,
		gasLimit:  payload.GasLimit,
		timestamp: payload.Timestamp,
		txBytes:   txBytes,
	}
	if analytics.GetGlobalStore() != nil {
		meta.rlpBlockBytes = utils.ExecutionBlockRLPSize(payload)
	}

	return transactions, payload.BlockNumber, common.Hash(payload.BlockHash), payloadBaseFee(payload), meta
}

// fetchBlockTransactions fetches transactions from an EL client using raw JSON parsing
// for intercompatibility across different EL clients.
func (t *TxIndexer) fetchBlockTransactions(
	ctx context.Context,
	rpcClient *exerpc.ExecutionClient,
	blockHash []byte,
) ([]*txtypes.Transaction, uint64, common.Hash, *big.Int, common.Address, []WithdrawalData, blockHeaderMeta, error) {
	ethClient := rpcClient.GetEthClient()
	if ethClient == nil {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("ethclient not available")
	}

	hash := common.BytesToHash(blockHash)

	// Use raw JSON parsing for intercompatibility
	var raw json.RawMessage
	err := ethClient.Client().CallContext(ctx, &raw, "eth_getBlockByHash", hash, true)
	if err != nil {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("eth_getBlockByHash failed: %w", err)
	}

	// Check if block exists
	if len(raw) == 0 || string(raw) == "null" {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("block not found")
	}

	// Parse header fields and transactions in a single pass to avoid
	// unmarshalling the (potentially large) raw JSON twice.
	var block struct {
		Number       *hexutil.Big        `json:"number"`
		Hash         common.Hash         `json:"hash"`
		Size         *hexutil.Uint64     `json:"size"`
		GasUsed      *hexutil.Uint64     `json:"gasUsed"`
		GasLimit     *hexutil.Big        `json:"gasLimit"`
		Timestamp    *hexutil.Uint64     `json:"timestamp"`
		BaseFee      *hexutil.Big        `json:"baseFeePerGas"`
		Coinbase     common.Address      `json:"miner"`
		Withdrawals  []*types.Withdrawal `json:"withdrawals"`
		Transactions []json.RawMessage   `json:"transactions"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("unmarshal block: %w", err)
	}

	// Free the raw JSON now that we've parsed what we need.
	raw = nil

	if block.Number == nil {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("block number is nil")
	}

	// A client may answer a request for a block it does not know with
	// another block, such as the canonical one at the same height.
	if block.Hash != hash {
		return nil, 0, common.Hash{}, nil, common.Address{}, nil, blockHeaderMeta{}, fmt.Errorf("block is %s, not %s", block.Hash.Hex(), hash.Hex())
	}

	transactions := make([]*txtypes.Transaction, 0, len(block.Transactions))
	for idx, rawTx := range block.Transactions {
		tx, derived, err := decodeBlockTransaction(rawTx)
		if err != nil {
			t.logger.WithError(err).WithFields(logrus.Fields{
				"blockHash": hash.Hex(),
				"txIndex":   idx,
			}).Debug("skipping transaction")

			continue
		}

		if derived != (common.Hash{}) {
			t.logger.WithFields(logrus.Fields{
				"blockHash": hash.Hex(),
				"txIndex":   idx,
				"reported":  tx.Hash().Hex(),
				"derived":   derived.Hex(),
			}).Warn("transaction does not re-encode to the hash reported for it, indexing it as reported")
		}

		// A type this build can decode that did not decode arrived without the fields it
		// is made of. It cannot be re-encoded either, so the check above says nothing
		// about it. Whether it ends up indexed that way is decided by the caller, which
		// asks another client first, so this notes the client's answer rather than the
		// outcome.
		if undecodedTransaction(tx) {
			t.logger.WithFields(logrus.Fields{
				"blockHash": hash.Hex(),
				"txIndex":   idx,
				"txHash":    tx.Hash().Hex(),
				"txType":    tx.Type(),
			}).Debug("client reported a transaction without the content its type carries")
		}

		transactions = append(transactions, tx)
	}

	withdrawals := make([]WithdrawalData, 0, len(block.Withdrawals))
	for _, w := range block.Withdrawals {
		withdrawals = append(withdrawals, WithdrawalData{
			Index:     uint64(w.Index),
			Validator: uint64(w.Validator),
			Address:   common.Address(w.Address),
			Amount:    uint64(w.Amount), // Already in Gwei
		})
	}

	var baseFee *big.Int
	if block.BaseFee != nil {
		baseFee = block.BaseFee.ToInt()
	}

	var meta blockHeaderMeta
	if block.Size != nil {
		meta.rlpBlockBytes = uint64(*block.Size)
	}
	if block.GasUsed != nil {
		meta.gasUsed = uint64(*block.GasUsed)
	}
	if block.GasLimit != nil && block.GasLimit.ToInt().IsUint64() {
		meta.gasLimit = block.GasLimit.ToInt().Uint64()
	}
	if block.Timestamp != nil {
		meta.timestamp = uint64(*block.Timestamp)
	}

	return transactions, block.Number.ToInt().Uint64(), block.Hash, baseFee, block.Coinbase, withdrawals, meta, nil
}

// decodeBlockTransaction rebuilds a transaction from one entry of an eth_getBlockBy*
// response. It returns the transaction, and the hash the decoded fields re-encode to when
// that disagrees with the hash the client reported.
//
// The transaction keeps the reported hash either way: it is the chain's identity for the
// transaction, and everything else - receipts, traces, the transaction the user follows a
// link to - is keyed by it. A disagreement means this build encodes the transaction
// differently from the client that produced it, which says nothing about which of the two
// is right, so it is reported and the transaction is indexed as reported rather than
// dropped. Fields the decoder derives rather than reads - the sender recovered from the
// signature, whether the transaction creates a contract - may be wrong in that case.
//
// A transaction of a type this build has no decoder for carries only the generic fields
// the node reported and cannot be re-encoded, so there is nothing to compare.
func decodeBlockTransaction(rawTx json.RawMessage) (*txtypes.Transaction, common.Hash, error) {
	tx, err := txtypes.UnmarshalJSONTx(rawTx)
	if err != nil {
		return nil, common.Hash{}, fmt.Errorf("unmarshal transaction: %w", err)
	}

	encoded, err := tx.MarshalBinary()
	if err != nil {
		return tx, common.Hash{}, nil
	}

	if derived := crypto.Keccak256Hash(encoded); derived != tx.Hash() {
		return tx, derived, nil
	}

	return tx, common.Hash{}, nil
}

// fetchBlockReceipts fetches receipts for a block from an EL client.
//
// The response is decoded from raw JSON rather than through the typed ethclient so that
// type-specific receipt content survives: an EIP-8141 frame transaction reports its result
// per frame, and names the payer that actually settled it, neither of which a
// go-ethereum receipt can hold.
func (t *TxIndexer) fetchBlockReceipts(
	ctx context.Context,
	rpcClient *exerpc.ExecutionClient,
	blockHash common.Hash,
) ([]*txtypes.Receipt, error) {
	ethClient := rpcClient.GetEthClient()
	if ethClient == nil {
		return nil, fmt.Errorf("ethclient not available")
	}

	var raw json.RawMessage
	if err := ethClient.Client().CallContext(ctx, &raw, "eth_getBlockReceipts", blockHash); err != nil {
		return nil, fmt.Errorf("eth_getBlockReceipts failed: %w", err)
	}

	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("block receipts not found")
	}

	receipts := []*txtypes.Receipt{}
	if err := json.Unmarshal(raw, &receipts); err != nil {
		return nil, fmt.Errorf("unmarshal block receipts: %w", err)
	}

	// A client that does not know the block may answer with the receipts of
	// the canonical block at the same height. Those belong to other
	// transactions, apart from the ones both blocks happen to share.
	for _, receipt := range receipts {
		if receipt.BlockHash != (common.Hash{}) && receipt.BlockHash != blockHash {
			return nil, fmt.Errorf("block receipts are for block %s, not %s", receipt.BlockHash.Hex(), blockHash.Hex())
		}
	}

	return receipts, nil
}

// extractBeaconBlockData extracts fee recipient and withdrawals from beacon block.
func (t *TxIndexer) extractBeaconBlockData(block *beacon.Block) (common.Address, []WithdrawalData) {
	var feeRecipient common.Address
	var withdrawals []WithdrawalData

	// Extract fee recipient from execution payload
	if payload := t.beaconBlockPayload(block); payload != nil {
		feeRecipient = common.Address(payload.FeeRecipient)

		if len(payload.Withdrawals) > 0 {
			withdrawals = make([]WithdrawalData, 0, len(payload.Withdrawals))
			for _, w := range payload.Withdrawals {
				withdrawals = append(withdrawals, WithdrawalData{
					Index:     uint64(w.Index),
					Validator: uint64(w.ValidatorIndex),
					Address:   common.Address(w.Address),
					Amount:    uint64(w.Amount), // Already in Gwei
				})
			}
		}
	}

	return feeRecipient, withdrawals
}

// calculateTotalPriorityFees sums the priority fees the block's transactions paid to
// the fee recipient: (effective gas price - base fee) x gas used per transaction, which
// is the tip of a dynamic-fee transaction capped by its fee cap and the price above the
// base fee of a legacy one. Receipts are matched by hash; a transaction without its
// receipt or a receipt without its effective gas price contributes nothing.
func (t *TxIndexer) calculateTotalPriorityFees(transactions []*txtypes.Transaction, receipts []*txtypes.Receipt, baseFee *big.Int) *big.Int {
	receiptMap := make(map[common.Hash]*txtypes.Receipt, len(receipts))
	for _, receipt := range receipts {
		receiptMap[receipt.TxHash] = receipt
	}

	if baseFee == nil {
		baseFee = new(big.Int)
	}

	totalPriorityFees := new(big.Int)
	for _, tx := range transactions {
		receipt := receiptMap[tx.Hash()]
		if receipt == nil || receipt.EffectiveGasPrice == nil {
			continue
		}

		priorityFeePerGas := new(big.Int).Sub(receipt.EffectiveGasPrice, baseFee)
		if priorityFeePerGas.Sign() <= 0 {
			continue
		}

		txPriorityFee := priorityFeePerGas.Mul(priorityFeePerGas, new(big.Int).SetUint64(receipt.GasUsed))
		totalPriorityFees.Add(totalPriorityFees, txPriorityFee)
	}

	return totalPriorityFees
}

// fetchBlockTraces fetches call traces for a block using debug_traceBlockByHash.
// Tries the primary client first (unless Besu), then other clients in priority order.
// Besu clients are de-prioritized due to high resource usage for trace calls.
// Returns nil (no error) if traces are not configured or if all clients fail,
// allowing the block to proceed with events only.
func (t *TxIndexer) fetchBlockTraces(
	ctx context.Context,
	primaryClient *execution.Client,
	ref *BlockRef,
	blockHash common.Hash,
) ([]exerpc.CallTraceResult, error) {
	if !utils.Config.ExecutionIndexer.TracesEnabled {
		return nil, nil
	}

	clients := t.getTraceClients(primaryClient, ref)

	var lastErr error

	for i, client := range clients {
		results, err := client.GetRPCClient().TraceBlockByHash(
			ctx, blockHash, bdbtypes.TracePayloadLimit,
		)
		if err == nil {
			if results == nil {
				results = []exerpc.CallTraceResult{}
			}
			return results, nil
		}

		lastErr = err

		t.logger.WithError(err).WithFields(logrus.Fields{
			"blockHash": blockHash.Hex(),
			"client":    client.GetName(),
			"attempt":   i + 1,
		}).Debug("failed to fetch block traces, trying next client")

		if !shouldRetryOnOtherClient(ctx, err) {
			break
		}
	}

	t.logger.WithError(lastErr).WithField("blockHash", blockHash.Hex()).Warn(
		"could not fetch block traces, proceeding without traces",
	)

	return nil, nil
}

// shouldRetryOnOtherClient reports whether a failed tracer call is worth
// repeating against another client. A cancelled context means the deadline
// shared by all attempts is already gone, and a decode failure means the
// response arrived but could not be parsed - the next client returns the same
// shape and would only burn another timeout on it.
func shouldRetryOnOtherClient(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}

	var decodeErr *exerpc.ResponseDecodeError

	return !errors.As(err, &decodeErr)
}

// fetchBlockStateDiffs fetches per-tx state diffs (storage changes) for a block
// using debug_traceBlockByHash with prestateTracer in diffMode.
// Tries the primary client first (unless Besu), then other clients in priority order.
// Besu clients are de-prioritized due to high resource usage for trace calls.
// Returns nil (no error) if traces are not configured or if all clients fail,
// allowing the block to proceed without state diffs.
func (t *TxIndexer) fetchBlockStateDiffs(
	ctx context.Context,
	primaryClient *execution.Client,
	ref *BlockRef,
	blockHash common.Hash,
) ([]exerpc.StateDiffResult, error) {
	if !utils.Config.ExecutionIndexer.TracesEnabled {
		return nil, nil
	}

	clients := t.getTraceClients(primaryClient, ref)

	var lastErr error

	for i, client := range clients {
		results, err := client.GetRPCClient().TraceBlockStateDiffsByHash(ctx, blockHash)
		if err == nil {
			return results, nil
		}

		lastErr = err

		t.logger.WithError(err).WithFields(logrus.Fields{
			"blockHash": blockHash.Hex(),
			"client":    client.GetName(),
			"attempt":   i + 1,
		}).Debug("failed to fetch block state diffs, trying next client")

		if !shouldRetryOnOtherClient(ctx, err) {
			break
		}
	}

	t.logger.WithError(lastErr).WithField("blockHash", blockHash.Hex()).Warn(
		"could not fetch block state diffs, proceeding without state diffs",
	)

	return nil, nil
}

// getTraceClients returns clients to try for trace fetching.
// The primary client is preferred first (since it already has block data loaded),
// unless it's a Besu client - in which case it's used as the last option.
// Besu clients are de-prioritized due to high resource usage for trace calls.
func (t *TxIndexer) getTraceClients(
	primaryClient *execution.Client,
	ref *BlockRef,
) []*execution.Client {
	const maxTraceClients = 3

	allClients := t.getClientsForBlock(ref)

	// Separate clients into non-Besu and Besu lists (excluding primaryClient).
	// Besu clients are de-prioritized for trace calls due to high resource usage.
	nonBesuClients := make([]*execution.Client, 0, len(allClients))
	besuClients := make([]*execution.Client, 0)

	for _, c := range allClients {
		if c == primaryClient {
			continue
		}

		if c.GetClientType() == execution.BesuClient {
			besuClients = append(besuClients, c)
		} else {
			nonBesuClients = append(nonBesuClients, c)
		}
	}

	// Sort each list by priority.
	sort.Slice(nonBesuClients, func(i, j int) bool {
		return t.indexerCtx.SortClients(nonBesuClients[i], nonBesuClients[j], false)
	})
	sort.Slice(besuClients, func(i, j int) bool {
		return t.indexerCtx.SortClients(besuClients[i], besuClients[j], false)
	})

	// Build result list based on whether primaryClient is Besu or not.
	// Primary client is always included since it's the only one guaranteed to have the block.
	clients := make([]*execution.Client, 0, maxTraceClients)
	primaryIsBesu := primaryClient.GetClientType() == execution.BesuClient

	// If primary is not Besu, use it first.
	if !primaryIsBesu {
		clients = append(clients, primaryClient)
	}

	// Determine how many slots to fill before adding primary (if Besu).
	// Reserve one slot for primary if it's Besu so it's always included.
	fillLimit := maxTraceClients
	if primaryIsBesu {
		fillLimit = maxTraceClients - 1
	}

	// Add non-Besu clients.
	for _, c := range nonBesuClients {
		if len(clients) >= fillLimit {
			break
		}

		clients = append(clients, c)
	}

	// Add Besu clients (excluding primary - handled separately).
	for _, c := range besuClients {
		if len(clients) >= fillLimit {
			break
		}

		clients = append(clients, c)
	}

	// If primary is Besu, add it as the last option.
	if primaryIsBesu {
		clients = append(clients, primaryClient)
	}

	return clients
}
