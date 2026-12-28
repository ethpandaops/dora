package models

import (
	"time"
)

// BuildersPageData is a struct to hold info for the builders page
type BuildersPageData struct {
	FilterPubKey        string                         `json:"filter_pubkey"`
	FilterIndex         string                         `json:"filter_index"`
	FilterExecutionAddr string                         `json:"filter_execution_addr"`
	FilterStatus        string                         `json:"filter_status"`
	FilterStatusOpts    []BuildersPageDataStatusOption `json:"filter_status_opts"`

	Builders         []*BuildersPageDataBuilder `json:"builders"`
	BuilderCount     uint64                     `json:"builder_count"`
	FirstBuilder     uint64                     `json:"first_builder"`
	LastBuilder      uint64                     `json:"last_builder"`
	Sorting          string                     `json:"sorting"`
	IsDefaultSorting bool                       `json:"default_sorting"`
	IsDefaultPage    bool                       `json:"default_page"`
	TotalPages       uint64                     `json:"total_pages"`
	PageSize         uint64                     `json:"page_size"`
	CurrentPageIndex uint64                     `json:"page_index"`
	PrevPageIndex    uint64                     `json:"prev_page_index"`
	NextPageIndex    uint64                     `json:"next_page_index"`
	LastPageIndex    uint64                     `json:"last_page_index"`
	FilteredPageLink string                     `json:"filtered_page_link"`

	UrlParams []UrlParam `json:"url_params"`

	EnsNameData
}

type BuildersPageDataStatusOption struct {
	Status string `json:"status"`
	Count  uint64 `json:"count"`
}

type BuildersPageDataBuilder struct {
	Index             uint64    `json:"index"`
	PublicKey         []byte    `json:"pubkey"`
	ExecutionAddress  []byte    `json:"execution_address"`
	Balance           uint64    `json:"balance"`
	State             string    `json:"state"`
	ShowDeposit       bool      `json:"show_deposit"`
	DepositTs         time.Time `json:"deposit_ts"`
	DepositEpoch      uint64    `json:"deposit_epoch"`
	ShowWithdrawable  bool      `json:"show_withdrawable"`
	WithdrawableTs    time.Time `json:"withdrawable_ts"`
	WithdrawableEpoch uint64    `json:"withdrawable_epoch"`
}

// BuilderPageData holds data for the builder details page
type BuilderPageData struct {
	CurrentEpoch     uint64 `json:"current_epoch"`
	Index            uint64 `json:"index"`
	Name             string `json:"name"`
	BuildoorURL      string `json:"buildoor_url"`
	PublicKey        []byte `json:"pubkey"`
	Balance          uint64 `json:"balance"`
	ExecutionAddress []byte `json:"execution_address"`
	PQData           []byte `json:"pq_data,omitempty"`
	PQSlot           uint64 `json:"pq_slot,omitempty"`
	Version          uint8  `json:"version"`
	State            string `json:"state"` // "Pending", "Active", "Exited", "Superseded"
	// RouteKey is the canonical URL segment for this builder: the index for the current occupant,
	// or "0x<pubkey>" for a superseded builder whose index was reused by a different builder.
	RouteKey string `json:"route_key"`

	// Deposit lifecycle
	ShowDeposit  bool      `json:"show_deposit"`
	DepositEpoch uint64    `json:"deposit_epoch"`
	DepositTs    time.Time `json:"deposit_ts"`

	// Withdrawable lifecycle
	ShowWithdrawable  bool      `json:"show_withdrawable"`
	WithdrawableEpoch uint64    `json:"withdrawable_epoch"`
	WithdrawableTs    time.Time `json:"withdrawable_ts"`

	IsSuperseded bool `json:"is_superseded"`

	// Exit reason (shown in header when builder has exited)
	ExitReason              string                        `json:"exit_reason"`
	ExitReasonSlot          uint64                        `json:"exit_reason_slot"`
	ExitReasonVoluntaryExit bool                          `json:"exit_reason_voluntary_exit"`
	ExitReasonWithdrawal    bool                          `json:"exit_reason_withdrawal"`
	ExitReasonTxHash        []byte                        `json:"exit_reason_tx_hash"`
	ExitReasonTxDetails     *BuilderPageDataExitTxDetails `json:"exit_reason_tx_details" ssz-type:"optional"`

	// Tab control
	TabView       string `json:"tab_view"`
	GloasIsActive bool   `json:"gloas_is_active"`

	ShowPQRegistrations bool `json:"show_pq_registrations"`

	// Tab data (loaded conditionally)
	RecentBlocks                  []*BuilderPageDataBlock                `json:"recent_blocks"`
	RecentBids                    []*BuilderPageDataBid                  `json:"recent_bids"`
	RecentDeposits                []*BuilderPageDataDeposit              `json:"recent_deposits"`
	Withdrawals                   []*BuilderPageDataWithdrawal           `json:"withdrawals"`
	WithdrawalCount               uint64                                 `json:"withdrawal_count"`
	AdditionalWithdrawalCount     uint64                                 `json:"additional_withdrawal_count"`
	HasMoreBlocks                 bool                                   `json:"has_more_blocks"`
	PQRegistrations               []*PQRegistrationsPageDataRegistration `json:"pq_registrations"`
	PQRegistrationCount           uint64                                 `json:"pq_registration_count"`
	AdditionalPQRegistrationCount uint64                                 `json:"additional_pq_registration_count"`
	PQRegistrationsMinSlot        uint64                                 `json:"pq_registrations_min_slot"`
	PQRegistrationsMaxSlot        uint64                                 `json:"pq_registrations_max_slot"`

	EnsNameData
}

// BuilderPageDataBlock represents a block/payload built by this builder
type BuilderPageDataBlock struct {
	Epoch        uint64    `json:"epoch"`
	Slot         uint64    `json:"slot"`
	Ts           time.Time `json:"ts"`
	BlockRoot    []byte    `json:"block_root"`
	BlockHash    []byte    `json:"block_hash"`
	Status       uint16    `json:"status"` // PayloadStatus
	FeeRecipient []byte    `json:"fee_recipient"`
	GasLimit     uint64    `json:"gas_limit"`
	Value        uint64    `json:"value"`
	ElPayment    uint64    `json:"el_payment"`
}

// BuilderPageDataBid represents a bid submitted by this builder
type BuilderPageDataBid struct {
	Slot         uint64    `json:"slot"`
	Ts           time.Time `json:"ts"`
	ParentRoot   []byte    `json:"parent_root"`
	ParentHash   []byte    `json:"parent_hash"`
	BlockHash    []byte    `json:"block_hash"`
	FeeRecipient []byte    `json:"fee_recipient"`
	GasLimit     uint64    `json:"gas_limit"`
	Value        uint64    `json:"value"`
	ElPayment    uint64    `json:"el_payment"`
	IsWinning    bool      `json:"is_winning"`
}

// BuilderPageDataDeposit represents a builder deposit transaction
type BuilderPageDataDeposit struct {
	Type               string                           `json:"type"` // "deposit"
	SlotNumber         uint64                           `json:"slot"`
	SlotRoot           []byte                           `json:"slot_root"`
	Time               time.Time                        `json:"time"`
	Orphaned           bool                             `json:"orphaned"`
	IsOnboarding       bool                             `json:"is_onboarding"` // onboarded from the pending deposit queue at the Gloas fork transition
	Amount             uint64                           `json:"amount"`
	DepositorAddress   []byte                           `json:"depositor_address" ssz-size:"20"`
	HasTransaction     bool                             `json:"has_transaction"`
	TransactionHash    []byte                           `json:"tx_hash" ssz-size:"32"`
	TransactionDetails *BuilderPageDataDepositTxDetails `json:"tx_details" ssz-type:"optional"`
}

// BuilderPageDataDepositTxDetails contains transaction details for deposit transactions
type BuilderPageDataDepositTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}

// BuilderPageDataWithdrawal represents a withdrawal on the builder detail page
type BuilderPageDataWithdrawal struct {
	SlotNumber  uint64    `json:"slot"`
	BlockRoot   []byte    `json:"block_root" ssz-size:"32"`
	Time        time.Time `json:"time"`
	Orphaned    bool      `json:"orphaned"`
	Type        uint8     `json:"type"`
	Amount      uint64    `json:"amount"`
	RefSlot     uint64    `json:"ref_slot"`
	RefSlotRoot []byte    `json:"ref_slot_root" ssz-size:"32"`
}

// BuilderPageDataExitTxDetails contains transaction details for EL-triggered exits
type BuilderPageDataExitTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}
