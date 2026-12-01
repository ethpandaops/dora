package models

import (
	"time"
)

// SlotsPageData is a struct to hold info for the slots page
type SlotsFilteredPageData struct {
	FilterGraffiti         string `json:"filter_graffiti"`
	FilterInvertGraffiti   bool   `json:"filter_invert_graffiti"`
	FilterExtraData        string `json:"filter_extra_data"`
	FilterInvertExtraData  bool   `json:"filter_invert_extra_data"`
	FilterProposer         string `json:"filter_proposer"`
	FilterProposerName     string `json:"filter_pname"`
	FilterInvertProposer   bool   `json:"filter_invert_proposer"`
	FilterStatusMissing    bool   `json:"filter_status_missing"`
	FilterStatusCanonical  bool   `json:"filter_status_canonical"`
	FilterStatusOrphaned   bool   `json:"filter_status_orphaned"`
	FilterPayloadMissing   bool   `json:"filter_payload_missing"`
	FilterPayloadCanonical bool   `json:"filter_payload_canonical"`
	FilterPayloadOrphaned  bool   `json:"filter_payload_orphaned"`
	FilterMinSyncAgg       string `json:"filter_min_sync"`
	FilterMaxSyncAgg       string `json:"filter_max_sync"`
	FilterMinExecTime      string `json:"filter_min_exec"`
	FilterMaxExecTime      string `json:"filter_max_exec"`
	FilterMinTxCount       string `json:"filter_min_tx"`
	FilterMaxTxCount       string `json:"filter_max_tx"`
	FilterMinBlobCount     string `json:"filter_min_blob"`
	FilterMaxBlobCount     string `json:"filter_max_blob"`
	FilterForkIds          string `json:"filter_fork_ids"`
	FilterMinSlot          string `json:"filter_min_slot"`
	FilterMaxSlot          string `json:"filter_max_slot"`
	FilterBuilder          string `json:"filter_builder"`
	FilterInvertBuilder    bool   `json:"filter_invert_builder"`
	FilterWithBuilder      uint8  `json:"filter_builder_block"`

	DisplayEpoch          bool    `json:"dp_epoch"`
	DisplaySlot           bool    `json:"dp_slot"`
	DisplayStatus         bool    `json:"dp_status"`
	DisplayTime           bool    `json:"dp_time"`
	DisplayProposer       bool    `json:"dp_proposer"`
	DisplayAttestations   bool    `json:"dp_attestations"`
	DisplayDeposits       bool    `json:"dp_deposits"`
	DisplaySlashings      bool    `json:"dp_slashings"`
	DisplayTxCount        bool    `json:"dp_txcount"`
	DisplaySyncAgg        bool    `json:"dp_syncagg"`
	DisplayGraffiti       bool    `json:"dp_graffiti"`
	DisplayElExtraData    bool    `json:"dp_elextra"`
	DisplayGasUsage       bool    `json:"dp_gasusage"`
	DisplayGasLimit       bool    `json:"dp_gaslimit"`
	DisplayMevBlock       bool    `json:"dp_mevblock"`
	DisplayBlockSize      bool    `json:"dp_blocksize"`
	DisplayRecvDelay      bool    `json:"dp_recvdelay"`
	DisplayExecTime       bool    `json:"dp_exectime"`
	DisplayBuilder        bool    `json:"dp_builder"`
	DisplayBuilderPayment bool    `json:"dp_builderpayment"`
	BuilderPaymentQuorum  float64 `json:"builder_payment_quorum"`
	DisplayColCount       uint64  `json:"display_col_count"`

	HasSnooperClients bool `json:"has_snooper_clients"`
	IsGloasActive     bool `json:"is_gloas_active"`

	Slots     []*SlotsFilteredPageDataSlot `json:"slots"`
	SlotCount uint64                       `json:"slot_count"`
	FirstSlot uint64                       `json:"first_slot"`
	LastSlot  uint64                       `json:"last_slot"`

	IsDefaultPage    bool   `json:"default_page"`
	TotalPages       uint64 `json:"total_pages"`
	PageSize         uint64 `json:"page_size"`
	CurrentPageIndex uint64 `json:"page_index"`
	CurrentPageSlot  uint64 `json:"page_slot"`
	PrevPageIndex    uint64 `json:"prev_page_index"`
	PrevPageSlot     uint64 `json:"prev_page_slot"`
	NextPageIndex    uint64 `json:"next_page_index"`
	NextPageSlot     uint64 `json:"next_page_slot"`
	LastPageSlot     uint64 `json:"last_page_slot"`

	FirstPageLink string `json:"first_page_link"`
	PrevPageLink  string `json:"prev_page_link"`
	NextPageLink  string `json:"next_page_link"`
	LastPageLink  string `json:"last_page_link"`

	UrlParams []UrlParam `json:"url_params"`
}

type SlotsFilteredPageDataSlot struct {
	Slot                    uint64                `json:"slot"`
	Epoch                   uint64                `json:"epoch"`
	Ts                      time.Time             `json:"ts"`
	Finalized               bool                  `json:"scheduled"`
	Scheduled               bool                  `json:"finalized"`
	Status                  uint8                 `json:"status"`
	PayloadStatus           uint8                 `json:"payload_status"`
	Safe                    bool                  `json:"safe"`
	Synchronized            bool                  `json:"synchronized"`
	Proposer                uint64                `json:"proposer"`
	ProposerName            string                `json:"proposer_name"`
	AttestationCount        uint64                `json:"attestation_count"`
	DepositCount            uint64                `json:"deposit_count"`
	ExitCount               uint64                `json:"exit_count"`
	ProposerSlashingCount   uint64                `json:"proposer_slashing_count"`
	AttesterSlashingCount   uint64                `json:"attester_slashing_count"`
	SyncParticipation       float64               `json:"sync_participation"`
	EthTransactionCount     uint64                `json:"eth_transaction_count"`
	BlobCount               uint64                `json:"blob_count"`
	WithEthBlock            bool                  `json:"with_eth_block"`
	EthBlockNumber          uint64                `json:"eth_block_number"`
	Graffiti                []byte                `json:"graffiti"`
	ElExtraData             []byte                `json:"el_extra_data"`
	GasUsed                 uint64                `json:"gas_used"`
	GasLimit                uint64                `json:"gas_limit"`
	BlockSize               uint64                `json:"block_size"`
	BlockRoot               []byte                `json:"block_root" ssz-size:"32"`
	ParentRoot              []byte                `json:"parent_root" ssz-size:"32"`
	RecvDelay               int32                 `json:"recv_delay"`
	MinExecTime             uint32                `json:"min_exec_time"`
	MaxExecTime             uint32                `json:"max_exec_time"`
	AvgExecTime             uint32                `json:"avg_exec_time"`
	ExecutionTimes          []ExecutionTimeDetail `json:"execution_times"`
	IsMevBlock              bool                  `json:"is_mev_block"`
	MevBlockRelays          string                `json:"mev_block_relays"`
	HasBuilder              bool                  `json:"has_builder"`
	BuilderIndex            uint64                `json:"builder_index"`
	BuilderName             string                `json:"builder_name"`
	BuilderURL              string                `json:"builder_url"`
	HasBuilderPayment       bool                  `json:"has_builder_payment"`
	BuilderPaymentWeight    uint64                `json:"builder_payment_weight"`
	BuilderPaymentBase      uint64                `json:"builder_payment_base"`
	BuilderPaymentPercent   float64               `json:"builder_payment_percent"`
	BuilderPaymentMetQuorum bool                  `json:"builder_payment_met_quorum"`
	UpgradeLink             string                `json:"upgrade_link"`
	UpgradeTitle            string                `json:"upgrade_title"`
	UpgradeIcon             string                `json:"upgrade_icon"`
}
