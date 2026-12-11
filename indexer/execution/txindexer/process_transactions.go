package txindexer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/golang/snappy"
	"github.com/jmoiron/sqlx"
	dynssz "github.com/pk910/dynamic-ssz"
	"github.com/sirupsen/logrus"

	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/clients/execution"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
)

// Event topic signatures for token transfers
var (
	// Transfer(address indexed from, address indexed to, uint256 value)
	// Used by ERC20 and ERC721 (same signature)
	topicTransfer = common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")

	// TransferSingle(address indexed operator, address indexed from, address indexed to, uint256 id, uint256 value)
	topicTransferSingle = common.HexToHash("0xc3d58168c5ae7397731d063d5bbf3d657854427343f4c083240f7aacaa2d0f62")

	// TransferBatch(address indexed operator, address indexed from, address indexed to, uint256[] ids, uint256[] values)
	topicTransferBatch = common.HexToHash("0x4a39dc06d4c0dbc64b70af90fd698a233a518aa5d07e595d983b8c0526c8f7fb")
)

// txProcessingContext holds state for processing a block's transactions.
// This context is shared across all transactions in a block.
type txProcessingContext struct {
	ctx       context.Context
	client    *execution.Client
	indexer   *TxIndexer
	block     *BlockRef
	blockData *blockData

	// Block-level tracking of accounts and tokens (shared across all transactions)
	accounts map[common.Address]*pendingAccount
	tokens   map[common.Address]*pendingToken

	// Track sender nonces for batch update at end of block
	senderNonces map[common.Address]uint64

	// Track balance changes for this block
	// Key: (accountID << 32) | tokenID
	balanceDeltas map[uint64]*balanceDelta

	// Pending balance transfers (resolved to deltas after account IDs are set)
	pendingTransfers []*pendingBalanceTransfer

	// System deposits (withdrawals and fee recipient rewards)
	systemDeposits []*pendingSystemDeposit

	// Per-transaction results for blockdb object building (Mode Full only)
	txResults []*txProcessingResult
}

// pendingSystemDeposit represents a fee recipient reward before account IDs are resolved.
type pendingSystemDeposit struct {
	account   *pendingAccount
	amount    float64
	amountRaw []byte
}

// balanceDelta tracks cumulative balance changes for an account/token pair within a block.
type balanceDelta struct {
	accountID uint64
	tokenID   uint64
	address   common.Address
	contract  common.Address // Token contract (zero for native ETH)
	decimals  uint8
	deltaRaw  *big.Int // Positive for incoming, negative for outgoing
}

// pendingBalanceTransfer tracks a balance transfer before account IDs are resolved.
type pendingBalanceTransfer struct {
	fromAddr    common.Address
	toAddr      common.Address
	tokenAddr   common.Address // Zero address for native ETH
	amount      *big.Int
	isERC20     bool
	tokenID     uint64 // Set for token transfers (from pendingToken.id after commit)
	fromAccount *pendingAccount
	toAccount   *pendingAccount
	token       *pendingToken // nil for ETH transfers
}

// pendingAccount represents an account that may need insertion.
type pendingAccount struct {
	account       *dbtypes.ElAccount
	id            uint64          // Set from DB lookup or after insertion
	isNew         bool            // true if this account needs to be inserted
	needsLookup   bool            // true if DB lookup hasn't been performed yet
	funderAccount *pendingAccount // Reference to funder (for deferred ID resolution)
	isContract    bool            // true if known to be contract creation
}

// pendingToken represents a token that may need insertion.
type pendingToken struct {
	token           *dbtypes.ElToken
	id              uint64 // Set from DB lookup or after insertion
	isNew           bool   // true if this token needs to be inserted
	needsLookup     bool   // true if DB lookup hasn't been performed yet
	needsMetaUpdate bool   // true if existing token needs metadata update in DB
	tokenType       uint8  // Token type to apply if new
}

// txProcessingResult holds the result of processing a single transaction.
type txProcessingResult struct {
	transaction    *dbtypes.ElTransaction
	events         []*pendingTxEvent
	tokenTransfers []*pendingTokenTransfer
	fromAccount    *pendingAccount
	toAccount      *pendingAccount

	// Revert reason: reverted is set from the receipt status. revertReservedID is
	// a reserved id for a well-known EVM error (else 0); revertReason is the
	// decoded reason text for dynamic dedup (empty when not traced or none).
	reverted         bool
	revertReservedID uint32
	revertReason     string

	// Call trace data (populated in Mode Full + tracesEnabled)
	internalAggregates map[*pendingAccount]*pendingInternalAggregate
	callTraceData      []bdbtypes.FlatCallFrame // Flattened call trace for blockdb serialization

	// Frames of an EIP-8141 frame transaction, nil for every other type, and the account
	// its receipt names as having settled the fee.
	frames     []*pendingFrame
	framePayer common.Address

	// internalFromFrames marks internalAggregates as derived from a frame transaction's
	// own frames rather than from a call trace. Those come from the receipt, so they are
	// stored whether or not tracing is enabled.
	internalFromFrames bool

	// State changes data (populated in Mode Full + tracesEnabled)
	stateChangesData []bdbtypes.StateChangeAccount

	// Receipt metadata (populated in Mode Full for receipt reconstruction)
	receiptMeta *bdbtypes.ReceiptMetaData
}

// solidityPanicReasons maps Panic(uint256) codes to readable descriptions.
var solidityPanicReasons = map[uint64]string{
	0x00: "generic panic",
	0x01: "assertion failed",
	0x11: "arithmetic overflow or underflow",
	0x12: "division or modulo by zero",
	0x21: "invalid enum conversion",
	0x22: "corrupted storage byte array",
	0x31: "pop on empty array",
	0x32: "array index out of bounds",
	0x41: "memory allocation overflow",
	0x51: "call to invalid internal function",
}

// decodeRevertReason extracts a revert reason from the root call frame. It
// returns either a reserved revert_id for a well-known EVM error (the full text
// stays visible in the call-trace tab) or a reason string for dynamic dedup;
// both are empty/zero when there is no decodable reason. It decodes
// Error(string) and Panic(uint256) payloads and reduces custom errors to their
// 4-byte selector to keep the deduped reason set bounded.
func decodeRevertReason(frame bdbtypes.FlatCallFrame) (reason string, reservedID uint32) {
	out := frame.Output
	if len(out) >= 4 {
		switch binary.BigEndian.Uint32(out[:4]) {
		case 0x08c379a0: // Error(string)
			if r, err := abi.UnpackRevert(out); err == nil && r != "" {
				return truncateRevertReason(r), 0
			}
		case 0x4e487b71: // Panic(uint256)
			if len(out) >= 36 {
				code := new(big.Int).SetBytes(out[4:36])
				if code.IsUint64() {
					if desc, ok := solidityPanicReasons[code.Uint64()]; ok {
						return "Panic: " + desc, 0
					}
				}
				return "Panic(0x" + code.Text(16) + ")", 0
			}
		default: // custom error: selector only, to bound cardinality
			return "Custom(0x" + hex.EncodeToString(out[:4]) + ")", 0
		}
	}
	if frame.Error != "" {
		if id := reservedRevertID(frame.Error); id != 0 {
			return "", id
		}
		return truncateRevertReason(frame.Error), 0
	}
	return "", 0
}

// reservedRevertID maps a well-known EVM execution error to a reserved revert_id
// by substring match, or 0 if none match.
func reservedRevertID(errText string) uint32 {
	e := strings.ToLower(errText)
	switch {
	case strings.Contains(e, "out of gas"):
		return dbtypes.RevertIDOutOfGas
	case strings.Contains(e, "stack underflow"):
		return dbtypes.RevertIDStackUnderflow
	case strings.Contains(e, "invalid opcode"):
		return dbtypes.RevertIDInvalidOpcode
	}
	return 0
}

func truncateRevertReason(s string) string {
	const maxLen = 1024
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	// Revert/error strings are attacker-controlled; sanitize to valid UTF-8 so
	// the stored reason is safe to persist and render.
	return strings.ToValidUTF8(s, "?")
}

// resolveRevertID maps a decoded revert reason to a revert_id: the "unknown"
// sentinel when no reason was decoded, else a deduped el_revert_reason id. On
// error it falls back to the sentinel rather than failing the block.
func (ctx *txProcessingContext) resolveRevertID(commitCtx context.Context, dbTx *sqlx.Tx, reason string, txUid uint64) uint32 {
	if reason == "" {
		return dbtypes.RevertIDUnknown
	}
	hash := sha256.Sum256([]byte(reason))
	id, err := db.ResolveElRevertReason(commitCtx, dbTx, reason, hash[:16], txUid)
	if err != nil {
		ctx.indexer.logger.WithError(err).Warn("failed to resolve revert reason")
		return dbtypes.RevertIDUnknown
	}
	return id
}

// pendingTxEvent represents an event collected in-memory for event index
// population (DB) and blockdb storage.
type pendingTxEvent struct {
	txHash        []byte
	eventIndex    uint32
	sourceAccount *pendingAccount
	topic1        []byte // event signature (first topic, nil for anonymous events)

	// Full event data for blockdb serialization (Mode Full only)
	sourceAddr [20]byte
	topics     [][]byte // All topics (each 32 bytes)
	data       []byte   // Event data
}

// pendingInternalAggregate accumulates per-account internal-call stats for a
// single transaction. One instance per touched account; updated as the call
// tree is walked. Persisted as a single row in el_transactions_internal.
type pendingInternalAggregate struct {
	account      *pendingAccount
	inCount      uint32  // calls where account = callee (clamped to uint16 max on flush)
	outCount     uint32  // calls where account = caller (clamped to uint16 max on flush)
	callTypeMask uint16  // bits 1<<n set when account was the callee of a CALL of type n
	valueIn      float64 // sum of value when account was callee
	valueOut     float64 // sum of value when account was caller
	gasUsed      uint64  // sum of gas_used across calls involving the account
}

// pendingTokenTransfer represents a token transfer with references to its token and accounts.
type pendingTokenTransfer struct {
	transfer    *dbtypes.ElTokenTransfer
	token       *pendingToken
	fromAccount *pendingAccount
	toAccount   *pendingAccount
}

// newTxProcessingContext creates a new transaction processing context.
func newTxProcessingContext(
	ctx context.Context,
	client *execution.Client,
	indexer *TxIndexer,
	block *BlockRef,
	blockData *blockData,
) *txProcessingContext {
	return &txProcessingContext{
		ctx:              ctx,
		client:           client,
		indexer:          indexer,
		block:            block,
		blockData:        blockData,
		accounts:         make(map[common.Address]*pendingAccount, 32),
		tokens:           make(map[common.Address]*pendingToken, 16),
		senderNonces:     make(map[common.Address]uint64, 32),
		balanceDeltas:    make(map[uint64]*balanceDelta, 64),
		pendingTransfers: make([]*pendingBalanceTransfer, 0, 64),
		systemDeposits:   make([]*pendingSystemDeposit, 0, 16),
	}
}

// processTransaction processes a single transaction within the context.
// callTrace may be nil if traces are not available or not configured.
func (ctx *txProcessingContext) processTransaction(
	tx *txtypes.Transaction,
	receipt *txtypes.Receipt,
	callTrace []*exerpc.CallTraceCall,
	stateDiff *exerpc.StateDiff,
) (dbCommitCallback, error) {
	result := &txProcessingResult{
		events:         make([]*pendingTxEvent, 0, len(receipt.Logs)),
		tokenTransfers: make([]*pendingTokenTransfer, 0),
	}

	txHash := tx.Hash()

	// A transaction decoded from a client's JSON already carries the sender the node
	// reported; one decoded from the beacon block's wire bytes has it recovered here.
	from, err := tx.From(tx.ChainId())
	if err != nil {
		return nil, fmt.Errorf("resolve sender of transaction %s: %w", txHash.Hex(), err)
	}

	// 1. First ensure "from" account exists (no funder for sender)
	fromAccount := ctx.ensureAccount(from, nil, false)

	// A frame transaction addresses each of its frames separately and has no recipient
	// of its own. What To() reports for one is the first SENDER frame's target, which is
	// neither the transaction's recipient nor - when the transaction has no SENDER frame
	// and To() is therefore nil - a contract creation.
	//
	// The type alone settles that. A client that reports a frame transaction without its
	// frames leaves nothing to decode the frame content from, and reading the absent
	// recipient of one as a creation would invent a contract that was never deployed.
	isFrameTx := tx.Type() == txtypes.FrameTxType
	frameTx, _ := tx.Inner().(*txtypes.FrameTx)

	// 2. Process "to" account (funder is the "from" account)
	var toAddr common.Address
	var toAccount *pendingAccount

	// A creation is claimed only for a transaction this build read in full. One that
	// arrived without the fields its type is made of is missing its recipient along with
	// the rest - a blob or set-code transaction reports one that the type requires - so
	// its absence is no evidence of a creation, and deriving an address from it would
	// invent a contract that was never deployed.
	undecoded := undecodedTransaction(tx)
	isContractCreation := !isFrameTx && !undecoded && tx.To() == nil

	switch {
	case isFrameTx:
		// The recipient stays unset; the targets are resolved per frame below. A
		// transaction that reached here without its frames keeps none of them, which is
		// what the client reported, rather than a recipient it never had.
		if frameTx != nil {
			result.frames = ctx.resolveFrames(frameTx, receipt, fromAccount)
		}

		if extra := receipt.FrameExtra(); extra != nil {
			result.framePayer = extra.Payer
		}
	case isContractCreation:
		// Calculate contract address for contract creation
		toAddr = crypto.CreateAddress(from, tx.Nonce())
		toAccount = ctx.ensureAccount(toAddr, fromAccount, true)
	case tx.To() == nil:
		// A transaction that arrived without the fields its type is made of, its recipient
		// among them. None is recorded: the transaction is indexed with what survived.
	default:
		toAddr = *tx.To()
		toAccount = ctx.ensureAccount(toAddr, fromAccount, false)
	}

	// 3. Create transaction entity
	txValue := tx.Value()
	txNonce := tx.Nonce()

	// Track sender's highest nonce for batch update.
	//
	// EIP-8250 gives a frame transaction one nonce sequence per key it names. Only the
	// zero key aliases the sender's ordinary account nonce; any other key sequences the
	// transaction in a domain of its own, and recording that sequence as an account
	// nonce would corrupt the account index. A frame transaction that arrived without
	// its frames does not say which of the two it is, so it is left out either way.
	if !isFrameTx || (frameTx != nil && frameTx.UsesLegacyNonce()) {
		if existingNonce, exists := ctx.senderNonces[from]; !exists || txNonce > existingNonce {
			ctx.senderNonces[from] = txNonce
		}
	}

	// Calculate gas prices in Gwei (1 Gwei = 10^9 wei)
	gasPrice := weiToFloat(tx.GasPrice(), 9)
	tipPrice := 0.0
	if tx.GasTipCap() != nil {
		tipPrice = weiToFloat(tx.GasTipCap(), 9)
	}

	// Effective gas price from receipt (actual price paid)
	effGasPrice := 0.0
	if receipt.EffectiveGasPrice != nil {
		effGasPrice = weiToFloat(receipt.EffectiveGasPrice, 9)
	}

	// Count blobs (EIP-4844)
	blobCount := uint32(len(tx.BlobHashes()))

	// Extract method ID (first 4 bytes of tx data)
	var methodID []byte
	if len(tx.Data()) >= 4 {
		methodID = tx.Data()[:4]
	}

	txType := tx.Type()
	if isContractCreation {
		txType |= dbtypes.ElTxFlagCreate
	}

	result.transaction = &dbtypes.ElTransaction{
		TxUid:       ctx.block.BlockUID<<16 | uint64(receipt.TransactionIndex),
		BlockUid:    ctx.block.BlockUID,
		TxHash:      txHash[:],
		FromID:      fromAccount.id,
		Nonce:       dbtypes.ElNonce(txNonce),
		Amount:      weiToFloat(txValue, 18), // ETH uses 18 decimals
		AmountRaw:   txValue.Bytes(),
		MethodID:    methodID,
		GasLimit:    tx.Gas(),
		GasUsed:     receipt.GasUsed,
		GasPrice:    gasPrice,
		TipPrice:    tipPrice,
		BlobCount:   blobCount,
		BlockNumber: receipt.BlockNumber.Uint64(),
		TxType:      txType,
		EffGasPrice: effGasPrice,
	}
	result.reverted = receipt.Status == 0

	// A frame transaction has no revert of its own: it reaches the chain only once its
	// validation frames succeed, so a receipt status of failure means that frames within it
	// failed. The row keeps how many, which is the only part of the per-frame results the
	// list pages have.
	if isFrameTx {
		result.revertReason = frameFailureSummary(result.frames)
	}

	// Store pending accounts for resolving IDs at commit time
	result.fromAccount = fromAccount
	result.toAccount = toAccount

	// Track ETH transfer for balance updates (only if successful and value > 0).
	// A frame transaction moves value per frame rather than once, so each frame that
	// carried value and durably succeeded contributes its own transfer.
	if isFrameTx {
		for _, frame := range result.frames {
			if !frame.succeeded() || frame.value.Sign() == 0 || frame.toAccount == nil {
				continue
			}

			ctx.pendingTransfers = append(ctx.pendingTransfers, &pendingBalanceTransfer{
				fromAddr:    from,
				toAddr:      frame.target,
				tokenAddr:   common.Address{}, // Zero address = native ETH
				amount:      frame.value,
				isERC20:     false,
				tokenID:     0, // Native ETH
				fromAccount: fromAccount,
				toAccount:   frame.toAccount,
				token:       nil,
			})
		}
	} else if receipt.Status == 1 && txValue.Sign() > 0 {
		ctx.pendingTransfers = append(ctx.pendingTransfers, &pendingBalanceTransfer{
			fromAddr:    from,
			toAddr:      toAddr,
			tokenAddr:   common.Address{}, // Zero address = native ETH
			amount:      txValue,
			isERC20:     false,
			tokenID:     0, // Native ETH
			fromAccount: fromAccount,
			toAccount:   toAccount,
			token:       nil,
		})
	}

	// Track tx fee deduction from sender (fee is always paid regardless of tx success)
	// Fee = gasUsed * effectiveGasPrice
	var effectiveGasPrice *big.Int
	if receipt.EffectiveGasPrice != nil {
		effectiveGasPrice = receipt.EffectiveGasPrice
	} else {
		effectiveGasPrice = tx.GasPrice() // Fallback for legacy transactions
	}
	txFeeWei := new(big.Int).Mul(
		big.NewInt(int64(receipt.GasUsed)),
		effectiveGasPrice,
	)

	// The fee comes out of whoever settled it. A frame transaction names that account on
	// its receipt, and for a sponsored transaction - the reason the field exists - it is
	// a paymaster rather than the sender.
	feeAddr := from
	feeAccount := fromAccount

	if extra := receipt.FrameExtra(); extra != nil && extra.Payer != (common.Address{}) {
		feeAddr = extra.Payer
		feeAccount = ctx.ensureAccount(feeAddr, nil, false)
	}

	if txFeeWei.Sign() > 0 {
		ctx.pendingTransfers = append(ctx.pendingTransfers, &pendingBalanceTransfer{
			fromAddr:    feeAddr,
			toAddr:      common.Address{}, // No receiver - fee goes to validator/burned
			tokenAddr:   common.Address{}, // Native ETH
			amount:      txFeeWei,
			isERC20:     false,
			tokenID:     0, // Native ETH
			fromAccount: feeAccount,
			toAccount:   nil, // nil indicates fee-only deduction
			token:       nil,
		})
	}

	// 4. Process events (logs)
	txPos := uint32(receipt.TransactionIndex)
	for i, log := range receipt.Logs {
		event := ctx.processEvent(uint32(i), log, fromAccount)
		result.events = append(result.events, event)

		// 5. Check for token transfers
		transfers := ctx.detectTokenTransfers(uint32(i), txPos, log, fromAccount)
		result.tokenTransfers = append(result.tokenTransfers, transfers...)
	}

	// 6. Process call trace if available (Mode Full + tracesEnabled)
	framesTraced := false

	if len(callTrace) > 0 {
		if isFrameTx {
			callTrace = frameTraceRoots(result.frames, from, callTrace)
			framesTraced = correlateFrameTrace(result.frames, callTrace)
		}

		callTraceData, aggregates := ctx.processCallTrace(callTrace, fromAccount)

		if !isFrameTx || framesTraced {
			result.callTraceData = callTraceData
			result.internalAggregates = aggregates
		} else {
			// The trace says nothing about the frames it was asked about. Keeping it
			// would show a call the transaction never made.
			ctx.indexer.logger.WithFields(logrus.Fields{
				"txHash": txHash.Hex(),
				"frames": len(result.frames),
				"roots":  len(callTrace),
			}).Debug("call trace does not decompose into the transaction's frames, discarding it")
		}
	}

	// A frame transaction's frames always come from its receipt, so its account activity
	// reads the same whether or not tracing runs and whichever client served the trace.
	// The trace adds only the calls made from within the frames.
	if isFrameTx {
		result.internalAggregates = mergeInternalAggregates(
			result.internalAggregates,
			ctx.aggregateFrames(result.frames, fromAccount),
		)
		result.internalFromFrames = true
	}

	// Decode the revert reason from the root call frame (index 0 = depth 0).
	// Only available when traces were collected; otherwise the reason stays empty
	// and the tx maps to the "unknown" sentinel at commit time. A frame transaction's
	// reason is its frame failure summary, set above.
	if result.reverted && !isFrameTx && len(result.callTraceData) > 0 {
		result.revertReason, result.revertReservedID = decodeRevertReason(result.callTraceData[0])
	}

	// 7. Process state diffs (storage changes) if available (Mode Full + tracesEnabled)
	if stateDiff != nil {
		result.stateChangesData = convertStateDiffToStateChanges(stateDiff)
	}

	// 8. Collect receipt metadata (Mode Full, for receipt reconstruction)
	if ctx.indexer.mode == ModeFull {
		meta := &bdbtypes.ReceiptMetaData{
			Version:           bdbtypes.ReceiptMetaVersion1,
			Status:            uint8(receipt.Status),
			TxType:            tx.Type(),
			CumulativeGasUsed: receipt.CumulativeGasUsed,
			GasUsed:           receipt.GasUsed,
			BlobGasUsed:       receipt.BlobGasUsed,
		}

		if receipt.EffectiveGasPrice != nil {
			meta.EffectiveGasPrice.SetFromBig(receipt.EffectiveGasPrice)
		}

		// Compute and store logsBloom from the receipt's bloom filter
		copy(meta.LogsBloom[:], receipt.Bloom[:])

		copy(meta.From[:], from.Bytes())
		copy(meta.To[:], toAddr.Bytes())

		if isContractCreation {
			meta.HasContractAddr = true
			copy(meta.ContractAddress[:], receipt.ContractAddress.Bytes())
		}

		result.receiptMeta = meta
	}

	// Update block stats
	ctx.blockData.Stats.transactions++
	ctx.blockData.Stats.events += uint32(len(result.events))
	ctx.blockData.Stats.transfers += uint32(len(result.tokenTransfers))

	// Store result for blockdb object building (Mode Full)
	if ctx.indexer.mode == ModeFull {
		ctx.txResults = append(ctx.txResults, result)
	}

	// Return commit callback
	return func(commitCtx context.Context, dbTx *sqlx.Tx) error {
		return ctx.commitTransaction(commitCtx, dbTx, result)
	}, nil
}

// ensureAccount ensures an account is tracked for later batch resolution.
// This does NOT query the database - it only creates a pending entry.
// The actual DB lookup and ID resolution happens in resolveAccountsFromDB.
// For new accounts, isContract determines behavior:
// - If true (contract creation tx): account is marked as contract without checking
// - If false: checks eth_getCode to determine if address is a contract (deferred)
// funderAccount can be nil for accounts that don't have a known funder.
func (ctx *txProcessingContext) ensureAccount(
	address common.Address,
	funderAccount *pendingAccount,
	isContract bool,
) *pendingAccount {
	// Check if already tracked in this block
	if pending, exists := ctx.accounts[address]; exists {
		return pending
	}

	// Create pending account entry - DB lookup will be done in batch later
	pending := &pendingAccount{
		account: &dbtypes.ElAccount{
			Address:    address[:],
			FunderID:   0, // Will be resolved after batch lookup
			Funded:     ctx.block.BlockUID,
			IsContract: isContract,
		},
		id:            0,             // Will be set from DB lookup or after insertion
		isNew:         false,         // Will be determined after batch lookup
		needsLookup:   true,          // Mark for batch resolution
		funderAccount: funderAccount, // Store reference for deferred ID resolution
		isContract:    isContract,    // Store for later contract check if needed
	}

	ctx.accounts[address] = pending
	return pending
}

// fetchAddressCode returns the code deployed at an address, nil if there is none or it cannot be fetched.
func (ctx *txProcessingContext) fetchAddressCode(address common.Address) []byte {
	ethClient := ctx.client.GetRPCClient().GetEthClient()
	if ethClient == nil {
		return nil
	}

	code, err := ethClient.CodeAt(ctx.ctx, address, nil)
	if err != nil {
		return nil
	}

	return code
}

// ensureToken ensures a token is tracked for later batch resolution.
// This does NOT query the database - it only creates a pending entry.
// The actual DB lookup and ID resolution happens in resolveTokensFromDB.
// tokenType specifies the token standard (ERC20=1, ERC721=2, ERC1155=3).
func (ctx *txProcessingContext) ensureToken(address common.Address, tokenType uint8) *pendingToken {
	// Check if already tracked in this block
	if pending, exists := ctx.tokens[address]; exists {
		return pending
	}

	// Create pending token entry - DB lookup will be done in batch later
	pending := &pendingToken{
		token: &dbtypes.ElToken{
			Contract:  address[:],
			TokenType: tokenType,
			Name:      "",
			Symbol:    "",
			Decimals:  0, // Will be fetched from metadata or defaulted based on flags
		},
		id:          0,         // Will be set from DB lookup or after insertion
		isNew:       false,     // Will be determined after batch lookup
		needsLookup: true,      // Mark for batch resolution
		tokenType:   tokenType, // Store for later use if new
	}

	ctx.tokens[address] = pending
	return pending
}

// resolveAccountsFromDB performs batch lookup of all pending accounts and resolves their IDs.
// This should be called after all transactions in a block have been processed.
func (ctx *txProcessingContext) resolveAccountsFromDB() error {
	// Collect all addresses that need lookup
	addresses := make([][]byte, 0, len(ctx.accounts))
	for addr, pending := range ctx.accounts {
		if pending.needsLookup {
			addresses = append(addresses, addr[:])
		}
	}

	if len(addresses) == 0 {
		return nil
	}

	// Batch lookup all accounts from DB
	existingAccounts, err := db.GetElAccountsByAddresses(ctx.ctx, addresses)
	if err != nil {
		return fmt.Errorf("failed to batch lookup accounts: %w", err)
	}

	// Process each pending account
	for addr, pending := range ctx.accounts {
		if !pending.needsLookup {
			continue
		}
		pending.needsLookup = false

		// Check if account exists in DB
		key := fmt.Sprintf("%x", addr[:])
		if existing, found := existingAccounts[key]; found {
			// Account exists - use existing data
			pending.account = existing
			pending.id = existing.ID
			pending.isNew = false
		} else {
			// New account - check if it's a contract (if not already known)
			if !pending.isContract {
				code := ctx.fetchAddressCode(addr)
				if _, _, delegated := utils.ParseDelegationCode(code); delegated {
					pending.account.Delegation = code
				} else {
					pending.account.IsContract = len(code) > 0
				}
			}
			pending.isNew = true
		}
	}

	// Second pass: resolve funder IDs now that we know which accounts exist
	for _, pending := range ctx.accounts {
		if pending.isNew && pending.funderAccount != nil {
			pending.account.FunderID = pending.funderAccount.id
		}
	}

	return nil
}

// metadataRefreshInterval is the duration after which token metadata should be re-fetched.
const metadataRefreshInterval = 7 * 24 * 60 * 60 // 7 days in seconds

// resolveTokensFromDB performs batch lookup of all pending tokens and resolves their IDs.
// This should be called after all transactions in a block have been processed.
// For existing tokens, it also checks if metadata needs to be re-fetched (stale or never loaded).
func (ctx *txProcessingContext) resolveTokensFromDB() error {
	// Collect all contract addresses that need lookup
	contracts := make([][]byte, 0, len(ctx.tokens))
	for addr, pending := range ctx.tokens {
		if pending.needsLookup {
			contracts = append(contracts, addr[:])
		}
	}

	if len(contracts) == 0 {
		return nil
	}

	// Batch lookup all tokens from DB
	existingTokens, err := db.GetElTokensByContracts(ctx.ctx, contracts)
	if err != nil {
		return fmt.Errorf("failed to batch lookup tokens: %w", err)
	}

	now := uint64(time.Now().Unix())

	// Process each pending token
	for addr, pending := range ctx.tokens {
		if !pending.needsLookup {
			continue
		}
		pending.needsLookup = false

		// Check if token exists in DB
		key := fmt.Sprintf("%x", addr[:])
		if existing, found := existingTokens[key]; found {
			// Token exists - use existing data
			pending.token = existing
			pending.id = existing.ID
			pending.isNew = false

			// Check if metadata needs refresh:
			// 1. Metadata flag not set (never successfully loaded)
			// 2. NameSynced timestamp is older than 7 days
			needsRefresh := false
			if existing.Flags&dbtypes.TokenFlagMetadataLoaded == 0 {
				needsRefresh = true
			} else if existing.NameSynced > 0 && now-existing.NameSynced > metadataRefreshInterval {
				needsRefresh = true
			}

			if needsRefresh {
				// Re-fetch metadata from network
				ctx.indexer.fetchTokenMetadata(ctx.ctx, pending.token)
				pending.needsMetaUpdate = true
			}
		} else {
			// New token - fetch metadata from network
			ctx.indexer.fetchTokenMetadata(ctx.ctx, pending.token)
			pending.isNew = true
		}
	}

	return nil
}

// processEvent collects event data for the event index (DB) and blockdb storage.
func (ctx *txProcessingContext) processEvent(
	index uint32,
	log *txtypes.Log,
	funderAccount *pendingAccount,
) *pendingTxEvent {
	// Ensure source account exists
	sourceAccount := ctx.ensureAccount(log.Address, funderAccount, false)

	var topic1 []byte
	if len(log.Topics) > 0 {
		topic1 = log.Topics[0][:]
	}

	event := &pendingTxEvent{
		txHash:        log.TxHash[:],
		eventIndex:    index,
		sourceAccount: sourceAccount,
		topic1:        topic1,
	}

	// Collect full event data for blockdb serialization (Mode Full only)
	if ctx.indexer.mode == ModeFull {
		copy(event.sourceAddr[:], log.Address[:])
		event.topics = make([][]byte, len(log.Topics))
		for i, t := range log.Topics {
			topic := make([]byte, 32)
			copy(topic, t[:])
			event.topics[i] = topic
		}
		event.data = make([]byte, len(log.Data))
		copy(event.data, log.Data)
	}

	return event
}

// detectTokenTransfers checks if a log represents a token transfer.
func (ctx *txProcessingContext) detectTokenTransfers(
	eventIndex uint32,
	txPos uint32,
	log *txtypes.Log,
	funderAccount *pendingAccount,
) []*pendingTokenTransfer {
	if len(log.Topics) == 0 {
		return nil
	}

	topic0 := log.Topics[0]
	transfers := make([]*pendingTokenTransfer, 0)

	switch topic0 {
	case topicTransfer:
		// ERC20 or ERC721 Transfer
		transfer := ctx.parseERC20or721Transfer(eventIndex, txPos, log, funderAccount)
		if transfer != nil {
			transfers = append(transfers, transfer)
		}

	case topicTransferSingle:
		// ERC1155 TransferSingle
		transfer := ctx.parseERC1155TransferSingle(eventIndex, txPos, log, funderAccount)
		if transfer != nil {
			transfers = append(transfers, transfer)
		}

	case topicTransferBatch:
		// ERC1155 TransferBatch
		batchTransfers := ctx.parseERC1155TransferBatch(eventIndex, txPos, log, funderAccount)
		transfers = append(transfers, batchTransfers...)
	}

	return transfers
}

// parseERC20or721Transfer parses ERC20 or ERC721 Transfer event.
// ERC20: Transfer(address indexed from, address indexed to, uint256 value) - value in data
// ERC721: Transfer(address indexed from, address indexed to, uint256 indexed tokenId) - tokenId in topic3
func (ctx *txProcessingContext) parseERC20or721Transfer(
	eventIndex uint32,
	txPos uint32,
	log *txtypes.Log,
	funderAccount *pendingAccount,
) *pendingTokenTransfer {
	// Need at least 3 topics for ERC20/721
	if len(log.Topics) < 3 {
		return nil
	}

	from := common.BytesToAddress(log.Topics[1][:])
	to := common.BytesToAddress(log.Topics[2][:])

	// Ensure accounts exist
	fromAccount := ctx.ensureAccount(from, funderAccount, false)
	toAccount := ctx.ensureAccount(to, fromAccount, false)

	var tokenType uint8
	var amount *big.Int
	var tokenIndex []byte

	if len(log.Topics) >= 4 {
		// ERC721: tokenId is in topic3
		tokenType = dbtypes.TokenTypeERC721
		amount = big.NewInt(1)
		tokenIndex = log.Topics[3][:]
	} else if len(log.Data) >= 32 {
		// ERC20: value is in data
		tokenType = dbtypes.TokenTypeERC20
		amount = new(big.Int).SetBytes(log.Data[:32])
	} else {
		return nil
	}

	return ctx.createTokenTransfer(eventIndex, txPos, log.Address, tokenType, fromAccount, toAccount, amount, tokenIndex)
}

// parseERC1155TransferSingle parses ERC1155 TransferSingle event.
// TransferSingle(address indexed operator, address indexed from, address indexed to, uint256 id, uint256 value)
func (ctx *txProcessingContext) parseERC1155TransferSingle(
	eventIndex uint32,
	txPos uint32,
	log *txtypes.Log,
	funderAccount *pendingAccount,
) *pendingTokenTransfer {
	// Need 4 topics and at least 64 bytes of data
	if len(log.Topics) < 4 || len(log.Data) < 64 {
		return nil
	}

	from := common.BytesToAddress(log.Topics[2][:])
	to := common.BytesToAddress(log.Topics[3][:])

	// Ensure accounts exist
	fromAccount := ctx.ensureAccount(from, funderAccount, false)
	toAccount := ctx.ensureAccount(to, fromAccount, false)

	tokenIndex := log.Data[:32]
	amount := new(big.Int).SetBytes(log.Data[32:64])

	return ctx.createTokenTransfer(eventIndex, txPos, log.Address, dbtypes.TokenTypeERC1155, fromAccount, toAccount, amount, tokenIndex)
}

// parseERC1155TransferBatch parses ERC1155 TransferBatch event.
// TransferBatch(address indexed operator, address indexed from, address indexed to, uint256[] ids, uint256[] values)
func (ctx *txProcessingContext) parseERC1155TransferBatch(
	eventIndex uint32,
	txPos uint32,
	log *txtypes.Log,
	funderAccount *pendingAccount,
) []*pendingTokenTransfer {
	// Need 4 topics and data for arrays
	if len(log.Topics) < 4 || len(log.Data) < 128 {
		return nil
	}

	from := common.BytesToAddress(log.Topics[2][:])
	to := common.BytesToAddress(log.Topics[3][:])

	// Ensure accounts exist
	fromAccount := ctx.ensureAccount(from, funderAccount, false)
	toAccount := ctx.ensureAccount(to, fromAccount, false)

	// Parse dynamic arrays from data
	// Data layout: offset_ids (32) | offset_values (32) | ids_length | ids... | values_length | values...
	//
	// Every word below is contract-controlled. Each bound is therefore checked by
	// subtracting from the payload length instead of adding to an offset or
	// length: the additions wrap for crafted words, which would let the slice
	// expressions below run off the end of the buffer.
	dataLen := uint64(len(log.Data)) // >= 128, checked above

	idsOffset, ok := abiWordToUint64(log.Data[:32])
	if !ok {
		return nil
	}

	valuesOffset, ok := abiWordToUint64(log.Data[32:64])
	if !ok {
		return nil
	}

	// each array head must leave room for its own length word
	if idsOffset > dataLen-32 || valuesOffset > dataLen-32 {
		return nil
	}

	idsLength, ok := abiWordToUint64(log.Data[idsOffset : idsOffset+32])
	if !ok {
		return nil
	}

	valuesLength, ok := abiWordToUint64(log.Data[valuesOffset : valuesOffset+32])
	if !ok {
		return nil
	}

	if idsLength != valuesLength || idsLength == 0 {
		return nil
	}

	// Verify we have enough data: bound the element count by the words actually
	// present after each length word, so the loop below stays inside log.Data
	// and the allocation stays proportional to the log we were given.
	if idsLength > (dataLen-idsOffset-32)/32 || valuesLength > (dataLen-valuesOffset-32)/32 {
		return nil
	}

	transfers := make([]*pendingTokenTransfer, 0, idsLength)
	for i := uint64(0); i < idsLength; i++ {
		idStart := idsOffset + 32 + (i * 32)
		valueStart := valuesOffset + 32 + (i * 32)

		tokenIndex := log.Data[idStart : idStart+32]
		amount := new(big.Int).SetBytes(log.Data[valueStart : valueStart+32])

		// Use eventIndex + sub-index for batch transfers
		subIndex := eventIndex<<16 | uint32(i)
		transfer := ctx.createTokenTransfer(subIndex, txPos, log.Address, dbtypes.TokenTypeERC1155, fromAccount, toAccount, amount, tokenIndex)
		if transfer != nil {
			transfers = append(transfers, transfer)
		}
	}

	return transfers
}

// abiWordToUint64 reads a 32-byte ABI word as a uint64. Words whose value does
// not fit are rejected rather than truncated: truncation would turn an
// out-of-range offset or length into a plausible one and let malformed data
// through as if it were valid. A value fits exactly when the leading 24 bytes
// are zero, so no big.Int is needed on this per-log path.
func abiWordToUint64(word []byte) (uint64, bool) {
	if len(word) != 32 {
		return 0, false
	}

	for _, b := range word[:24] {
		if b != 0 {
			return 0, false
		}
	}

	return binary.BigEndian.Uint64(word[24:]), true
}

// createTokenTransfer creates a pending token transfer, ensuring the token exists.
func (ctx *txProcessingContext) createTokenTransfer(
	eventIndex uint32,
	txPos uint32,
	tokenAddress common.Address,
	tokenType uint8,
	fromAccount, toAccount *pendingAccount,
	amount *big.Int,
	tokenIndex []byte,
) *pendingTokenTransfer {
	// Get or create token with type (always returns a pendingToken)
	pendingToken := ctx.ensureToken(tokenAddress, tokenType)

	// Determine decimals based on metadata status
	decimals := pendingToken.token.Decimals
	if pendingToken.token.Flags&dbtypes.TokenFlagMetadataLoaded == 0 {
		// Metadata not loaded yet, apply defaults based on token type
		if tokenType == dbtypes.TokenTypeERC20 {
			decimals = 18
		}
		// NFTs (ERC721/ERC1155) stay at 0 when metadata not loaded
	}
	// If metadata IS loaded, use the actual decimals value (even if 0)

	transfer := &dbtypes.ElTokenTransfer{
		TxUid:      0, // Will be set in commit from result.transaction.TxUid
		TxIdx:      eventIndex,
		TokenID:    0, // Will be set in commit from pendingToken.id
		TokenType:  tokenType,
		TokenIndex: tokenIndex,
		FromID:     fromAccount.id,
		ToID:       toAccount.id,
		Amount:     weiToFloat(amount, decimals),
		AmountRaw:  amount.Bytes(),
	}

	// Track ERC20 transfers for balance updates
	if tokenType == dbtypes.TokenTypeERC20 && amount.Sign() > 0 {
		ctx.pendingTransfers = append(ctx.pendingTransfers, &pendingBalanceTransfer{
			fromAddr:    common.BytesToAddress(fromAccount.account.Address),
			toAddr:      common.BytesToAddress(toAccount.account.Address),
			tokenAddr:   tokenAddress,
			amount:      new(big.Int).Set(amount), // Copy to avoid mutation
			isERC20:     true,
			tokenID:     0, // Will be resolved from pendingToken.id after commit
			fromAccount: fromAccount,
			toAccount:   toAccount,
			token:       pendingToken,
		})
	}

	return &pendingTokenTransfer{
		transfer:    transfer,
		token:       pendingToken,
		fromAccount: fromAccount,
		toAccount:   toAccount,
	}
}

// weiToFloat converts a big.Int amount to float64, dividing by 10^decimals.
func weiToFloat(amount *big.Int, decimals uint8) float64 {
	if amount == nil || amount.Sign() == 0 {
		return 0
	}

	// Convert to float and divide by 10^decimals
	amountFloat := new(big.Float).SetInt(amount)
	divisor := new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	result, _ := new(big.Float).Quo(amountFloat, divisor).Float64()
	return result
}

// getAccountNonceUpdates returns accounts that need their last_nonce and last_block_uid updated.
// Note: This must be called after accounts have been inserted (so IDs are resolved).
func (ctx *txProcessingContext) getAccountNonceUpdates() []*dbtypes.ElAccount {
	accounts := make([]*dbtypes.ElAccount, 0, len(ctx.senderNonces))
	for addr, nonce := range ctx.senderNonces {
		pending, exists := ctx.accounts[addr]
		if !exists || pending.id == 0 {
			continue // Skip if account not found or ID not resolved
		}
		accounts = append(accounts, &dbtypes.ElAccount{
			ID:           pending.id,
			LastNonce:    nonce,
			LastBlockUid: ctx.block.BlockUID,
		})
	}
	return accounts
}

// buildBalanceDeltas converts pending transfers into balance deltas.
// This must be called after all commit callbacks have run (account/token IDs are resolved).
func (ctx *txProcessingContext) buildBalanceDeltas() {
	for _, transfer := range ctx.pendingTransfers {
		// Skip if from account ID is not resolved
		if transfer.fromAccount == nil || transfer.fromAccount.id == 0 {
			continue
		}

		var tokenID uint64
		var decimals uint8
		var contract common.Address

		if transfer.token != nil {
			// ERC20 token transfer
			tokenID = transfer.token.id
			decimals = transfer.token.token.Decimals
			contract = transfer.tokenAddr
		} else {
			// Native ETH transfer
			tokenID = 0
			decimals = 18
			contract = common.Address{}
		}

		// Track outgoing from sender
		ctx.trackBalanceChange(
			transfer.fromAccount.id,
			tokenID,
			transfer.fromAddr,
			contract,
			decimals,
			transfer.amount,
			false, // outgoing
		)

		// Track incoming to receiver (skip for fee-only deductions where toAccount is nil)
		if transfer.toAccount != nil && transfer.toAccount.id != 0 {
			ctx.trackBalanceChange(
				transfer.toAccount.id,
				tokenID,
				transfer.toAddr,
				contract,
				decimals,
				transfer.amount,
				true, // incoming
			)
		}
	}
}

// trackBalanceChange records a balance change for an account/token pair.
// This accumulates changes within the block - multiple transfers to/from the same account
// are combined into a single delta.
// Note: accountID must be resolved before calling this method.
func (ctx *txProcessingContext) trackBalanceChange(
	accountID uint64,
	tokenID uint64,
	address common.Address,
	contract common.Address,
	decimals uint8,
	amount *big.Int,
	isIncoming bool,
) {
	if accountID == 0 || amount == nil || amount.Sign() == 0 {
		return
	}

	key := (accountID << 32) | tokenID

	delta, exists := ctx.balanceDeltas[key]
	if !exists {
		delta = &balanceDelta{
			accountID: accountID,
			tokenID:   tokenID,
			address:   address,
			contract:  contract,
			decimals:  decimals,
			deltaRaw:  big.NewInt(0),
		}
		ctx.balanceDeltas[key] = delta
	}

	if isIncoming {
		delta.deltaRaw.Add(delta.deltaRaw, amount)
	} else {
		delta.deltaRaw.Sub(delta.deltaRaw, amount)
	}
}

// getBalanceUpdates returns balance updates to commit and lookup requests to queue.
// This processes the accumulated deltas and determines which balances to update.
// Only updates balances if the block's timestamp > existing balance's Updated timestamp.
// Note: Must be called after accounts and tokens have been inserted (IDs resolved).
func (ctx *txProcessingContext) getBalanceUpdates() ([]*dbtypes.ElBalance, []*BalanceLookupRequest) {
	const maxBalanceUpdatesPerBlock = 100

	if len(ctx.balanceDeltas) == 0 {
		return nil, nil
	}

	blockTime := ctx.indexer.indexerCtx.ChainState.SlotToTime(ctx.block.Slot)
	blockTimestamp := uint64(blockTime.Unix())

	updates := make([]*dbtypes.ElBalance, 0, len(ctx.balanceDeltas))
	lookupRequests := make([]*BalanceLookupRequest, 0, len(ctx.balanceDeltas))

	count := 0
	for _, delta := range ctx.balanceDeltas {
		if count >= maxBalanceUpdatesPerBlock {
			break
		}

		// Check if balance exists in DB
		existingBalance, err := db.GetElBalance(ctx.ctx, delta.accountID, delta.tokenID)
		isNew := err != nil || existingBalance == nil

		if isNew {
			// Create new balance entry with delta as initial value (only if positive)
			if delta.deltaRaw.Sign() > 0 {
				updates = append(updates, &dbtypes.ElBalance{
					AccountID:  delta.accountID,
					TokenID:    delta.tokenID,
					Balance:    weiToFloat(delta.deltaRaw, delta.decimals),
					BalanceRaw: delta.deltaRaw.Bytes(),
					Updated:    0, // 0 = not RPC verified, delta-based
				})
				count++
			}

			// Queue for full RPC lookup to verify
			lookupRequests = append(lookupRequests, &BalanceLookupRequest{
				AccountID: delta.accountID,
				TokenID:   delta.tokenID,
				Address:   delta.address,
				Contract:  delta.contract,
				Decimals:  delta.decimals,
				Priority:  LowPriority,
			})
		} else {
			// Only update if block is newer than last update (or if never RPC-verified)
			if existingBalance.Updated > blockTimestamp && existingBalance.Updated != 0 {
				continue
			}

			// Apply delta to existing balance
			currentRaw := new(big.Int).SetBytes(existingBalance.BalanceRaw)
			newRaw := new(big.Int).Add(currentRaw, delta.deltaRaw)

			// Don't allow negative balances - floor at 0
			if newRaw.Sign() < 0 {
				newRaw = big.NewInt(0)
			}

			updates = append(updates, &dbtypes.ElBalance{
				AccountID:  delta.accountID,
				TokenID:    delta.tokenID,
				Balance:    weiToFloat(newRaw, delta.decimals),
				BalanceRaw: newRaw.Bytes(),
				Updated:    0, // 0 = delta-based, not RPC verified
			})
			count++
		}
	}

	return updates, lookupRequests
}

// commitTransaction commits the transaction processing result to the database.
// commitCtx is the dedicated commit-phase context, independent of earlier phases.
func (ctx *txProcessingContext) commitTransaction(commitCtx context.Context, dbTx *sqlx.Tx, result *txProcessingResult) error {
	// 1. Insert new accounts and get their IDs (collect from block-level map, only new ones)
	for _, pending := range ctx.accounts {
		if pending.isNew {
			id, err := db.InsertElAccount(commitCtx, dbTx, pending.account)
			if err != nil {
				return err
			}
			pending.id = id
			pending.account.ID = id
			pending.isNew = false // Mark as inserted to avoid duplicates
		}
	}

	// 2. Insert new tokens and get their IDs, or update existing tokens with refreshed metadata
	for _, pending := range ctx.tokens {
		if pending.isNew {
			id, err := db.InsertElToken(commitCtx, dbTx, pending.token)
			if err != nil {
				return err
			}
			pending.id = id
			pending.isNew = false // Mark as inserted to avoid duplicates
		} else if pending.needsMetaUpdate {
			// Update existing token with refreshed metadata
			if err := db.UpdateElToken(commitCtx, dbTx, pending.token); err != nil {
				return err
			}
			pending.needsMetaUpdate = false // Mark as updated to avoid duplicates
		}
	}

	// 3. Insert transaction (resolve account IDs now that they're set)
	if result.transaction != nil {
		result.transaction.FromID = result.fromAccount.id

		// A transaction that addresses more than one recipient has none of its own, and
		// keeps the id 0 that no account carries. Its targets are reachable through its
		// frames and through the per-account rows written below.
		if result.toAccount != nil {
			result.transaction.ToID = result.toAccount.id
		}

		// Resolve the revert reason to a revert_id. Well-known EVM errors use a
		// reserved id directly; other reverts dedup into el_revert_reason; reverts
		// with no decoded reason map to the "unknown" sentinel.
		if result.reverted {
			if result.revertReservedID != 0 {
				result.transaction.RevertID = result.revertReservedID
			} else {
				result.transaction.RevertID = ctx.resolveRevertID(commitCtx, dbTx, result.revertReason, result.transaction.TxUid)
			}
		}

		// event_count is the badge count for the events tab; full event data
		// lives in blockdb (no separate searchable index table).
		eventCount := len(result.events)
		if eventCount > 32767 { // clamp to SMALLINT range
			eventCount = 32767
		}
		result.transaction.EventCount = uint16(eventCount)

		if err := db.InsertElTransactions(commitCtx, dbTx, []*dbtypes.ElTransaction{result.transaction}); err != nil {
			return err
		}
	}

	// 4. Insert token transfers with resolved token and account IDs
	if len(result.tokenTransfers) > 0 {
		transfers := make([]*dbtypes.ElTokenTransfer, 0, len(result.tokenTransfers))
		for _, pt := range result.tokenTransfers {
			// Set tx_uid from result
			if result.transaction != nil {
				pt.transfer.TxUid = result.transaction.TxUid
			}

			// Resolve token ID from pendingToken (always set now)
			pt.transfer.TokenID = pt.token.id

			// Resolve account IDs
			pt.transfer.FromID = pt.fromAccount.id
			pt.transfer.ToID = pt.toAccount.id

			transfers = append(transfers, pt.transfer)
		}

		if len(transfers) > 0 {
			if err := db.InsertElTokenTransfers(commitCtx, dbTx, transfers); err != nil {
				return err
			}
		}
	}

	// 6. Insert per-account internal-tx aggregates.
	// One row per touched account regardless of how many sub-calls involved it.
	//
	// Call-trace aggregates exist only where tracing runs. A frame transaction's come
	// from its receipt, so they are written wherever the transaction itself is - without
	// them a frame transaction would appear on no address page but its sender's.
	tracesAvailable := ctx.indexer.mode == ModeFull && utils.Config.ExecutionIndexer.TracesEnabled
	if len(result.internalAggregates) > 0 && (result.internalFromFrames || tracesAvailable) {
		internalEntries := make([]*dbtypes.ElTransactionInternal, 0, len(result.internalAggregates))
		for _, agg := range result.internalAggregates {
			inCount := agg.inCount
			if inCount > 32767 {
				inCount = 32767 // clamp to SMALLINT max (postgres int2 is signed)
			}
			outCount := agg.outCount
			if outCount > 32767 {
				outCount = 32767
			}
			internalEntries = append(internalEntries, &dbtypes.ElTransactionInternal{
				TxUid:        result.transaction.TxUid,
				AccountID:    agg.account.id,
				InCount:      uint16(inCount),
				OutCount:     uint16(outCount),
				CallTypeMask: agg.callTypeMask,
				ValueIn:      agg.valueIn,
				ValueOut:     agg.valueOut,
				GasUsed:      agg.gasUsed,
			})
		}

		if err := db.InsertElTransactionsInternal(commitCtx, dbTx, internalEntries); err != nil {
			return err
		}
	}

	return nil
}

// processCallTrace processes a call trace result for a single transaction.
// It flattens the nested call tree depth-first for blockdb serialization
// and builds per-account aggregates over sub-calls (skipping index 0) for
// the DB index.
func (ctx *txProcessingContext) processCallTrace(
	roots []*exerpc.CallTraceCall,
	funderAccount *pendingAccount,
) ([]bdbtypes.FlatCallFrame, map[*pendingAccount]*pendingInternalAggregate) {
	if len(roots) == 0 {
		return nil, nil
	}

	frames := make([]bdbtypes.FlatCallFrame, 0, 16)
	aggregates := make(map[*pendingAccount]*pendingInternalAggregate, 8)

	getAgg := func(acc *pendingAccount) *pendingInternalAggregate {
		agg, ok := aggregates[acc]
		if !ok {
			agg = &pendingInternalAggregate{account: acc}
			aggregates[acc] = agg
		}
		return agg
	}

	var walkTrace func(call *exerpc.CallTraceCall, depth uint16)
	walkTrace = func(call *exerpc.CallTraceCall, depth uint16) {
		// Determine call status
		status := uint8(bdbtypes.CallStatusSuccess)
		if call.Error != "" {
			if call.Error == "execution reverted" {
				status = bdbtypes.CallStatusReverted
			} else {
				status = bdbtypes.CallStatusError
			}
		}

		// callTracer reports gasUsed cumulatively over the subtree, so summing
		// it across frames double-counts nested execution. Compute the
		// frame-local gas (this frame's execution only) by subtracting direct
		// children's cumulative gasUsed. Saturating subtract guards against
		// rounding/clamping quirks from non-Geth tracers.
		selfGas := call.TotalGasUsed()
		for i := range call.Calls {
			childGas := call.Calls[i].TotalGasUsed()
			if childGas >= selfGas {
				selfGas = 0
				break
			}
			selfGas -= childGas
		}

		// Build flat call frame for blockdb
		frame := bdbtypes.FlatCallFrame{
			Depth:   depth,
			Type:    exerpc.CallTypeFromString(call.Type),
			Gas:     uint64(call.Gas),
			GasUsed: selfGas,
			Status:  status,
			Input:   call.Input,
			Output:  call.Output,
			Error:   call.Error,
		}
		copy(frame.From[:], call.From[:])
		copy(frame.To[:], call.To[:])

		frame.Value = exerpc.CallTraceCallValue(call)

		frames = append(frames, frame)

		// Aggregate per touched account, leaving out the root calls. An ordinary
		// transaction's root restates what el_transactions already holds. A decomposed
		// frame transaction's roots are its frames, which the receipt describes and
		// aggregateFrames records - taking them here too would count each frame twice,
		// and would enter ENTRY_POINT, the predeploy that calls DEFAULT and VERIFY
		// frames, as an account that took part in the transaction.
		if depth > 0 {
			fromAccount := ctx.ensureAccount(call.From, funderAccount, false)
			toAccount := ctx.ensureAccount(call.To, fromAccount, false)
			callType := exerpc.CallTypeFromString(call.Type)
			gasUsed := selfGas

			var value float64
			// DELEGATECALL executes the callee's code in the caller's context and
			// never transfers value; the callTracer reports the inherited parent
			// msg.value on the frame, so it must not be counted as transferred value.
			if callType != bdbtypes.CallTypeDelegateCall && frame.Value.Sign() > 0 {
				value = weiToFloat(frame.Value.ToBig(), 18)
			}

			if fromAccount == toAccount {
				// Self-call: account is both caller and callee, count both ways.
				agg := getAgg(fromAccount)
				agg.inCount++
				agg.outCount++
				agg.callTypeMask |= 1 << callType
				agg.valueIn += value
				agg.valueOut += value
				agg.gasUsed += gasUsed
			} else {
				fromAgg := getAgg(fromAccount)
				fromAgg.outCount++
				fromAgg.valueOut += value
				fromAgg.gasUsed += gasUsed

				toAgg := getAgg(toAccount)
				toAgg.inCount++
				toAgg.callTypeMask |= 1 << callType
				toAgg.valueIn += value
				toAgg.gasUsed += gasUsed
			}
		}

		// Recurse into child calls
		for i := range call.Calls {
			walkTrace(&call.Calls[i], depth+1)
		}
	}

	for _, root := range roots {
		walkTrace(root, 0)
	}

	return frames, aggregates
}

// buildExecDataObject builds the per-block execution data object from collected
// transaction results. Returns the serialized object bytes and the data_status bitmap.
// Returns nil, 0 if not in ModeFull or no data to store.
func (ctx *txProcessingContext) buildExecDataObject() ([]byte, uint16) {
	if ctx.indexer.mode != ModeFull || len(ctx.txResults) == 0 {
		return nil, 0
	}

	ds := dynssz.GetGlobalDynSsz()

	var blockDataStatus uint16
	txSections := make([]bdbtypes.ExecDataTxSectionData, 0, len(ctx.txResults))

	for _, result := range ctx.txResults {
		if result.transaction == nil {
			continue
		}

		var section bdbtypes.ExecDataTxSectionData
		copy(section.TxHash[:], result.transaction.TxHash)

		// Encode events section
		if len(result.events) > 0 {
			eventDataList := make(bdbtypes.EventDataList, 0, len(result.events))
			for _, ev := range result.events {
				if ev.topics == nil {
					continue // No full event data (not in ModeFull)
				}
				eventDataList = append(eventDataList, bdbtypes.EventData{
					EventIndex: ev.eventIndex,
					Source:     ev.sourceAddr,
					Topics:     ev.topics,
					Data:       ev.data,
				})
			}
			if len(eventDataList) > 0 {
				raw, err := ds.MarshalSSZ(eventDataList)
				if err != nil {
					return nil, 0
				}

				compressed := snappy.Encode(nil, raw)
				section.EventsData = compressed
				section.EventsUncompLen = uint32(len(raw))
				blockDataStatus |= dbtypes.ElBlockDataEvents
			}
		}

		// Encode receipt metadata section, with the frame content of a frame
		// transaction after it. The frames' own fields come back from the transaction in
		// the beacon block; who paid and what each frame did are only on the receipt.
		if result.receiptMeta != nil {
			raw, err := bdbtypes.EncodeReceiptMetaSection(result.receiptMeta, frameReceiptData(result.frames, result.framePayer))
			if err != nil {
				return nil, 0
			}

			compressed := snappy.Encode(nil, raw)
			section.ReceiptMetaData = compressed
			section.ReceiptMetaUncompLen = uint32(len(raw))
			blockDataStatus |= dbtypes.ElBlockDataReceiptMeta
		}

		// Encode call trace section
		if len(result.callTraceData) > 0 {
			raw, err := ds.MarshalSSZ(result.callTraceData)
			if err != nil {
				return nil, 0
			}

			compressed := snappy.Encode(nil, raw)
			section.CallTraceData = compressed
			section.CallTraceUncompLen = uint32(len(raw))
			blockDataStatus |= dbtypes.ElBlockDataCallTraces
		}

		// Encode state changes section
		if len(result.stateChangesData) > 0 {
			// Deterministic order: sort by address then slot.
			sort.Slice(result.stateChangesData, func(i, j int) bool {
				return bytes.Compare(result.stateChangesData[i].Address[:], result.stateChangesData[j].Address[:]) < 0
			})
			for i := range result.stateChangesData {
				sort.Slice(result.stateChangesData[i].Slots, func(a, b int) bool {
					return bytes.Compare(result.stateChangesData[i].Slots[a].Slot[:], result.stateChangesData[i].Slots[b].Slot[:]) < 0
				})
			}

			raw, err := ds.MarshalSSZ(result.stateChangesData)
			if err != nil {
				return nil, 0
			}

			compressed := snappy.Encode(nil, raw)
			section.StateChangeData = compressed
			section.StateChangeUncompLen = uint32(len(raw))
			blockDataStatus |= dbtypes.ElBlockDataStateChanges
		}

		txSections = append(txSections, section)
	}

	if len(txSections) == 0 {
		return nil, 0
	}

	// Build block-level receipt metadata section.
	var blockMetaCompressed []byte
	var blockMetaUncompLen uint32

	blockReceiptMeta := &bdbtypes.BlockReceiptMeta{
		Version: bdbtypes.BlockReceiptMetaVersion1,
	}

	for _, r := range ctx.blockData.Receipts {
		if r.BlobGasPrice != nil {
			blockReceiptMeta.BlobGasPrice = r.BlobGasPrice.Uint64()

			break
		}
	}

	if raw, err := ds.MarshalSSZ(blockReceiptMeta); err == nil {
		blockMetaCompressed = snappy.Encode(nil, raw)
		blockMetaUncompLen = uint32(len(raw))
	}

	objectData := bdbtypes.BuildExecDataObject(
		uint64(ctx.block.Slot),
		ctx.blockData.BlockNumber,
		blockMetaCompressed,
		blockMetaUncompLen,
		txSections,
	)

	return objectData, blockDataStatus
}
