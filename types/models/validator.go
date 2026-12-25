package models

import (
	"time"
)

// ValidatorPageData is a struct to hold info for the validator page
type ValidatorPageData struct {
	CurrentEpoch     uint64    `json:"current_epoch"`
	Index            uint64    `json:"index"`
	ProjectedIndex   bool      `json:"projected_index"`
	Name             string    `json:"name"`
	PublicKey        []byte    `json:"pubkey" ssz-size:"48"`
	VRFRoot          []byte    `json:"vrf_root"`
	Balance          uint64    `json:"balance"`
	BalanceResolved  bool      `json:"balance_resolved"`
	EffectiveBalance uint64    `json:"eff_balance"`
	State            string    `json:"state"`
	BeaconState      string    `json:"beacon_state"`
	ShowEligible     bool      `json:"show_eligible"`
	EligibleTs       time.Time `json:"eligible_ts"`
	EligibleEpoch    uint64    `json:"eligible_epoch"`
	ShowActivation   bool      `json:"show_activation"`
	ActivationTs     time.Time `json:"activation_ts"`
	ActivationEpoch  uint64    `json:"activation_epoch"`
	// Lifecycle timeline node states (computed; unified pre/post-Electra).
	DepositedClass           string                                `json:"deposited_class"`
	DepositedTooltip         string                                `json:"deposited_tooltip"`
	PendingClass             string                                `json:"pending_class"`
	PendingTooltip           string                                `json:"pending_tooltip"`
	ShowDepositProgress      bool                                  `json:"show_deposit_progress"`
	DepositProgressLabel     string                                `json:"deposit_progress_label"`
	ShowDepositEstimate      bool                                  `json:"show_deposit_estimate"`
	DepositEstimateEpoch     uint64                                `json:"deposit_estimate_epoch"`
	IsActive                 bool                                  `json:"is_active"`
	WasActive                bool                                  `json:"was_active"`
	UpcheckActivity          uint8                                 `json:"upcheck_act"`
	UpcheckMaximum           uint8                                 `json:"upcheck_max"`
	ShowExit                 bool                                  `json:"show_exit"`
	ExitTs                   time.Time                             `json:"exit_ts"`
	ExitEpoch                uint64                                `json:"exit_epoch"`
	WithdrawCredentials      []byte                                `json:"withdraw_credentials" ssz-size:"32"`
	ShowWithdrawAddress      bool                                  `json:"show_withdraw_address"`
	WithdrawAddress          []byte                                `json:"withdraw_address" ssz-size:"20"`
	IsIzar                   bool                                  `json:"is_izar"`
	MaxEffectiveBalance      uint64                                `json:"max_effective_balance"`
	PQRegistration           *ValidatorPagePQRegistration          `json:"pq_registration,omitempty" ssz-type:"optional"`
	ShowAttestingRole        bool                                  `json:"show_attesting_role"`
	AttestingRole            string                                `json:"attesting_role"`
	AttestingRoleEpoch       uint64                                `json:"attesting_role_epoch"`
	AttestingCoreRank        uint64                                `json:"attesting_core_rank"`
	ExitReason               string                                `json:"exit_reason"`
	ExitReasonSlot           uint64                                `json:"exit_reason_slot"`
	ExitReasonSlashing       bool                                  `json:"exit_reason_slashing"`
	ExitReasonSlashingReason uint64                                `json:"exit_reason_slashing_reason"`
	ExitReasonVoluntaryExit  bool                                  `json:"exit_reason_voluntary_exit"`
	ExitReasonWithdrawal     bool                                  `json:"exit_reason_withdrawal"`
	ExitReasonConsolidation  bool                                  `json:"exit_reason_consolidation"`
	ExitReasonTargetIndex    uint64                                `json:"exit_reason_target_index"`
	ExitReasonTargetName     string                                `json:"exit_reason_target_name"`
	ExitReasonTxHash         []byte                                `json:"exit_reason_tx_hash" ssz-size:"32"`
	ExitReasonTxDetails      *ValidatorPageDataWithdrawalTxDetails `json:"exit_reason_tx_details" ssz-type:"optional"`
	QueuedDepositCount       uint64                                `json:"queued_deposit_count"`

	AttestationInclusionCount    uint64  `json:"attestation_inclusion_count"`
	AttestationInclusionAvgDelay float64 `json:"attestation_inclusion_avg_delay"`

	TabView         string `json:"tab_view"`
	ElectraIsActive bool   `json:"electra_is_active"`

	ShowPQRegistrations bool `json:"show_pq_registrations"`

	RecentBlocks                        []*ValidatorPageDataBlock              `json:"recent_blocks"`
	RecentBlockCount                    uint64                                 `json:"recent_block_count"`
	RecentAttestations                  []*ValidatorPageDataAttestation        `json:"recent_attestations"`
	RecentAttestationCount              uint64                                 `json:"recent_attestation_count"`
	RecentDeposits                      []*ValidatorPageDataDeposit            `json:"recent_deposits"`
	RecentDepositCount                  uint64                                 `json:"recent_deposit_count"`
	AdditionalInitiatedDepositCount     uint64                                 `json:"additional_initiated_deposit_count"`
	AdditionalIncludedDepositCount      uint64                                 `json:"additional_included_deposit_count"`
	ConsolidationRequests               []*ValidatorPageDataConsolidation      `json:"consolidation_requests"`
	ConsolidationRequestCount           uint64                                 `json:"consolidation_request_count"`
	AdditionalConsolidationRequestCount uint64                                 `json:"additional_consolidation_request_count"`
	WithdrawalRequests                  []*ValidatorPageDataWithdrawal         `json:"withdrawal_requests"`
	WithdrawalRequestCount              uint64                                 `json:"withdrawal_request_count"`
	AdditionalWithdrawalRequestCount    uint64                                 `json:"additional_withdrawal_request_count"`
	Withdrawals                         []*ValidatorPageDataBeaconWithdrawal   `json:"withdrawals"`
	WithdrawalCount                     uint64                                 `json:"withdrawal_count"`
	AdditionalWithdrawalCount           uint64                                 `json:"additional_withdrawal_count"`
	PQRegistrations                     []*PQRegistrationsPageDataRegistration `json:"pq_registrations"`
	PQRegistrationCount                 uint64                                 `json:"pq_registration_count"`
	AdditionalPQRegistrationCount       uint64                                 `json:"additional_pq_registration_count"`

	EnsNameData
}

type ValidatorPageDataBlock struct {
	Epoch        uint64    `json:"epoch"`
	Slot         uint64    `json:"slot"`
	WithEthBlock bool      `json:"with_eth_block"`
	EthBlock     uint64    `json:"eth_block"`
	Ts           time.Time `json:"ts"`
	Status       uint64    `json:"status"`
	BlockRoot    string    `json:"block_root"`
	Graffiti     []byte    `json:"graffiti"`
	UpgradeLink  string    `json:"upgrade_link"`
	UpgradeTitle string    `json:"upgrade_title"`
	UpgradeIcon  string    `json:"upgrade_icon"`
}

type ValidatorPageDataAttestation struct {
	Epoch          uint64    `json:"epoch"`
	Time           time.Time `json:"time"`
	Status         uint64    `json:"status"`
	Missed         bool      `json:"missed"`
	HasDuty        bool      `json:"has_duty"`
	Scheduled      bool      `json:"scheduled"`
	Slot           uint64    `json:"slot"`
	InclusionSlot  uint64    `json:"inclusion_slot"`
	InclusionRoot  []byte    `json:"inclusion_root" ssz-size:"32"`
	InclusionDelay uint64    `json:"inclusion_delay"`
}

type ValidatorPageDataDeposit struct {
	Index              uint64                             `json:"index"`
	HasIndex           bool                               `json:"has_index"`
	PublicKey          []byte                             `json:"pubkey" ssz-size:"48"`
	WithdrawalCreds    []byte                             `json:"withdrawal_creds" ssz-size:"32"`
	Amount             uint64                             `json:"amount"`
	Slot               uint64                             `json:"slot"`
	SlotRoot           []byte                             `json:"slot_root" ssz-size:"32"`
	Time               time.Time                          `json:"time"`
	Orphaned           bool                               `json:"orphaned"`
	ValidatorStatus    string                             `json:"vstatus"`
	ShowUpcheck        bool                               `json:"show_upcheck"`
	UpcheckActivity    uint8                              `json:"upcheck_act"`
	UpcheckMaximum     uint8                              `json:"upcheck_max"`
	IsQueued           bool                               `json:"is_queued"`
	QueuePosition      uint64                             `json:"queue_position"`
	EstimatedTime      time.Time                          `json:"estimated_time"`
	DepositorAddress   []byte                             `json:"depositor_address" ssz-size:"20"`
	HasTransaction     bool                               `json:"has_transaction"`
	TransactionDetails *ValidatorPageDataDepositTxDetails `json:"tx_details" ssz-type:"optional"`
	InvalidSignature   bool                               `json:"invalid_signature"`
	TransactionHash    []byte                             `json:"tx_hash" ssz-size:"32"`
	ValidatorExists    bool                               `json:"validator_exists"`
	ValidatorIndex     uint64                             `json:"validator_index"`
	ValidatorName      string                             `json:"validator_name"`
}

type ValidatorPageDataDepositTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}

type ValidatorPageDataConsolidation struct {
	IsIncluded           bool      `json:"is_included"`
	SlotNumber           uint64    `json:"slot"`
	SlotRoot             []byte    `json:"slot_root" ssz-size:"32"`
	Time                 time.Time `json:"time"`
	Status               uint64    `json:"status"`
	Result               uint8     `json:"result"`
	ResultMessage        string    `json:"result_message"`
	TxStatus             uint64    `json:"tx_status"`
	SourceAddr           []byte    `json:"src_addr" ssz-size:"20"`
	SourceValidatorValid bool      `json:"src_vvalid"`
	SourceValidatorIndex uint64    `json:"src_vindex"`
	SourceValidatorName  string    `json:"src_vname"`
	SourcePublicKey      []byte    `json:"src_pubkey" ssz-size:"48"`
	TargetValidatorValid bool      `json:"tgt_vvalid"`
	TargetValidatorIndex uint64    `json:"tgt_vindex"`
	TargetValidatorName  string    `json:"tgt_vname"`
	TargetPublicKey      []byte    `json:"tgt_pubkey" ssz-size:"48"`
	LinkedTransaction    bool      `json:"linked_tx"`
	TransactionHash      []byte    `json:"tx_hash" ssz-size:"32"`

	TransactionDetails *ValidatorPageDataConsolidationTxDetails `json:"tx_details" ssz-type:"optional"`
}

type ValidatorPageDataConsolidationTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}

type ValidatorPageDataWithdrawal struct {
	IsIncluded        bool      `json:"is_included"`
	SlotNumber        uint64    `json:"slot"`
	SlotRoot          []byte    `json:"slot_root" ssz-size:"32"`
	Time              time.Time `json:"time"`
	Status            uint64    `json:"status"`
	Result            uint8     `json:"result"`
	ResultMessage     string    `json:"result_message"`
	TxStatus          uint64    `json:"tx_status"`
	SourceAddr        []byte    `json:"source_addr" ssz-size:"20"`
	Amount            uint64    `json:"amount"`
	LinkedTransaction bool      `json:"linked_tx"`
	TransactionHash   []byte    `json:"tx_hash" ssz-size:"32"`

	TransactionDetails *ValidatorPageDataWithdrawalTxDetails `json:"tx_details" ssz-type:"optional"`
}

type ValidatorPageDataWithdrawalTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}

// ValidatorPageDataBeaconWithdrawal represents a beacon chain withdrawal on the validator page.
type ValidatorPageDataBeaconWithdrawal struct {
	SlotNumber  uint64    `json:"slot"`
	BlockRoot   []byte    `json:"block_root" ssz-size:"32"`
	BlockNumber uint64    `json:"block_number"`
	Time        time.Time `json:"time"`
	Orphaned    bool      `json:"orphaned"`
	Type        uint8     `json:"type"`
	Address     []byte    `json:"address" ssz-size:"20"`
	Amount      uint64    `json:"amount"`
	RefSlot     uint64    `json:"ref_slot"`
	RefSlotRoot []byte    `json:"ref_slot_root" ssz-size:"32"`
}

// ValidatorPagePQRegistration is the PQ registration (EIP-8483) of a validator: its own
// key material, or a consolidation into another registered validator.
type ValidatorPagePQRegistration struct {
	PQData          []byte `json:"pq_data,omitempty"`
	IsConsolidation bool   `json:"is_consolidation"`
	TargetIndex     uint64 `json:"target_index"`
	TargetName      string `json:"target_name"`
	SweepThreshold  uint64 `json:"sweep_threshold"`
	Slot            uint64 `json:"slot"`
}
