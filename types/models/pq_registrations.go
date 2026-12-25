package models

import (
	"time"
)

// PQRegistrationsPageData is a struct to hold info for the included EIP-8483 PQ registrations page
type PQRegistrationsPageData struct {
	IsBuilder        bool   `json:"is_builder"`
	FilterMinSlot    uint64 `json:"filter_mins"`
	FilterMaxSlot    uint64 `json:"filter_maxs"`
	FilterMinIndex   uint64 `json:"filter_mini"`
	FilterMaxIndex   uint64 `json:"filter_maxi"`
	FilterName       string `json:"filter_name"`
	FilterPubKey     string `json:"filter_pubkey"`
	FilterSourceAddr string `json:"filter_source"`
	FilterTarget     string `json:"filter_target"`
	FilterOwner      string `json:"filter_owner"`
	FilterStatus     string `json:"filter_status"`
	FilterOrphaned   uint8  `json:"filter_orphaned"`
	RegisteredCount  uint64 `json:"registered_count"`

	Registrations     []*PQRegistrationsPageDataRegistration `json:"registrations"`
	RegistrationCount uint64                                 `json:"registration_count"`
	FirstIndex        uint64                                 `json:"first_index"`
	LastIndex         uint64                                 `json:"last_index"`

	IsDefaultPage    bool   `json:"default_page"`
	TotalPages       uint64 `json:"total_pages"`
	PageSize         uint64 `json:"page_size"`
	CurrentPageIndex uint64 `json:"page_index"`
	PrevPageIndex    uint64 `json:"prev_page_index"`
	NextPageIndex    uint64 `json:"next_page_index"`
	LastPageIndex    uint64 `json:"last_page_index"`

	FirstPageLink string `json:"first_page_link"`
	PrevPageLink  string `json:"prev_page_link"`
	NextPageLink  string `json:"next_page_link"`
	LastPageLink  string `json:"last_page_link"`

	UrlParams []UrlParam `json:"url_params"`

	EnsNameData
}

type PQRegistrationsPageDataRegistration struct {
	SlotNumber          uint64                   `json:"slot"`
	SlotRoot            []byte                   `json:"slot_root" ssz-size:"32"`
	Time                time.Time                `json:"time"`
	Orphaned            bool                     `json:"orphaned"`
	SourceAddress       []byte                   `json:"source_address" ssz-size:"20"`
	PublicKey           []byte                   `json:"pubkey" ssz-size:"48"`
	HasOwner            bool                     `json:"has_owner"`
	OwnerIndex          uint64                   `json:"owner_index"`
	OwnerName           string                   `json:"owner_name"`
	PQData              []byte                   `json:"pq_data" ssz-max:"128"`
	SweepThreshold      uint64                   `json:"sweep_threshold"`
	IsConsolidation     bool                     `json:"is_consolidation"`
	TargetPublicKey     []byte                   `json:"target_pubkey" ssz-max:"48"`
	HasTarget           bool                     `json:"has_target"`
	TargetIndex         uint64                   `json:"target_index"`
	TargetName          string                   `json:"target_name"`
	Result              uint8                    `json:"result"`
	ResultMessage       string                   `json:"result_message"`
	IsApplied           bool                     `json:"is_applied"`
	IsRejected          bool                     `json:"is_rejected"`
	IsCurrent           bool                     `json:"is_current"`
	HasTransaction      bool                     `json:"has_transaction"`
	TransactionHash     []byte                   `json:"tx_hash" ssz-size:"32"`
	TransactionOrphaned bool                     `json:"tx_orphaned"`
	TransactionDetails  *PQRegistrationTxDetails `json:"tx_details" ssz-type:"optional"`
}

type PQRegistrationTxDetails struct {
	BlockNumber uint64 `json:"block"`
	BlockHash   string `json:"block_hash"`
	BlockTime   uint64 `json:"block_time"`
	TxOrigin    string `json:"tx_origin"`
	TxTarget    string `json:"tx_target"`
	TxHash      string `json:"tx_hash"`
}

// ElPQRegistrationsPageData is a struct to hold info for the EIP-8483 PQ registration request transactions page
type ElPQRegistrationsPageData struct {
	IsBuilder        bool   `json:"is_builder"`
	FilterMinBlock   uint64 `json:"filter_minb"`
	FilterMaxBlock   uint64 `json:"filter_maxb"`
	FilterMinIndex   uint64 `json:"filter_mini"`
	FilterMaxIndex   uint64 `json:"filter_maxi"`
	FilterName       string `json:"filter_name"`
	FilterPubKey     string `json:"filter_pubkey"`
	FilterSourceAddr string `json:"filter_source"`
	FilterTarget     string `json:"filter_target"`
	FilterOwner      string `json:"filter_owner"`
	FilterOrphaned   uint8  `json:"filter_orphaned"`

	Requests     []*ElPQRegistrationsPageDataRequest `json:"requests"`
	RequestCount uint64                              `json:"request_count"`
	FirstIndex   uint64                              `json:"first_index"`
	LastIndex    uint64                              `json:"last_index"`

	IsDefaultPage    bool   `json:"default_page"`
	TotalPages       uint64 `json:"total_pages"`
	PageSize         uint64 `json:"page_size"`
	CurrentPageIndex uint64 `json:"page_index"`
	PrevPageIndex    uint64 `json:"prev_page_index"`
	NextPageIndex    uint64 `json:"next_page_index"`
	LastPageIndex    uint64 `json:"last_page_index"`

	FirstPageLink string `json:"first_page_link"`
	PrevPageLink  string `json:"prev_page_link"`
	NextPageLink  string `json:"next_page_link"`
	LastPageLink  string `json:"last_page_link"`

	UrlParams []UrlParam `json:"url_params"`

	EnsNameData
}

type ElPQRegistrationsPageDataRequest struct {
	BlockNumber         uint64                   `json:"block"`
	BlockTime           time.Time                `json:"block_time"`
	TransactionHash     []byte                   `json:"tx_hash" ssz-size:"32"`
	TransactionOrphaned bool                     `json:"tx_orphaned"`
	TransactionDetails  *PQRegistrationTxDetails `json:"tx_details" ssz-type:"optional"`
	TxSender            []byte                   `json:"tx_sender" ssz-size:"20"`
	SourceAddress       []byte                   `json:"source_address" ssz-size:"20"`
	PublicKey           []byte                   `json:"pubkey" ssz-size:"48"`
	HasOwner            bool                     `json:"has_owner"`
	OwnerIndex          uint64                   `json:"owner_index"`
	OwnerName           string                   `json:"owner_name"`
	PQData              []byte                   `json:"pq_data" ssz-max:"128"`
	SweepThreshold      uint64                   `json:"sweep_threshold"`
	IsConsolidation     bool                     `json:"is_consolidation"`
	TargetPublicKey     []byte                   `json:"target_pubkey" ssz-max:"48"`
	HasTarget           bool                     `json:"has_target"`
	TargetIndex         uint64                   `json:"target_index"`
	TargetName          string                   `json:"target_name"`
	HasFee              bool                     `json:"has_fee"`
	Fee                 uint64                   `json:"fee"`
	IsIncluded          bool                     `json:"is_included"`
	IsQueued            bool                     `json:"is_queued"`
	SlotNumber          uint64                   `json:"slot"`
	SlotRoot            []byte                   `json:"slot_root" ssz-size:"32"`
	RequestOrphaned     bool                     `json:"request_orphaned"`
	Result              uint8                    `json:"result"`
	ResultMessage       string                   `json:"result_message"`
	IsApplied           bool                     `json:"is_applied"`
	IsRejected          bool                     `json:"is_rejected"`
}
