package models

import (
	"fmt"
	"time"

	"github.com/ethpandaops/dora/utils"
)

// TransactionNotFoundData is the data passed to the transaction not-found page.
type TransactionNotFoundData struct {
	Reason             string // "disabled" or "notfound"
	DetailsEnabled     bool   // whether details (blockdb) retention pruning is active
	DetailsPrunedEpoch uint64 // epoch below which by-hash lookups may be unavailable
}

// TransactionViewMode represents the data availability mode for a transaction
type TransactionViewMode uint8

const (
	// TxViewModeFull - full data available (from DB or tx+receipt from EL)
	TxViewModeFull TransactionViewMode = iota
	// TxViewModePartial - only tx data available (no receipt)
	TxViewModePartial
	// TxViewModeNone - transaction not found
	TxViewModeNone
)

// TransactionPageDataBlock represents a block that includes the transaction
type TransactionPageDataBlock struct {
	BlockUid    uint64    `json:"block_uid"`
	BlockNumber uint64    `json:"block_number"`
	BlockHash   []byte    `json:"block_hash" ssz-size:"32"`
	BlockRoot   []byte    `json:"block_root" ssz-size:"32"`
	Slot        uint64    `json:"slot"`
	BlockTime   time.Time `json:"block_time"`
	IsOrphaned  bool      `json:"is_orphaned"`
	IsCanonical bool      `json:"is_canonical"`
	IsSelected  bool      `json:"is_selected"` // Currently selected for viewing
	TxIndex     uint32    `json:"tx_index"`
}

// TransactionPageData is a struct to hold info for the transaction page
type TransactionPageData struct {
	TxHash      []byte `json:"tx_hash" ssz-size:"32"`
	TxNotFound  bool   `json:"tx_not_found"`
	TxMultiple  bool   `json:"tx_multiple"`  // If there are multiple versions (due to reorg)
	TxOrphaned  bool   `json:"tx_orphaned"`  // If the tx is from an orphaned block
	TxFinalized bool   `json:"tx_finalized"` // If the tx is in a finalized block

	// View mode
	ViewMode   TransactionViewMode `json:"view_mode"`   // full/partial/none
	HasReceipt bool                `json:"has_receipt"` // Whether receipt data is available

	// Status (only available with receipt)
	Status       bool   `json:"status"` // true = success, false = reverted
	StatusText   string `json:"status_text"`
	RevertReason string `json:"revert_reason,omitempty"` // decoded reason when reverted

	// Block info (primary/canonical block)
	BlockNumber uint64    `json:"block_number"`
	BlockHash   []byte    `json:"block_hash" ssz-size:"32"`
	BlockRoot   []byte    `json:"block_root" ssz-size:"32"` // Beacon block root for linking
	BlockTime   time.Time `json:"block_time"`
	Slot        uint64    `json:"slot"`

	// All blocks that include this transaction
	InclusionBlocks  []*TransactionPageDataBlock `json:"inclusion_blocks"`
	SelectedBlockUid uint64                      `json:"selected_block_uid"` // Currently selected block UID (0 = canonical)

	// Addresses
	FromAddr       []byte `json:"from_addr" ssz-size:"20"`
	FromIsContract bool   `json:"from_is_contract"`
	ToAddr         []byte `json:"to_addr" ssz-size:"20"`
	ToIsContract   bool   `json:"to_is_contract"`
	HasTo          bool   `json:"has_to"`    // false for contract creation
	IsCreate       bool   `json:"is_create"` // Contract creation

	// Value and fees
	Amount        float64 `json:"amount"`
	AmountRaw     []byte  `json:"amount_raw" ssz-size:"32"`
	TxFee         float64 `json:"tx_fee"`     // Gas used * effective gas price
	TxFeeRaw      []byte  `json:"tx_fee_raw"` // Raw fee in wei
	GasPrice      float64 `json:"gas_price"`  // Legacy: gas price; EIP-1559+: maxFeePerGas (in Gwei)
	GasPriceRaw   []byte  `json:"gas_price_raw" ssz-size:"32"`
	TipPrice      float64 `json:"tip_price"`       // Tip (priority fee) in Gwei
	EffGasPrice   float64 `json:"eff_gas_price"`   // Effective gas price actually paid (in Gwei)
	FeeSavingsPct float64 `json:"fee_savings_pct"` // Percentage saved (maxFee - effGasPrice) / maxFee * 100

	// Gas
	GasLimit   uint64  `json:"gas_limit"`
	GasUsed    uint64  `json:"gas_used"`
	GasUsedPct float64 `json:"gas_used_pct"` // Gas used percentage

	// Transaction details
	TxType     uint8  `json:"tx_type"`
	TxTypeName string `json:"tx_type_name"`
	Nonce      uint64 `json:"nonce"`
	TxIndex    uint32 `json:"tx_index"` // Position in block

	// Input data
	InputData       []byte                        `json:"input_data"`
	MethodID        []byte                        `json:"method_id"`
	MethodName      string                        `json:"method_name"`      // If known
	MethodSignature string                        `json:"method_signature"` // Full fn signature (e.g., "transfer(address,uint256)")
	TargetCallType  string                        `json:"target_call_type"` // "call", "deploy", "precompile", "system"
	TargetCallName  string                        `json:"target_call_name"` // Precompile or system contract name
	DecodedCalldata []*utils.DecodedCalldataParam `json:"decoded_calldata"` // Decoded params (nil if not available)

	// Calldata gas cost breakdown (computed from InputData or full FrameTx envelope; zero when empty)
	CalldataZeroBytes      uint64 `json:"calldata_zero_bytes"`      // Zero bytes in calldata
	CalldataNonZeroBytes   uint64 `json:"calldata_nonzero_bytes"`   // Non-zero bytes in calldata
	CalldataTotalBytes     uint64 `json:"calldata_total_bytes"`     // Total bytes in calldata (InputData or summed frame/witness payloads)
	CalldataPragueTokens   uint64 `json:"calldata_prague_tokens"`   // EIP-7623 tokens: 4×nonzero + zero
	CalldataStandardGas    uint64 `json:"calldata_standard_gas"`    // Intrinsic standard gas (or FrameTx.IntrinsicGas for type-6 txs)
	CalldataPragueFloor    uint64 `json:"calldata_prague_floor"`    // EIP-7623 floor (Prague+): base + (4×nonzero + zero)×10
	CalldataAmsterdamFloor uint64 `json:"calldata_amsterdam_floor"` // EIP-7976 floor (Amsterdam+): 21000 + 64×len (or FrameTx.CalldataFloorGas)
	FloorBound             bool   `json:"floor_bound"`              // True when EIP-7976 calldata floor binds the transaction
	FloorWasteGas          uint64 `json:"floor_waste_gas"`          // Extra gas paid solely due to the EIP-7976 calldata floor (exact for frame txs with frame receipts)

	// Full transaction data (loaded from beacon block)
	TxRLP  string `json:"tx_rlp"`  // Hex-encoded RLP for copy button
	TxJSON string `json:"tx_json"` // JSON representation for copy button

	// Blobs (EIP-4844)
	BlobCount      uint32                     `json:"blob_count"`
	BlobGasLimit   uint64                     `json:"blob_gas_limit"`             // Max blob gas (131072 * blob_count)
	BlobGasUsed    uint64                     `json:"blob_gas_used"`              // Actual blob gas used
	BlobGasPrice   float64                    `json:"blob_gas_price"`             // Blob gas price in Gwei
	BlobGasFeeCap  float64                    `json:"blob_gas_fee_cap"`           // Max blob fee per gas in Gwei
	BlobFee        float64                    `json:"blob_fee"`                   // Total blob fee paid (blob_gas_used * blob_gas_price) in ETH
	BlobFeeRaw     []byte                     `json:"blob_fee_raw" ssz-size:"32"` // Raw blob fee in wei
	BlobFeeSavings float64                    `json:"blob_fee_savings"`           // Savings percentage ((fee_cap - price) / fee_cap * 100)
	Blobs          []*TransactionPageDataBlob `json:"blobs"`                      // Blob details

	// AccessList (EIP-2930, tx type 1)
	AccessListEntries     []TransactionAccessListEntry `json:"access_list_entries"`
	AccessListStorageKeys uint64                       `json:"access_list_storage_keys"` // total storage key count across all entries
	// EIP-7981: Amsterdam changed ACCESS_LIST_STORAGE_KEY_COST 2400→1900 (address cost unchanged at 2400)
	AccessListGasAmsterdam uint64 `json:"access_list_gas_amsterdam"` // intrinsic gas using Amsterdam pricing
	AccessListGasPrague    uint64 `json:"access_list_gas_prague"`    // intrinsic gas using Prague pricing (for comparison)
	AccessListGasSavings   uint64 `json:"access_list_gas_savings"`   // gas saved vs Prague (Amsterdam - Prague = negative = savings)

	// Authorizations (EIP-7702, tx type 4)
	Authorizations []*TransactionPageDataAuthorization `json:"authorizations"`

	// EIP-7976: calldata floor gas cost = 21000 + 64 × len(calldata); 0 if no calldata
	CalldataFloorGas uint64 `json:"calldata_floor_gas"`

	// Frame transaction (EIP-8141). A frame transaction is an ordered list of calls
	// rather than one, so it has no recipient, value or status of its own.
	IsFrameTx  bool   `json:"is_frame_tx"`
	FrameCount uint64 `json:"frame_count"`

	// FrameResultsMissing marks frames shown as declared but not as executed. What each
	// frame did is only on the receipt, which is kept for blocks indexed with execution
	// details - so a deployment that indexes without them, or a block that predates the
	// receipt being stored, leaves the frames without results.
	FrameResultsMissing bool `json:"frame_results_missing"`

	// FrameExtensions names which of EIP-8141's envelope extensions the payload used -
	// EIP-8250's keyed nonces change the envelope's shape, so the transaction itself says
	// which shape it is. FrameHasKeyedNonces is the structural question, as against
	// NonceIsAccount, which asks whether the sequence is the sender's account nonce.
	FrameExtensions     string `json:"frame_extensions"`
	FrameHasKeyedNonces bool   `json:"frame_has_keyed_nonces"`

	// FrameMaxFee is EIP-8141's max_fee in ETH: one budget for execution, state and blob
	// gas in place of per-gas caps. FrameHasMaxFee is false for a frame transaction whose
	// envelope is not available, so its budget is unknown.
	FrameMaxFee    float64 `json:"frame_max_fee"`
	FrameHasMaxFee bool    `json:"frame_has_max_fee"`

	// FrameBodyReverted marks a transaction whose ASSERT frame failed, which reverts
	// everything after the validation prefix rather than only its own atomic batch.
	FrameBodyReverted bool `json:"frame_body_reverted"`

	// FrameShape names the transaction by its validation prefix - the thing that makes a
	// frame transaction legible at a glance.
	FrameShape string `json:"frame_shape"`

	// FrameValidationCount is how many leading frames form the validation prefix: the
	// run whose success settles whether the transaction runs and who pays for it. The
	// frames after it carry out the sender's operations.
	FrameValidationCount uint64 `json:"frame_validation_count"`

	// Totals over the frames, which is where a frame transaction's gas actually goes.
	FrameExecGasUsed  uint64 `json:"frame_exec_gas_used"`
	FrameStateGasUsed uint64 `json:"frame_state_gas_used"`
	FrameSuccessCount uint64 `json:"frame_success_count"`
	FrameFailedCount  uint64 `json:"frame_failed_count"`
	FrameSkippedCount uint64 `json:"frame_skipped_count"`

	// FrameFailedIndex is the first frame that failed, meaningful only when
	// FrameFailedCount is non-zero. A frame transaction has no revert reason of its own:
	// it did not revert, one of its frames did.
	FrameFailedIndex   uint32 `json:"frame_failed_index"`
	FrameRolledBackCnt uint64 `json:"frame_rolled_back_count"`

	// FrameIncomplete marks a frame transaction that ran and paid but did not carry out
	// everything it asked for. It is not a revert: what the other frames did stands.
	// FrameStatusDetail says which frames did not, for the status tooltip.
	FrameIncomplete   bool   `json:"frame_incomplete"`
	FrameStatusDetail string `json:"frame_status_detail"`

	// PayerAddr settled the fee. Worth showing whenever it is not the sender, which is
	// the whole point of a sponsored transaction.
	PayerAddr     []byte `json:"payer_addr"`
	PayerIsSender bool   `json:"payer_is_sender"`

	// FeeRecipientAddr was paid the block's transaction fees.
	FeeRecipientAddr []byte `json:"fee_recipient_addr"`

	// ExpiryTime is the deadline an expiry verifier frame checked against.
	//
	// The frame checked it when the transaction executed, so on an included transaction
	// the deadline only says how much room it had left. ExpiryMargin is that distance
	// from the inclusion time, and ExpiryPassed marks the deadline as already gone by
	// then - which a conforming client would not have included.
	HasExpiry    bool      `json:"has_expiry"`
	ExpiryTime   time.Time `json:"expiry_time"`
	ExpiryMargin string    `json:"expiry_margin"`
	ExpiryPassed bool      `json:"expiry_passed"`

	// NonceIsAccount reports whether NonceSeq is the sender's ordinary account nonce,
	// which is only so when the transaction names the zero nonce key alone. Otherwise it
	// is sequenced in a domain of its own and NonceKeys names which.
	//
	// NonceSingleUse marks the single-use form of a keyed nonce: the sequence is the
	// maximum one, which exhausts every key the transaction names, so there is no
	// sequence number worth showing.
	NonceIsAccount bool                           `json:"nonce_is_account"`
	NonceSingleUse bool                           `json:"nonce_single_use"`
	NonceKeys      []*TransactionPageDataNonceKey `json:"nonce_keys"`

	Frames []*TransactionPageDataFrame `json:"frames"`

	// Signatures is what authenticated the transaction: the one ECDSA signature an
	// ordinary transaction is signed with, or the claims a frame transaction proves. It
	// lives in the envelope, so it is present exactly while the block is.
	Signatures []*TransactionPageDataSignature `json:"signatures"`

	// SignaturesRecoverSender reports whether the sender is recovered from the signature,
	// as it is for every type but a frame transaction, which names its sender outright.
	SignaturesRecoverSender bool `json:"signatures_recover_sender"`

	FrameRecentRoots []*TransactionPageDataFrameRecentRoot `json:"frame_recent_roots"`

	// Tab view
	TabView string `json:"tab_view"`

	// Events tab
	Events     []*TransactionPageDataEvent `json:"events"`
	EventCount uint64                      `json:"event_count"`

	// Token transfers tab
	TokenTransfers     []*TransactionPageDataTokenTransfer `json:"token_transfers"`
	TokenTransferCount uint64                              `json:"token_transfer_count"`

	// Internal transactions tab
	HasTrace                bool                             `json:"has_trace"`         // a call trace exists (>=1 frame)
	HasStateChanges         bool                             `json:"has_state_changes"` // a state diff was stored for this block
	InternalTxs             []*TransactionPageDataInternalTx `json:"internal_txs"`
	InternalTxCount         uint64                           `json:"internal_tx_count"`
	InnerEcRecoverCount     uint64                           `json:"inner_ecrecover_count"`
	InnerP256VerifyCount    uint64                           `json:"inner_p256verify_count"`
	DataStatus              uint16                           `json:"data_status"` // blockdb data availability flags
	EventsNotAvailable      bool                             `json:"events_not_available"`
	InternalTxsNotAvailable bool                             `json:"internal_txs_not_available"`

	// FrameCallsNotTraced marks a frame transaction whose client did not decompose it
	// into its frames. The block stored call traces, this transaction just has none that
	// say anything about it, which is a different thing from the data being gone.
	FrameCallsNotTraced bool    `json:"frame_calls_not_traced"`
	InternalTxIndentPx  float64 `json:"internal_tx_indent_px"`

	// State changes tab (prestateTracer diffMode)
	StateChanges             []*TransactionPageDataStateChangeAccount `json:"state_changes"`
	StateChangesNotAvailable bool                                     `json:"state_changes_not_available"`

	EnsNameData
}

// TransactionPageDataSignature is a signature that authenticated the transaction.
//
// Every type but a frame transaction carries exactly one, and the sender is recovered
// from it. A frame transaction names its sender outright and carries PROOF frames
// instead: claims the protocol verifies before any other frame runs, which is how an
// account other than the sender agrees to pay.
type TransactionPageDataSignature struct {
	// Index is the PROOF or DEP_VERIFY frame the entry comes from, or zero for the one signature of
	// any other transaction type.
	Index uint32 `json:"index"`

	// SchemeName names the signature scheme: the one a protocol verifier checks, or
	// "contract" for a claim a contract verifier checks.
	SchemeName string `json:"scheme_name"`

	// SignerAddr is the account the entry authorises for, where the claim's key is an
	// address. A leanSPHINCS public key or a contract verifier's key names no account.
	SignerAddr     []byte `json:"signer_addr"`
	HasSigner      bool   `json:"has_signer"`
	SignerIsSender bool   `json:"signer_is_sender"`

	// Role names what the entry does in this transaction, where that can be told from
	// the accounts it names.
	Role string `json:"role"`

	// Msg is an explicit digest when the entry signs one rather than the transaction's
	// canonical signature hash.
	Msg []byte `json:"msg"`

	// VerificationGas is the execution gas a PROOF frame is charged, which is its whole
	// budget. It is zero for other transaction types, which pay no separate charge.
	Signature       []byte `json:"signature"`
	VerificationGas uint64 `json:"verification_gas"`

	// Parts are the signature's raw bytes split into the fields its scheme defines, led
	// by the claim's key when that is not an address. It is nil when the bytes are not
	// the length the scheme expects.
	Parts []*TransactionPageDataSignaturePart `json:"parts"`
}

// TransactionPageDataSignaturePart is one named field of a signature entry, decoded
// according to the entry's scheme.
type TransactionPageDataSignaturePart struct {
	Name  string `json:"name"`
	Value []byte `json:"value"`

	// Note carries anything about the field worth saying beside it.
	Note string `json:"note"`
}

// TransactionPageDataNonceKey is one EIP-8250 nonce key the transaction selects. A key is
// an opaque 256-bit identifier rather than a quantity - applications derive them from
// things like nullifiers - so it is carried as hex, with a short form for inline use.
type TransactionPageDataNonceKey struct {
	Index uint32 `json:"index"`
	Key   string `json:"key"`
	Short string `json:"short"`
}

// TransactionPageDataFrameRecentRoot is an EIP-8272 recent root a verifier frame checks,
// so that a later frame can read it while the transaction executes.
type TransactionPageDataFrameRecentRoot struct {
	Index    uint32 `json:"index"`
	SourceID []byte `json:"source_id"`
	Slot     uint64 `json:"slot"`
	Root     []byte `json:"root"`
}

// TransactionPageDataFrame is one frame of an EIP-8141 frame transaction.
type TransactionPageDataFrame struct {
	Index uint32 `json:"index"`

	// ModeInfo says what the mode means for how the frame runs.
	Mode     uint8  `json:"mode"`
	ModeName string `json:"mode_name"`
	ModeInfo string `json:"mode_info"`

	// Species names what the frame does within the transaction - a deadline check, a
	// paymaster approving payment, the user's own operation - and SpeciesInfo says what
	// that kind of frame is for.
	Species     string `json:"species"`
	SpeciesInfo string `json:"species_info"`

	Flags             uint8 `json:"flags"`
	ApprovesPayment   bool  `json:"approves_payment"`
	ApprovesExecution bool  `json:"approves_execution"`

	// AtomicBatch marks a frame batched with the frame after it. BatchIndex groups the
	// frames of one batch so they can be shown together; frames outside a batch each get
	// their own.
	AtomicBatch  bool   `json:"atomic_batch"`
	BatchIndex   uint64 `json:"batch_index"`
	BatchSize    uint64 `json:"batch_size"`
	IsBatchStart bool   `json:"is_batch_start"`
	IsBatchEnd   bool   `json:"is_batch_end"`

	// IsValidation marks a frame in the validation prefix. Those frames decide whether
	// the transaction runs at all; the ones after them do the work it was sent for.
	IsValidation bool `json:"is_validation"`

	// CallerAddr is where the frame's call comes from. DEFAULT and VERIFY frames are
	// entered by the ENTRY_POINT predeploy rather than by the sender, which is what lets
	// a frame run against an account without that account authorising it directly.
	CallerAddr     []byte `json:"caller_addr"`
	CallerIsSender bool   `json:"caller_is_sender"`
	CallerLabel    string `json:"caller_label"`

	TargetAddr     []byte `json:"target_addr"`
	TargetIsSender bool   `json:"target_is_sender"`
	HasTarget      bool   `json:"has_target"`

	// TargetLabel names a target that is a protocol predeploy rather than an account.
	TargetLabel string `json:"target_label"`

	Amount   float64 `json:"amount"`
	DataLen  uint32  `json:"data_len"`
	MethodID []byte  `json:"method_id"`

	// A PROOF frame (EIP-8141, EIPs#12714) asserts the claim (verifier, key, msg): its
	// target is the verifier and its data is key || msg || proof. ProofMsgIsSigHash marks
	// a zero msg, which stands for the transaction's signature hash. ProofCommitted marks
	// PROOF_COMMIT, under which the signature hash commits to the proof's digest.
	IsProof           bool   `json:"is_proof"`
	ProofVerifierName string `json:"proof_verifier_name"`
	ProofKey          []byte `json:"proof_key"`
	ProofMsg          []byte `json:"proof_msg"`
	ProofMsgIsSigHash bool   `json:"proof_msg_is_sig_hash"`
	ProofLen          uint64 `json:"proof_len"`
	ProofCommitted    bool   `json:"proof_committed"`

	// A DEP_VERIFY frame (EIP-8288) runs no code and calls nobody: its data declares the
	// dependencies the block has to prove, so it has neither a caller nor a target.
	IsDependency bool                                  `json:"is_dependency"`
	Dependencies []*TransactionPageDataFrameDependency `json:"dependencies"`

	// Data is the frame's calldata, which the transaction carries and the receipt does
	// not - so it is present exactly when the transaction's block still is.
	Data            []byte                        `json:"data"`
	MethodName      string                        `json:"method_name"`
	MethodSignature string                        `json:"method_signature"`
	DecodedCalldata []*utils.DecodedCalldataParam `json:"decoded_calldata"`

	// Status is EIP-8141's per-frame status. Skipped is neither a success nor a failure:
	// an earlier frame in the same atomic batch failed and this one never ran. Unknown
	// means the client reported no result for it.
	Status     uint8  `json:"status"`
	StatusText string `json:"status_text"`

	// RolledBack marks a frame whose atomic batch was undone after it ran. It may report
	// success, but its logs were discarded and its state gas zeroed - nothing it did
	// survived, and a plain success would say otherwise. BatchFailedIndex names the
	// frame that failed and took the batch with it.
	RolledBack       bool  `json:"rolled_back"`
	BatchFailedIndex int64 `json:"batch_failed_index"`

	// EIP-8037 budgets and reports each frame in two gas dimensions.
	ExecGasLimit  uint64 `json:"exec_gas_limit"`
	StateGasLimit uint64 `json:"state_gas_limit"`
	ExecGasUsed   uint64 `json:"exec_gas_used"`
	StateGasUsed  uint64 `json:"state_gas_used"`

	LogCount uint16 `json:"log_count"`

	// ExpiryTime is set on an expiry verifier frame, whose calldata is the deadline.
	HasExpiry  bool      `json:"has_expiry"`
	ExpiryTime time.Time `json:"expiry_time"`
}

// TransactionPageDataFrameDependency is one (scheme, data_hash, verification_key_hash)
// triple an EIP-8288 dependency frame declares. SignsTransaction marks a zero data hash,
// which stands for the transaction's signature hash.
type TransactionPageDataFrameDependency struct {
	Index            uint32 `json:"index"`
	Scheme           uint8  `json:"scheme"`
	SchemeName       string `json:"scheme_name"`
	DataHash         []byte `json:"data_hash"`
	VerificationKey  []byte `json:"verification_key"`
	SignsTransaction bool   `json:"signs_transaction"`
	VerificationGas  uint64 `json:"verification_gas"`
}

// TransactionAccessListEntry is one address+storage-keys pair from an EIP-2930 access list.
type TransactionAccessListEntry struct {
	Address     []byte   `json:"address"`
	StorageKeys [][]byte `json:"storage_keys"`
}

// TransactionPageDataStateChangeAccount represents state changes for a single account.
type TransactionPageDataStateChangeAccount struct {
	Address []byte `json:"address" ssz-size:"20"`

	// The part the account played in the transaction, where it played one. Balances move
	// for reasons that are not visible from the numbers alone: the sender's for what it
	// spent, the fee recipient's for what it was paid, and a frame transaction's payer
	// for a fee its sender did not owe.
	IsSender       bool `json:"is_sender"`
	IsPayer        bool `json:"is_payer"`
	IsFeeRecipient bool `json:"is_fee_recipient"`

	// PredeployName names the protocol's own account, where the account is one. Storage
	// on NONCE_MANAGER or RECENT_ROOTS is written by the protocol rather than by any
	// frame, and says nothing without the name.
	PredeployName string `json:"predeploy_name"`

	// High level flags (precomputed from the binary flags)
	AccountCreated bool `json:"account_created"`
	AccountKilled  bool `json:"account_killed"`

	BalanceChanged bool   `json:"balance_changed"`
	PreBalance     []byte `json:"pre_balance" ssz-size:"32"`
	PostBalance    []byte `json:"post_balance" ssz-size:"32"`
	PreBalanceWei  string `json:"pre_balance_wei"`
	PostBalanceWei string `json:"post_balance_wei"`
	BalanceDiffWei string `json:"balance_diff_wei"` // post - pre (signed base-10)

	NonceChanged bool   `json:"nonce_changed"`
	PreNonce     uint64 `json:"pre_nonce"`
	PostNonce    uint64 `json:"post_nonce"`

	CodeChanged bool   `json:"code_changed"`
	PreCode     []byte `json:"pre_code"`
	PostCode    []byte `json:"post_code"`
	PreCodeLen  uint64 `json:"pre_code_len"`
	PostCodeLen uint64 `json:"post_code_len"`

	StorageChanged bool                                  `json:"storage_changed"`
	Slots          []*TransactionPageDataStateChangeSlot `json:"slots"`
}

// TransactionPageDataStateChangeSlot represents a storage slot diff.
type TransactionPageDataStateChangeSlot struct {
	Slot       []byte `json:"slot" ssz-size:"32"`
	ChangeType string `json:"change_type"` // created/modified/deleted
	PreValue   []byte `json:"pre_value" ssz-size:"32"`
	PostValue  []byte `json:"post_value" ssz-size:"32"`
}

// TransactionPageDataEvent represents an event/log in the transaction
type TransactionPageDataEvent struct {
	EventIndex uint32 `json:"event_index"`

	// FrameIndex is the frame of a frame transaction that emitted the event. A
	// transaction's logs are the per-frame lists concatenated in frame order, so the
	// per-frame counts say which frame each one came from.
	FrameIndex uint32 `json:"frame_index"`
	HasFrame   bool   `json:"has_frame"`

	// Source contract
	SourceAddr       []byte `json:"source_addr" ssz-size:"20"`
	SourceIsContract bool   `json:"source_is_contract"`

	// Topics
	Topic0 []byte `json:"topic0"`
	Topic1 []byte `json:"topic1"`
	Topic2 []byte `json:"topic2"`
	Topic3 []byte `json:"topic3"`
	Topic4 []byte `json:"topic4"`

	// Data
	Data []byte `json:"data"`

	// Decoded (if known)
	EventName string `json:"event_name"`

	// EIP-7708: decoded ETH Transfer parameters (only set for ETH Transfer logger events)
	EthTransferFrom  []byte `json:"eth_transfer_from,omitempty"`  // 20-byte from address
	EthTransferTo    []byte `json:"eth_transfer_to,omitempty"`    // 20-byte to address
	EthTransferValue string `json:"eth_transfer_value,omitempty"` // formatted ETH amount
}

// TransactionPageDataTokenTransfer represents a token transfer in the transaction
type TransactionPageDataTokenTransfer struct {
	TransferIndex uint32 `json:"transfer_index"`

	// EventIndex is the transaction log the transfer was decoded from. Several transfers
	// can share one - an ERC1155 batch is a single log - so it is not a key.
	EventIndex uint32 `json:"event_index"`

	// FrameIndex is the frame of a frame transaction whose log this was.
	FrameIndex uint32 `json:"frame_index"`
	HasFrame   bool   `json:"has_frame"`

	// Token info
	TokenID     uint64 `json:"token_id"`
	Contract    []byte `json:"contract" ssz-size:"20"`
	TokenName   string `json:"token_name"`
	TokenSymbol string `json:"token_symbol"`
	Decimals    uint8  `json:"decimals"`
	TokenType   uint8  `json:"token_type"` // 1=ERC20, 2=ERC721, 3=ERC1155

	// From/To
	FromAddr       []byte `json:"from_addr" ssz-size:"20"`
	FromIsContract bool   `json:"from_is_contract"`
	ToAddr         []byte `json:"to_addr" ssz-size:"20"`
	ToIsContract   bool   `json:"to_is_contract"`

	// Amount
	Amount    float64 `json:"amount"`
	AmountRaw []byte  `json:"amount_raw" ssz-size:"32"`

	// NFT token index
	TokenIndex []byte `json:"token_index" ssz-size:"32"`
}

// TransactionPageDataInternalTx represents an internal transaction (call trace frame)
type TransactionPageDataInternalTx struct {
	CallIndex uint32 `json:"call_index"`
	Depth     uint16 `json:"depth"`
	CallType  uint8  `json:"call_type"`
	TypeName  string `json:"type_name"`

	// FrameIndex is the frame of a frame transaction the call was made from. A client
	// that decomposes such a transaction traces one root per executed frame, so every
	// call below a root belongs to that frame.
	FrameIndex uint32 `json:"frame_index"`
	HasFrame   bool   `json:"has_frame"`

	// From/To
	FromAddr       []byte `json:"from_addr" ssz-size:"20"`
	FromIsContract bool   `json:"from_is_contract"`
	ToAddr         []byte `json:"to_addr" ssz-size:"20"`
	ToIsContract   bool   `json:"to_is_contract"`

	// Value
	Amount    float64 `json:"amount"`
	AmountRaw []byte  `json:"amount_raw" ssz-size:"32"`

	// Gas
	Gas     uint64 `json:"gas"`
	GasUsed uint64 `json:"gas_used"`

	// Status
	Status    uint8  `json:"status"` // 0=success, 1=reverted, 2=error
	ErrorText string `json:"error_text"`

	// Input/Output (from blockdb call trace, empty for DB-only fallback).
	// The *Pruned flags mark payloads that were truncated when the trace was
	// captured, so the bytes here are only the retained prefix.
	Input           []byte                        `json:"input"`
	InputPruned     bool                          `json:"input_pruned"`
	Output          []byte                        `json:"output"`
	OutputPruned    bool                          `json:"output_pruned"`
	MethodID        []byte                        `json:"method_id"`
	MethodName      string                        `json:"method_name"`
	MethodSignature string                        `json:"method_signature"`
	DecodedCalldata []*utils.DecodedCalldataParam `json:"decoded_calldata"`

	// Whether this entry has full trace data (from blockdb)
	HasTraceData bool `json:"has_trace_data"`

	// Inner signature verification precompile flags (0x01 ecrecover, 0x0100 EIP-7951 P256VERIFY)
	IsEcRecover  bool `json:"is_ecrecover,omitempty"`
	IsP256Verify bool `json:"is_p256verify,omitempty"`
}

// GasBreakdownSegment represents one proportional slice of billed transaction gas
// for progressive-disclosure rendering on the Transaction Details page.
type GasBreakdownSegment struct {
	Key        string  // CSS modifier: "intrinsic", "exec", "state", "floor", "other"
	Label      string  // Human-readable component label
	Detail     string  // Short secondary caption (e.g. "4228 B (64 zero / 4164 non-zero)")
	Gas        uint64  // Billed gas attributed to this segment
	Pct        float64 // Share of total billed GasUsed (0..100), used in expanded drawer
	LimitPct   float64 // Share of GasLimit (0..100), used in mini utilization bar
	Tooltip    string  // Hover explanation
	IsOverhead bool    // Highlights floor overhead gently in amber
}

// InputDataByteCounts returns the zero and non-zero byte counts of InputData,
// matching the displayed Input Data slice (for frame transactions, InputData holds
// the primary frame's data rather than the full frame+witness envelope).
func (p *TransactionPageData) InputDataByteCounts() (zeroBytes, nonZeroBytes uint64) {
	if p == nil {
		return 0, 0
	}
	for _, b := range p.InputData {
		if b == 0 {
			zeroBytes++
		} else {
			nonZeroBytes++
		}
	}
	return zeroBytes, nonZeroBytes
}

// InputDataZeroBytes returns the number of zero bytes in the displayed InputData slice.
func (p *TransactionPageData) InputDataZeroBytes() uint64 {
	z, _ := p.InputDataByteCounts()
	return z
}

// InputDataNonZeroBytes returns the number of non-zero bytes in the displayed InputData slice.
func (p *TransactionPageData) InputDataNonZeroBytes() uint64 {
	_, nz := p.InputDataByteCounts()
	return nz
}

// HasGasBreakdown reports whether the transaction has gas composition or calldata
// floor details worth exposing behind the Gas Used breakdown disclosure toggle.
func (p *TransactionPageData) HasGasBreakdown() bool {
	if p == nil {
		return false
	}
	if p.CalldataTotalBytes > 0 || p.CalldataFloorGas > 0 {
		return true
	}
	return p.GasUsed > 0 && (p.FrameStateGasUsed > 0 || (p.IsFrameTx && !p.FrameResultsMissing))
}

// GasBreakdown partitions billed GasUsed into non-overlapping proportional segments
// (Intrinsic, Execution, EIP-8037 State gas, EIP-7976 Floor overhead, and Other)
// so the UI can render a calm stacked composition bar plus an expandable table.
func (p *TransactionPageData) GasBreakdown() []GasBreakdownSegment {
	if p == nil || p.GasUsed == 0 || !p.HasGasBreakdown() {
		return nil
	}
	total := p.GasUsed
	remaining := total
	limitScale := 1.0
	if p.GasLimit > 0 {
		limitScale = p.GasUsedPct / 100.0
		if limitScale <= 0 {
			limitScale = float64(p.GasUsed) / float64(p.GasLimit)
		}
		if limitScale > 1.0 {
			limitScale = 1.0
		}
	}
	var segs []GasBreakdownSegment

	addSeg := func(key, label, detail string, gas uint64, tooltip string, isOverhead bool) {
		if gas == 0 || remaining == 0 {
			return
		}
		if gas > remaining {
			gas = remaining
		}
		remaining -= gas
		pct := float64(gas) / float64(total) * 100.0
		segs = append(segs, GasBreakdownSegment{
			Key:        key,
			Label:      label,
			Detail:     detail,
			Gas:        gas,
			Pct:        pct,
			LimitPct:   pct * limitScale,
			Tooltip:    tooltip,
			IsOverhead: isOverhead,
		})
	}

	byteDetail := ""
	if p.CalldataTotalBytes > 0 {
		byteDetail = fmt.Sprintf("%d B (%d zero / %d non-zero)", p.CalldataTotalBytes, p.CalldataZeroBytes, p.CalldataNonZeroBytes)
	}

	if p.CalldataStandardGas > 0 {
		intrinsicTip := "Standard intrinsic gas for transaction base and payload bytes"
		if p.IsFrameTx {
			intrinsicTip = "FrameTx.IntrinsicGas() covering base cost, frames, and payload/witness bytes"
		}
		detail := byteDetail
		if p.CalldataStandardGas > total {
			if detail != "" {
				detail += ", net of gas refunds"
			} else {
				detail = "net of gas refunds"
			}
		}
		addSeg("intrinsic", "Intrinsic gas", detail, p.CalldataStandardGas, intrinsicTip, false)
	}

	if p.IsFrameTx && !p.FrameResultsMissing {
		frameDetail := fmt.Sprintf("%d frames", p.FrameCount)
		if p.FrameCount == 1 {
			frameDetail = "1 frame"
		}
		addSeg("exec", "Frame execution", frameDetail, p.FrameExecGasUsed, "Sum of per-frame execution gas used across all frames", false)
		addSeg("state", "State gas", "EIP-8037", p.FrameStateGasUsed, "State creation/modification gas tracked in the EIP-8037 state dimension", false)
		if p.FloorBound && p.FloorWasteGas > 0 {
			addSeg("floor", "EIP-7976 floor overhead", "billed above unfloored execution", p.FloorWasteGas, "Extra gas charged because the EIP-7976 calldata floor exceeded intrinsic + execution gas", true)
		}
		if remaining > 0 {
			addSeg("other", "Unattributed gas", "", remaining, "Remaining billed gas not attributed to intrinsic, frame execution, state, or floor overhead", false)
		}
		return segs
	}

	// Non-frame tx (or frame tx without per-frame receipts)
	if p.FloorBound && remaining > 0 {
		tip := "Remaining gas billed up to the EIP-7976 calldata floor (includes both execution and floor overhead; non-frame receipts do not split them)"
		if p.IsFrameTx && p.FrameResultsMissing {
			tip = "Remaining gas billed up to the EIP-7976 calldata floor (per-frame receipts unavailable to split execution from floor overhead)"
		}
		addSeg("floor", "EIP-7976 floor delta", "execution + floor overhead", remaining, tip, true)
	} else if remaining > 0 {
		addSeg("exec", "Execution gas", "", remaining, "EVM execution gas billed above standard intrinsic gas", false)
	}
	return segs
}

// GasBreakdownAriaLabel returns an accessible summary of the mini gas bar.
func (p *TransactionPageData) GasBreakdownAriaLabel() string {
	if p == nil {
		return "Gas usage"
	}
	segs := p.GasBreakdown()
	if len(segs) == 0 {
		return fmt.Sprintf("Gas used: %d (%.1f%% of limit)", p.GasUsed, p.GasUsedPct)
	}
	out := fmt.Sprintf("Gas used: %d (%.1f%% of limit): ", p.GasUsed, p.GasUsedPct)
	for i, s := range segs {
		if i > 0 {
			out += ", "
		}
		out += fmt.Sprintf("%s %.1f%%", s.Label, s.Pct)
	}
	return out
}

// TransactionPageDataBlob represents a blob in a blob transaction
type TransactionPageDataBlob struct {
	Index         uint64 `json:"index"`                        // Blob index in transaction
	VersionedHash []byte `json:"versioned_hash" ssz-size:"32"` // Versioned hash from transaction
	KzgCommitment []byte `json:"kzg_commitment" ssz-size:"48"` // KZG commitment from beacon block
	KzgProof      []byte `json:"kzg_proof" ssz-size:"32"`      // KZG proof (if available)
	HaveData      bool   `json:"have_data"`                    // Whether full blob data is available
	BlobShort     []byte `json:"blob_short"`                   // First bytes of blob data (preview)
}

// TransactionPageDataAuthorization represents an EIP-7702 authorization entry
type TransactionPageDataAuthorization struct {
	Index         uint32 `json:"index"`
	AuthorityAddr []byte `json:"authority_addr" ssz-size:"20"` // Recovered signer (wallet)
	DelegateAddr  []byte `json:"delegate_addr" ssz-size:"20"`  // Target delegation address
	AuthorityOk   bool   `json:"authority_ok"`                 // Whether authority recovery succeeded
	Applied       uint8  `json:"applied"`                      // 0=unknown, 1=applied, 2=not applied
}
