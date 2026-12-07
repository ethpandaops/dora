package models

import "time"

// ElDataRangeInfo describes the available epoch range for relational EL list
// data when retention pruning is active. Nil/zero when no pruning applies.
type ElDataRangeInfo struct {
	Pruned    bool   `json:"pruned"`
	FromEpoch uint64 `json:"from_epoch"`
	ToEpoch   uint64 `json:"to_epoch"`
}

// TransactionsPageData is the data for the global execution transactions list
// page. The list uses keyset (boundary) pagination on tx_uid (see PagerData).
type TransactionsPageData struct {
	Transactions []*TransactionsPageDataTransaction `json:"transactions"`
	PageSize     uint64                             `json:"page_size"`
	Filter       *TransactionsFilter                `json:"filter" ssz-type:"optional"`
	Pager        *PagerData                         `json:"pager" ssz-type:"optional"`
	DataRange    *ElDataRangeInfo                   `json:"data_range" ssz-type:"optional"`

	// Columns toggled via the column selector "d" bitmask. Hash, From and To
	// are always shown; everything below is selectable.
	ColumnMask     uint64 `json:"column_mask"`
	DisplayBlock   bool   `json:"display_block"`
	DisplayAge     bool   `json:"display_age"`
	DisplayMethod  bool   `json:"display_method"`
	DisplayValue   bool   `json:"display_value"`
	DisplayFee     bool   `json:"display_fee"`
	DisplayGasUsed bool   `json:"display_gas_used"`
	DisplayType    bool   `json:"display_type"`
	DisplayNonce   bool   `json:"display_nonce"`

	EnsNameData
}

// TransactionsFilter holds the current filter values as strings so the filter
// form can repopulate them. Empty fields render as empty inputs.
type TransactionsFilter struct {
	MinSlot   string `json:"min_slot"`
	MaxSlot   string `json:"max_slot"`
	From      string `json:"from"`
	To        string `json:"to"`
	MinAmount string `json:"min_amount"`
	MaxAmount string `json:"max_amount"`
	MinGas    string `json:"min_gas"`
	MaxGas    string `json:"max_gas"`
	MinTip    string `json:"min_tip"`
	MaxTip    string `json:"max_tip"`
	Direction string `json:"direction"` // "", "out", "in" (address page only)
	Reverted  string `json:"reverted"`  // "", "0" (success), "1" (reverted)
	Type0     bool   `json:"type0"`
	Type1     bool   `json:"type1"`
	Type2     bool   `json:"type2"`
	Type3     bool   `json:"type3"`
	Type4     bool   `json:"type4"`
	Type6     bool   `json:"type6"`
	Active    bool   `json:"active"` // any filter set (controls panel open state)
}

// TransactionsPageDataTransaction is a single row of the transactions list.
type TransactionsPageDataTransaction struct {
	TxHash         []byte    `json:"tx_hash"`
	BlockNumber    uint64    `json:"block_number"`
	BlockRoot      []byte    `json:"block_root"`
	BlockOrphaned  bool      `json:"block_orphaned"`
	BlockTime      time.Time `json:"block_time"`
	FromAddr       []byte    `json:"from_addr"`
	FromIsContract bool      `json:"from_is_contract"`
	ToAddr         []byte    `json:"to_addr"`
	ToIsContract   bool      `json:"to_is_contract"`
	HasTo          bool      `json:"has_to"`
	// IsMultiTarget marks a transaction that addresses several recipients rather than
	// one, so a missing recipient is not a contract creation.
	IsMultiTarget bool   `json:"is_multi_target"`
	FrameCount    uint64 `json:"frame_count"`
	IsCreate      bool   `json:"is_create"`
	Nonce         uint64 `json:"nonce"`
	// NonceSingleUse marks an EIP-8250 single-use nonce: the frame transaction carries
	// the maximum sequence, which is a marker rather than a position in a sequence.
	NonceSingleUse bool    `json:"nonce_single_use"`
	Amount         float64 `json:"amount"`
	TxFee          float64 `json:"tx_fee"`
	GasUsed        uint64  `json:"gas_used"`
	TxType         uint8   `json:"tx_type"`
	Reverted       bool    `json:"reverted"`
	RevertReason   string  `json:"revert_reason,omitempty"`
	MethodID       []byte  `json:"method_id"`
	MethodName     string  `json:"method_name"`
}
