package dbtypes

import (
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

type AssignedSlot struct {
	Slot     uint64 `db:"slot"`
	Proposer uint64 `db:"proposer"`
	Block    *Slot  `db:"block"`
}

type BlockStatus struct {
	Root   []byte     `db:"root"`
	Status SlotStatus `db:"status"`
}

type BlockBlobCount struct {
	Root         []byte `db:"root"`
	EthBlockHash []byte `db:"eth_block_hash"`
	BlobCount    uint64 `db:"blob_count"`
}

type BlockHead struct {
	Slot       uint64 `db:"slot"`
	Root       []byte `db:"root"`
	ParentRoot []byte `db:"parent_root"`
	ForkId     uint64 `db:"fork_id"`
	BlockUid   uint64 `db:"block_uid"`
}

type AssignedBlob struct {
	Root       []byte `db:"root"`
	Commitment []byte `db:"commitment"`
	Slot       uint64 `db:"slot"`
	Blob       *Blob  `db:"blob"`
}

type UnfinalizedBlockFilter struct {
	MinSlot  uint64
	MaxSlot  uint64
	WithBody bool
}

type PayloadStatusMask uint8

const (
	PayloadStatusMaskMissing   PayloadStatusMask = 0x01
	PayloadStatusMaskCanonical PayloadStatusMask = 0x02
	PayloadStatusMaskOrphaned  PayloadStatusMask = 0x04

	PayloadStatusMaskAll PayloadStatusMask = 0x07
)

type BlockFilter struct {
	Graffiti             string
	InvertGraffiti       bool
	ExtraData            string
	InvertExtraData      bool
	ProposerIndex        *uint64
	ProposerName         string
	InvertProposer       bool
	WithOrphaned         uint8
	WithMissing          uint8
	WithPayloadMask      PayloadStatusMask
	MinSyncParticipation *float32
	MaxSyncParticipation *float32
	MinExecTime          *uint32
	MaxExecTime          *uint32
	MinTxCount           *uint64
	MaxTxCount           *uint64
	MinBlobCount         *uint64
	MaxBlobCount         *uint64
	Slot                 *uint64  // Filter by specific slot number
	BlockRoot            []byte   // Filter by specific block root
	BlockUids            []uint64 // Filter by specific block UIDs (slot << 16 | unique_index)
	ForkIds              []uint64 // Filter by fork IDs
	EthBlockNumber       *uint64  // Filter by EL block number
	EthBlockHash         []byte   // Filter by EL block hash
	EthBlockParentHash   []byte   // Filter by EL block parent hash
	BuilderIndex         *int64   // Filter by builder index (-1 for self-built blocks)
	InvertBuilder        bool     // Invert the builder index filter (exclude matches)
	MinGasUsed           *uint64  // Filter by minimum gas used
	MaxGasUsed           *uint64  // Filter by maximum gas used
	MinGasLimit          *uint64  // Filter by minimum gas limit
	MaxGasLimit          *uint64  // Filter by maximum gas limit
	MinBlockSize         *uint64  // Filter by minimum block size (bytes)
	MaxBlockSize         *uint64  // Filter by maximum block size (bytes)
	WithMevBlock         uint8    // 0=hide mev, 1=show all, 2=mev only
	WithBuilderBlock     uint8    // 0=all (default), 1=builder-built only, 2=self-built only
	MinEpoch             *uint64  // Filter by minimum epoch
	MaxEpoch             *uint64  // Filter by maximum epoch
	MinSlot              *uint64  // Filter by minimum slot (derived from MinEpoch)
	MaxSlot              *uint64  // Filter by maximum slot (derived from MaxEpoch)
}

type MevBlockFilter struct {
	MinSlot       uint64
	MaxSlot       uint64
	MinIndex      uint64
	MaxIndex      uint64
	ProposerName  string
	BuilderPubkey []byte
	Proposed      []uint8
	MevRelay      []uint8
}

type DepositTxFilter struct {
	MinIndex            uint64
	MaxIndex            uint64
	Address             []byte
	TargetAddress       []byte
	PublicKey           []byte
	PublicKeys          [][]byte
	WithdrawalAddress   []byte
	WithdrawalCredTypes []uint8
	ValidatorName       string
	MinAmount           uint64
	MaxAmount           uint64
	WithOrphaned        uint8
	WithValid           uint8
}

type DepositFilter struct {
	MinIndex      uint64
	MaxIndex      uint64
	PublicKey     []byte
	ValidatorName string
	MinAmount     uint64
	MaxAmount     uint64
	WithOrphaned  uint8
}

type VoluntaryExitFilter struct {
	MinSlot       uint64
	MaxSlot       uint64
	MinIndex      uint64
	MaxIndex      uint64
	ValidatorName string
	WithOrphaned  uint8
}

type SlashingFilter struct {
	MinSlot       uint64
	MaxSlot       uint64
	MinIndex      uint64
	MaxIndex      uint64
	ValidatorName string
	SlasherName   string
	WithOrphaned  uint8
	WithReason    SlashingReason
}

type WithdrawalRequestFilter struct {
	MinSlot       uint64
	MaxSlot       uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	ValidatorName string
	MinAmount     *uint64
	MaxAmount     *uint64
	WithOrphaned  uint8
}

type WithdrawalRequestTxFilter struct {
	MinDequeue    uint64
	MaxDequeue    uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	ValidatorName string
	MinAmount     *uint64
	MaxAmount     *uint64
	WithOrphaned  uint8
}

type ConsolidationRequestFilter struct {
	MinSlot          uint64
	MaxSlot          uint64
	PublicKey        []byte
	SourceAddress    []byte
	MinSrcIndex      uint64
	MaxSrcIndex      uint64
	SrcValidatorName string
	MinTgtIndex      uint64
	MaxTgtIndex      uint64
	TgtValidatorName string
	WithOrphaned     uint8
}

type PQRegistrationFilter struct {
	Builder       bool
	MinSlot       uint64
	MaxSlot       uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	OwnerName     string
	OwnerIndex    *uint64
	TargetIndex   *uint64
	PQData        []byte
	Results       []uint8
	WithOrphaned  uint8
}

type PQRegistrationTxFilter struct {
	Builder       bool
	MinBlock      uint64
	MaxBlock      uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	OwnerName     string
	OwnerIndex    *uint64
	TargetIndex   *uint64
	PQData        []byte
	WithOrphaned  uint8
}

type ConsolidationRequestTxFilter struct {
	MinDequeue       uint64
	MaxDequeue       uint64
	PublicKey        []byte
	SourceAddress    []byte
	MinSrcIndex      uint64
	MaxSrcIndex      uint64
	SrcValidatorName string
	MinTgtIndex      uint64
	MaxTgtIndex      uint64
	TgtValidatorName string
	WithOrphaned     uint8
}

type BuilderDepositFilter struct {
	MinSlot      uint64
	MaxSlot      uint64
	PublicKey    []byte
	MinIndex     uint64
	MaxIndex     uint64
	MinAmount    *uint64
	MaxAmount    *uint64
	WithOrphaned uint8
}

type BuilderDepositTxFilter struct {
	MinDequeue    uint64
	MaxDequeue    uint64
	PublicKey     []byte
	Address       []byte
	TargetAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	MinAmount     *uint64
	MaxAmount     *uint64
}

type BuilderExitFilter struct {
	MinSlot       uint64
	MaxSlot       uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
	WithOrphaned  uint8
}

type BuilderExitTxFilter struct {
	MinDequeue    uint64
	MaxDequeue    uint64
	PublicKey     []byte
	SourceAddress []byte
	MinIndex      uint64
	MaxIndex      uint64
}

type ValidatorOrder uint8

const (
	ValidatorOrderIndexAsc ValidatorOrder = iota
	ValidatorOrderIndexDesc
	ValidatorOrderPubKeyAsc
	ValidatorOrderPubKeyDesc
	ValidatorOrderBalanceAsc
	ValidatorOrderBalanceDesc
	ValidatorOrderActivationEpochAsc
	ValidatorOrderActivationEpochDesc
	ValidatorOrderExitEpochAsc
	ValidatorOrderExitEpochDesc
	ValidatorOrderWithdrawableEpochAsc
	ValidatorOrderWithdrawableEpochDesc
)

type ValidatorFilter struct {
	MinIndex            *uint64
	MaxIndex            *uint64
	Indices             []phase0.ValidatorIndex
	PubKey              []byte
	WithdrawalAddress   []byte
	WithdrawalCreds     []byte
	WithdrawalCredTypes []uint8
	ValidatorName       string
	Status              []v1.ValidatorState

	OrderBy ValidatorOrder
	Limit   uint64
	Offset  uint64
}

// Builder filter types

type BuilderOrder uint8

const (
	BuilderOrderIndexAsc BuilderOrder = iota
	BuilderOrderIndexDesc
	BuilderOrderPubKeyAsc
	BuilderOrderPubKeyDesc
	BuilderOrderBalanceAsc
	BuilderOrderBalanceDesc
	BuilderOrderDepositEpochAsc
	BuilderOrderDepositEpochDesc
	BuilderOrderWithdrawableEpochAsc
	BuilderOrderWithdrawableEpochDesc
)

type BuilderStatus uint8

const (
	BuilderStatusActiveFilter BuilderStatus = iota
	BuilderStatusExitedFilter
	BuilderStatusSupersededFilter
)

type BuilderFilter struct {
	MinIndex         *uint64
	MaxIndex         *uint64
	PubKey           []byte
	ExecutionAddress []byte
	Status           []BuilderStatus

	OrderBy BuilderOrder
	Limit   uint64
	Offset  uint64
}

// EL Explorer filters

type ElTransactionFilter struct {
	FromID     uint64
	ToID       uint64
	Reverted   *bool
	MinGasUsed *uint64
	MaxGasUsed *uint64
	// MinSlot/MaxSlot bound the tx_uid sort key directly (free range scan).
	MinSlot   *uint64
	MaxSlot   *uint64
	MinAmount *float64
	MaxAmount *float64
	MinTip    *float64
	MaxTip    *float64
	TxTypes   []uint8 // tx_type IN (...) (predicate)
}

type ElTokenFilter struct {
	Contract []byte
	Name     string
	Symbol   string
}

type ElTokenTransferFilter struct {
	TokenID    *uint64
	FromID     uint64
	ToID       uint64
	MinAmount  *float64
	MaxAmount  *float64
	MinSlot    *uint64 // bounds tx_uid sort key (free range scan)
	MaxSlot    *uint64
	TokenTypes []uint8 // token_type IN (...)
}

type WithdrawalFilter struct {
	MinIndex      uint64
	MaxIndex      uint64
	ValidatorName string
	AccountID     *uint64
	Types         []uint8
	MinAmount     *uint64
	MaxAmount     *uint64
	MinSlot       *uint64 // Filter by minimum slot (inclusive)
	MaxSlot       *uint64 // Filter by maximum slot (inclusive)
	WithOrphaned  uint8   // 0=canonical only, 1=all, 2=orphaned only
}
