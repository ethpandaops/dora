package dbtypes

import (
	"database/sql/driver"
	"fmt"
)

type ExplorerState struct {
	Key   string `db:"key"`
	Value string `db:"value"`
}

type ValidatorName struct {
	Index uint64 `db:"index"`
	Name  string `db:"name"`
}

type UpgradoorWindow struct {
	Lease    string `db:"lease"`
	ValStart uint64 `db:"val_start"`
	ValEnd   uint64 `db:"val_end"`
	Host     string `db:"host"`
	FromSlot uint64 `db:"from_slot"`
	ToSlot   uint64 `db:"to_slot"`
	Work     string `db:"work"`
	Failed   bool   `db:"failed"`
}

// ValidatorNameSnapshot describes one historic validator name assignment period:
// the range rows referencing it via snapshot_slot are valid for [StartSlot, EndSlot)
// resp. [StartTime, EndTime). The last snapshot is open-ended (math.MaxInt64 bounds).
type ValidatorNameSnapshot struct {
	StartSlot  uint64 `db:"start_slot"`
	EndSlot    uint64 `db:"end_slot"`
	StartTime  uint64 `db:"start_time"`
	EndTime    uint64 `db:"end_time"`
	RangesHash string `db:"ranges_hash"`
}

// ValidatorNameRange assigns a name to the validator index range [StartIndex, EndIndex]
// during the snapshot period identified by SnapshotSlot. Ranges within a snapshot are
// disjoint, which allows point lookups via a single top-1 index descent.
type ValidatorNameRange struct {
	SnapshotSlot uint64 `db:"snapshot_slot"`
	StartIndex   uint64 `db:"start_index"`
	EndIndex     uint64 `db:"end_index"`
	Name         string `db:"name"`
}

type SlotStatus uint8

const (
	Missing SlotStatus = iota
	Canonical
	Orphaned
)

type PayloadStatus uint8

const (
	PayloadStatusMissing PayloadStatus = iota
	PayloadStatusCanonical
	PayloadStatusOrphaned
)

type MissedSlot struct {
	Slot     uint64     `db:"slot"`
	Proposer uint64     `db:"proposer"`
	Status   SlotStatus `db:"status"`
}

type Slot struct {
	Slot                  uint64        `db:"slot"`
	Proposer              uint64        `db:"proposer"`
	Status                SlotStatus    `db:"status"`
	Root                  []byte        `db:"root"`
	ParentRoot            []byte        `db:"parent_root"`
	StateRoot             []byte        `db:"state_root"`
	Graffiti              []byte        `db:"graffiti"`
	GraffitiText          string        `db:"graffiti_text"`
	AttestationCount      uint64        `db:"attestation_count"`
	DepositCount          uint64        `db:"deposit_count"`
	ExitCount             uint64        `db:"exit_count"`
	WithdrawCount         uint64        `db:"withdraw_count"`
	WithdrawAmount        uint64        `db:"withdraw_amount"`
	AttesterSlashingCount uint64        `db:"attester_slashing_count"`
	ProposerSlashingCount uint64        `db:"proposer_slashing_count"`
	BLSChangeCount        uint64        `db:"bls_change_count"`
	EthTransactionCount   uint64        `db:"eth_transaction_count"`
	BlobCount             uint64        `db:"blob_count"`
	EthGasUsed            uint64        `db:"eth_gas_used"`
	EthGasLimit           uint64        `db:"eth_gas_limit"`
	EthBaseFee            uint64        `db:"eth_base_fee"`
	EthFeeRecipient       []byte        `db:"eth_fee_recipient"`
	EthBlockNumber        *uint64       `db:"eth_block_number"`
	EthBlockHash          []byte        `db:"eth_block_hash"`
	EthBlockParentHash    []byte        `db:"eth_block_parent_hash"`
	EthBlockExtra         []byte        `db:"eth_block_extra"`
	EthBlockExtraText     string        `db:"eth_block_extra_text"`
	SyncParticipation     float32       `db:"sync_participation"`
	ForkId                uint64        `db:"fork_id"`
	BlockSize             uint64        `db:"block_size"`
	RecvDelay             int32         `db:"recv_delay"`
	MinExecTime           uint32        `db:"min_exec_time"`
	MaxExecTime           uint32        `db:"max_exec_time"`
	ExecTimes             []byte        `db:"exec_times"`
	PayloadStatus         PayloadStatus `db:"payload_status"`
	BlockUid              uint64        `db:"block_uid"`
	BuilderIndex          int64         `db:"builder_index"`           // Builder index, -1 for self-built blocks (MaxUint64)
	EthBidValue           uint64        `db:"eth_bid_value"`           // Bid value in Gwei (0 for self-builds and pre-gloas blocks)
	BuilderPaymentWeight  uint64        `db:"builder_payment_weight"`  // Gloas: same-slot attester balance backing the builder payment quorum (Gwei); 0 pre-gloas
	BuilderPaymentPercent float32       `db:"builder_payment_percent"` // Gloas: BuilderPaymentWeight as % of the per-slot quorum base (total active balance / slots-per-epoch)
	ProofCount            int16         `db:"proof_count"`             // EIP-8025: number of execution proofs collected for this block
}

type Epoch struct {
	Epoch                 uint64  `db:"epoch"`
	ValidatorCount        uint64  `db:"validator_count"`
	ValidatorBalance      uint64  `db:"validator_balance"`
	Eligible              uint64  `db:"eligible"`
	VotedTarget           uint64  `db:"voted_target"`
	VotedTargetSlashed    uint64  `db:"voted_target_slashed"`
	VotedHead             uint64  `db:"voted_head"`
	VotedTotal            uint64  `db:"voted_total"`
	BlockCount            uint16  `db:"block_count"`
	OrphanedCount         uint16  `db:"orphaned_count"`
	AttestationCount      uint64  `db:"attestation_count"`
	DepositCount          uint64  `db:"deposit_count"`
	ExitCount             uint64  `db:"exit_count"`
	WithdrawCount         uint64  `db:"withdraw_count"`
	WithdrawAmount        uint64  `db:"withdraw_amount"`
	AttesterSlashingCount uint64  `db:"attester_slashing_count"`
	ProposerSlashingCount uint64  `db:"proposer_slashing_count"`
	BLSChangeCount        uint64  `db:"bls_change_count"`
	EthTransactionCount   uint64  `db:"eth_transaction_count"`
	BlobCount             uint64  `db:"blob_count"`
	EthGasUsed            uint64  `db:"eth_gas_used"`
	EthGasLimit           uint64  `db:"eth_gas_limit"`
	SyncParticipation     float32 `db:"sync_participation"`
	PayloadCount          uint64  `db:"payload_count"`
}

type OrphanedBlock struct {
	Root       []byte `db:"root"`
	HeaderVer  uint64 `db:"header_ver"`
	HeaderSSZ  []byte `db:"header_ssz"`
	BlockVer   uint64 `db:"block_ver"`
	BlockSSZ   []byte `db:"block_ssz"`
	PayloadVer uint64 `db:"payload_ver"`
	PayloadSSZ []byte `db:"payload_ssz"`
	BlockUid   uint64 `db:"block_uid"`
}

type SlotAssignment struct {
	Slot     uint64 `db:"slot"`
	Proposer uint64 `db:"proposer"`
}

type SyncAssignment struct {
	Period    uint64 `db:"period"`
	Index     uint32 `db:"index"`
	Validator uint64 `db:"validator"`
}

type UnfinalizedBlockStatus uint32

const (
	UnfinalizedBlockStatusUnprocessed UnfinalizedBlockStatus = iota
	UnfinalizedBlockStatusPruned
	UnfinalizedBlockStatusProcessed
)

type UnfinalizedBlock struct {
	Root        []byte                 `db:"root"`
	Slot        uint64                 `db:"slot"`
	HeaderVer   uint64                 `db:"header_ver"`
	HeaderSSZ   []byte                 `db:"header_ssz"`
	BlockVer    uint64                 `db:"block_ver"`
	BlockSSZ    []byte                 `db:"block_ssz"`
	PayloadVer  uint64                 `db:"payload_ver"`
	PayloadSSZ  []byte                 `db:"payload_ssz"`
	Status      UnfinalizedBlockStatus `db:"status"`
	ForkId      uint64                 `db:"fork_id"`
	RecvDelay   int32                  `db:"recv_delay"`
	MinExecTime uint32                 `db:"min_exec_time"`
	MaxExecTime uint32                 `db:"max_exec_time"`
	ExecTimes   []byte                 `db:"exec_times"`
	BlockUid    uint64                 `db:"block_uid"`
	Metadata    []byte                 `db:"metadata"` // aggregated slot metadata of the block, nil until its slot left the metadata caches
}

type UnfinalizedEpoch struct {
	Epoch                 uint64  `db:"epoch"`
	DependentRoot         []byte  `db:"dependent_root"`
	EpochHeadRoot         []byte  `db:"epoch_head_root"`
	EpochHeadForkId       uint64  `db:"epoch_head_fork_id"`
	ValidatorCount        uint64  `db:"validator_count"`
	ValidatorBalance      uint64  `db:"validator_balance"`
	Eligible              uint64  `db:"eligible"`
	VotedTarget           uint64  `db:"voted_target"`
	VotedTargetSlashed    uint64  `db:"voted_target_slashed"`
	VotedHead             uint64  `db:"voted_head"`
	VotedTotal            uint64  `db:"voted_total"`
	BlockCount            uint16  `db:"block_count"`
	OrphanedCount         uint16  `db:"orphaned_count"`
	AttestationCount      uint64  `db:"attestation_count"`
	DepositCount          uint64  `db:"deposit_count"`
	ExitCount             uint64  `db:"exit_count"`
	WithdrawCount         uint64  `db:"withdraw_count"`
	WithdrawAmount        uint64  `db:"withdraw_amount"`
	AttesterSlashingCount uint64  `db:"attester_slashing_count"`
	ProposerSlashingCount uint64  `db:"proposer_slashing_count"`
	BLSChangeCount        uint64  `db:"bls_change_count"`
	EthTransactionCount   uint64  `db:"eth_transaction_count"`
	BlobCount             uint64  `db:"blob_count"`
	EthGasUsed            uint64  `db:"eth_gas_used"`
	EthGasLimit           uint64  `db:"eth_gas_limit"`
	SyncParticipation     float32 `db:"sync_participation"`
	PayloadCount          uint64  `db:"payload_count"`
}

type OrphanedEpoch struct {
	Epoch                 uint64  `db:"epoch"`
	DependentRoot         []byte  `db:"dependent_root"`
	EpochHeadRoot         []byte  `db:"epoch_head_root"`
	EpochHeadForkId       uint64  `db:"epoch_head_fork_id"`
	ValidatorCount        uint64  `db:"validator_count"`
	ValidatorBalance      uint64  `db:"validator_balance"`
	Eligible              uint64  `db:"eligible"`
	VotedTarget           uint64  `db:"voted_target"`
	VotedTargetSlashed    uint64  `db:"voted_target_slashed"`
	VotedHead             uint64  `db:"voted_head"`
	VotedTotal            uint64  `db:"voted_total"`
	BlockCount            uint16  `db:"block_count"`
	OrphanedCount         uint16  `db:"orphaned_count"`
	AttestationCount      uint64  `db:"attestation_count"`
	DepositCount          uint64  `db:"deposit_count"`
	ExitCount             uint64  `db:"exit_count"`
	WithdrawCount         uint64  `db:"withdraw_count"`
	WithdrawAmount        uint64  `db:"withdraw_amount"`
	AttesterSlashingCount uint64  `db:"attester_slashing_count"`
	ProposerSlashingCount uint64  `db:"proposer_slashing_count"`
	BLSChangeCount        uint64  `db:"bls_change_count"`
	EthTransactionCount   uint64  `db:"eth_transaction_count"`
	BlobCount             uint64  `db:"blob_count"`
	EthGasUsed            uint64  `db:"eth_gas_used"`
	EthGasLimit           uint64  `db:"eth_gas_limit"`
	SyncParticipation     float32 `db:"sync_participation"`
}

type Fork struct {
	ForkId     uint64 `db:"fork_id"`
	BaseSlot   uint64 `db:"base_slot"`
	BaseRoot   []byte `db:"base_root"`
	LeafSlot   uint64 `db:"leaf_slot"`
	LeafRoot   []byte `db:"leaf_root"`
	ParentFork uint64 `db:"parent_fork"`
}

type UnfinalizedDuty struct {
	Epoch         uint64 `db:"epoch"`
	DependentRoot []byte `db:"dependent_root"`
	DutiesSSZ     []byte `db:"duties"`
}

// UnfinalizedMetadataKind identifies what an unfinalized_metadata row holds.
// Kinds 1, 3, and 4 are retired.
type UnfinalizedMetadataKind uint8

const (
	// UnfinalizedMetadataExecutionProof is one execution proof; key = block
	// root + proof type.
	UnfinalizedMetadataExecutionProof UnfinalizedMetadataKind = 2
)

// UnfinalizedMetadata is the crash copy of one item of the slot metadata
// (execution proofs) while the item's slot is still being collected, and the
// store of the items where no blockdb takes them over.
type UnfinalizedMetadata struct {
	Slot uint64                  `db:"slot"`
	Kind UnfinalizedMetadataKind `db:"kind"`
	Key  []byte                  `db:"key"`
	Data []byte                  `db:"data"`
}

// MetadataUnknown is the index value of a block whose slot metadata (execution
// proof count) the writer cannot know: a block rebuilt by the synchronizer.
// The slots upsert keeps the stored value for it.
const MetadataUnknown int16 = -2

type Blob struct {
	Commitment []byte  `db:"commitment"`
	Proof      []byte  `db:"proof"`
	Size       uint32  `db:"size"`
	Blob       *[]byte `db:"blob"`
}

type BlobAssignment struct {
	Root       []byte `db:"root"`
	Commitment []byte `db:"commitment"`
	Slot       uint64 `db:"slot"`
}

type TxFunctionSignature struct {
	Signature string `db:"signature"`
	Bytes     []byte `db:"bytes"`
	Name      string `db:"name"`
}

type TxUnknownFunctionSignature struct {
	Bytes     []byte `db:"bytes"`
	LastCheck uint64 `db:"lastcheck"`
}

type TxPendingFunctionSignature struct {
	Bytes     []byte `db:"bytes"`
	QueueTime uint64 `db:"queuetime"`
}

type MevBlock struct {
	SlotNumber     uint64 `db:"slot_number"`
	BlockHash      []byte `db:"block_hash"`
	BlockNumber    uint64 `db:"block_number"`
	BuilderPubkey  []byte `db:"builder_pubkey"`
	ProposerIndex  uint64 `db:"proposer_index"`
	Proposed       uint8  `db:"proposed"`
	SeenbyRelays   uint64 `db:"seenby_relays"`
	FeeRecipient   []byte `db:"fee_recipient"`
	TxCount        uint64 `db:"tx_count"`
	GasUsed        uint64 `db:"gas_used"`
	BlockValue     []byte `db:"block_value"`
	BlockValueGwei uint64 `db:"block_value_gwei"`
}

type DepositTx struct {
	Index                 uint64 `db:"deposit_index"`
	BlockNumber           uint64 `db:"block_number"`
	BlockTime             uint64 `db:"block_time"`
	BlockRoot             []byte `db:"block_root"`
	PublicKey             []byte `db:"publickey"`
	WithdrawalCredentials []byte `db:"withdrawalcredentials"`
	Amount                uint64 `db:"amount"`
	Signature             []byte `db:"signature"`
	ValidSignature        uint8  `db:"valid_signature"`
	Orphaned              bool   `db:"orphaned"`
	TxHash                []byte `db:"tx_hash"`
	TxSender              []byte `db:"tx_sender"`
	TxTarget              []byte `db:"tx_target"`
	ForkId                uint64 `db:"fork_id"`
}

type Deposit struct {
	Index                 *uint64 `db:"deposit_index"`
	SlotNumber            uint64  `db:"slot_number"`
	SlotIndex             uint64  `db:"slot_index"`
	SlotRoot              []byte  `db:"slot_root"`
	Orphaned              bool    `db:"orphaned"`
	PublicKey             []byte  `db:"publickey"`
	WithdrawalCredentials []byte  `db:"withdrawalcredentials"`
	Amount                uint64  `db:"amount"`
	ForkId                uint64  `db:"fork_id"`
	CredType              uint8   `db:"cred_type"`
}

type DepositWithTx struct {
	Deposit
	BlockNumber    *uint64 `db:"block_number"`
	BlockTime      *uint64 `db:"block_time"`
	BlockRoot      []byte  `db:"block_root"`
	ValidSignature *uint8  `db:"valid_signature"`
	TxHash         []byte  `db:"tx_hash"`
	TxSender       []byte  `db:"tx_sender"`
	TxTarget       []byte  `db:"tx_target"`
}

type VoluntaryExit struct {
	SlotNumber     uint64 `db:"slot_number"`
	SlotIndex      uint64 `db:"slot_index"`
	SlotRoot       []byte `db:"slot_root"`
	Orphaned       bool   `db:"orphaned"`
	ValidatorIndex uint64 `db:"validator"`
	ForkId         uint64 `db:"fork_id"`
}

type SlashingReason uint8

const (
	UnspecifiedSlashing SlashingReason = iota
	ProposerSlashing
	AttesterSlashing
)

type Slashing struct {
	SlotNumber     uint64         `db:"slot_number"`
	SlotIndex      uint64         `db:"slot_index"`
	SlotRoot       []byte         `db:"slot_root"`
	Orphaned       bool           `db:"orphaned"`
	ValidatorIndex uint64         `db:"validator"`
	SlasherIndex   uint64         `db:"slasher"`
	Reason         SlashingReason `db:"reason"`
	ForkId         uint64         `db:"fork_id"`
}

const (
	ConsolidationRequestResultUnknown uint8 = 0
	ConsolidationRequestResultSuccess uint8 = 1

	// global errors
	ConsolidationRequestResultTotalBalanceTooLow uint8 = 10
	ConsolidationRequestResultQueueFull          uint8 = 11
	ConsolidationRequestResultSameValidator      uint8 = 12

	// source validator errors
	ConsolidationRequestResultSrcNotFound             uint8 = 20
	ConsolidationRequestResultSrcInvalidCredentials   uint8 = 21
	ConsolidationRequestResultSrcInvalidSender        uint8 = 22
	ConsolidationRequestResultSrcNotActive            uint8 = 23
	ConsolidationRequestResultSrcNotOldEnough         uint8 = 24
	ConsolidationRequestResultSrcHasPendingWithdrawal uint8 = 25

	// target validator errors
	ConsolidationRequestResultTgtNotFound           uint8 = 30
	ConsolidationRequestResultTgtInvalidCredentials uint8 = 31
	ConsolidationRequestResultTgtNotCompounding     uint8 = 33
	ConsolidationRequestResultTgtNotActive          uint8 = 34
	ConsolidationRequestResultTgtBalanceTooHigh     uint8 = 35
)

type ConsolidationRequest struct {
	SlotNumber    uint64  `db:"slot_number"`
	SlotRoot      []byte  `db:"slot_root"`
	SlotIndex     uint64  `db:"slot_index"`
	Orphaned      bool    `db:"orphaned"`
	ForkId        uint64  `db:"fork_id"`
	SourceAddress []byte  `db:"source_address"`
	SourceIndex   *uint64 `db:"source_index"`
	SourcePubkey  []byte  `db:"source_pubkey"`
	TargetIndex   *uint64 `db:"target_index"`
	TargetPubkey  []byte  `db:"target_pubkey"`
	TxHash        []byte  `db:"tx_hash"`
	BlockNumber   uint64  `db:"block_number"`
	Result        uint8   `db:"result"`
}

type ConsolidationRequestTx struct {
	BlockNumber   uint64  `db:"block_number"`
	BlockIndex    uint64  `db:"block_index"`
	BlockTime     uint64  `db:"block_time"`
	BlockRoot     []byte  `db:"block_root"`
	ForkId        uint64  `db:"fork_id"`
	SourceAddress []byte  `db:"source_address"`
	SourcePubkey  []byte  `db:"source_pubkey"`
	SourceIndex   *uint64 `db:"source_index"`
	TargetPubkey  []byte  `db:"target_pubkey"`
	TargetIndex   *uint64 `db:"target_index"`
	TxHash        []byte  `db:"tx_hash"`
	TxSender      []byte  `db:"tx_sender"`
	TxTarget      []byte  `db:"tx_target"`
	DequeueBlock  uint64  `db:"dequeue_block"`
}

const (
	PQRegistrationResultUnknown    uint8 = 0
	PQRegistrationResultRegistered uint8 = 1
	PQRegistrationResultUpdated    uint8 = 2
	PQRegistrationResultUnchanged  uint8 = 3
	PQRegistrationResultAccepted   uint8 = 4

	PQRegistrationResultNotFound              uint8 = 10
	PQRegistrationResultExited                uint8 = 11
	PQRegistrationResultInvalidCredentials    uint8 = 12
	PQRegistrationResultInvalidSender         uint8 = 13
	PQRegistrationResultDuplicateKey          uint8 = 14
	PQRegistrationResultInvalidTarget         uint8 = 15
	PQRegistrationResultInvalidSweepThreshold uint8 = 16
)

// PQRegistration is the consensus-layer view of an EIP-8483 validator or builder
// PQ registration request, attributed to the slot that processes it.
type PQRegistration struct {
	SlotNumber     uint64  `db:"slot_number"`
	SlotRoot       []byte  `db:"slot_root"`
	SlotIndex      uint64  `db:"slot_index"`
	Orphaned       bool    `db:"orphaned"`
	ForkId         uint64  `db:"fork_id"`
	Builder        bool    `db:"builder"`
	SourceAddress  []byte  `db:"source_address"`
	PublicKey      []byte  `db:"public_key"`
	OwnerIndex     *uint64 `db:"owner_index"`
	PQData         []byte  `db:"pq_data"`
	TxHash         []byte  `db:"tx_hash"`
	BlockNumber    uint64  `db:"block_number"`
	Result         uint8   `db:"result"`
	SweepThreshold uint16  `db:"sweep_threshold"`
	TargetIndex    *uint64 `db:"target_index"`
}

// PQRegistrationTx is the execution-layer view of an EIP-8483 PQ registration
// request, indexed from the validator or builder registration system contract.
type PQRegistrationTx struct {
	BlockNumber    uint64  `db:"block_number"`
	BlockIndex     uint64  `db:"block_index"`
	BlockTime      uint64  `db:"block_time"`
	BlockRoot      []byte  `db:"block_root"`
	ForkId         uint64  `db:"fork_id"`
	Builder        bool    `db:"builder"`
	SourceAddress  []byte  `db:"source_address"`
	PublicKey      []byte  `db:"public_key"`
	OwnerIndex     *uint64 `db:"owner_index"`
	PQData         []byte  `db:"pq_data"`
	Fee            *uint64 `db:"fee"`
	TxHash         []byte  `db:"tx_hash"`
	TxSender       []byte  `db:"tx_sender"`
	TxTarget       []byte  `db:"tx_target"`
	DequeueBlock   uint64  `db:"dequeue_block"`
	SweepThreshold uint16  `db:"sweep_threshold"`
	TargetIndex    *uint64 `db:"target_index"`
}

const (
	WithdrawalRequestResultUnknown uint8 = 0
	WithdrawalRequestResultSuccess uint8 = 1

	// global errors
	WithdrawalRequestResultQueueFull uint8 = 10

	// validator errors
	WithdrawalRequestResultValidatorNotFound             uint8 = 20
	WithdrawalRequestResultValidatorInvalidCredentials   uint8 = 21
	WithdrawalRequestResultValidatorInvalidSender        uint8 = 22
	WithdrawalRequestResultValidatorNotActive            uint8 = 23
	WithdrawalRequestResultValidatorNotOldEnough         uint8 = 24
	WithdrawalRequestResultValidatorNotCompounding       uint8 = 25
	WithdrawalRequestResultValidatorHasPendingWithdrawal uint8 = 26
	WithdrawalRequestResultValidatorBalanceTooLow        uint8 = 27
)

type WithdrawalRequest struct {
	SlotNumber      uint64  `db:"slot_number"`
	SlotRoot        []byte  `db:"slot_root"`
	SlotIndex       uint64  `db:"slot_index"`
	Orphaned        bool    `db:"orphaned"`
	ForkId          uint64  `db:"fork_id"`
	SourceAddress   []byte  `db:"source_address"`
	ValidatorIndex  *uint64 `db:"validator_index"`
	ValidatorPubkey []byte  `db:"validator_pubkey"`
	Amount          int64   `db:"amount"`
	TxHash          []byte  `db:"tx_hash"`
	BlockNumber     uint64  `db:"block_number"`
	Result          uint8   `db:"result"`
}

type WithdrawalRequestTx struct {
	BlockNumber     uint64  `db:"block_number"`
	BlockIndex      uint64  `db:"block_index"`
	BlockTime       uint64  `db:"block_time"`
	BlockRoot       []byte  `db:"block_root"`
	ForkId          uint64  `db:"fork_id"`
	SourceAddress   []byte  `db:"source_address"`
	ValidatorPubkey []byte  `db:"validator_pubkey"`
	ValidatorIndex  *uint64 `db:"validator_index"`
	Amount          int64   `db:"amount"`
	TxHash          []byte  `db:"tx_hash"`
	TxSender        []byte  `db:"tx_sender"`
	TxTarget        []byte  `db:"tx_target"`
	DequeueBlock    uint64  `db:"dequeue_block"`
}

const (
	BuilderDepositRequestResultUnknown uint8 = 0
	BuilderDepositRequestResultSuccess uint8 = 1

	// builder registration outcomes
	BuilderDepositRequestResultNewBuilder uint8 = 2
	BuilderDepositRequestResultTopUp      uint8 = 3

	// errors
	BuilderDepositRequestResultInvalidSignature uint8 = 20
)

// BuilderDeposit is the consensus-layer view of a builder deposit request
// (Gloas/EIP-8282), attributed to the slot that processes it.
type BuilderDeposit struct {
	SlotNumber            uint64  `db:"slot_number"`
	SlotRoot              []byte  `db:"slot_root"`
	SlotIndex             uint64  `db:"slot_index"`
	Orphaned              bool    `db:"orphaned"`
	ForkId                uint64  `db:"fork_id"`
	PublicKey             []byte  `db:"public_key"`
	WithdrawalCredentials []byte  `db:"withdrawal_credentials"`
	Amount                uint64  `db:"amount"`
	Signature             []byte  `db:"signature"`
	BuilderIndex          *uint64 `db:"builder_index"`
	TxHash                []byte  `db:"tx_hash"`
	BlockNumber           uint64  `db:"block_number"`
	Result                uint8   `db:"result"`
}

// BuilderDepositTx is the execution-layer view of a builder deposit request,
// indexed from the builder deposit system contract.
type BuilderDepositTx struct {
	BlockNumber           uint64  `db:"block_number"`
	BlockIndex            uint64  `db:"block_index"`
	BlockTime             uint64  `db:"block_time"`
	BlockRoot             []byte  `db:"block_root"`
	ForkId                uint64  `db:"fork_id"`
	PublicKey             []byte  `db:"public_key"`
	WithdrawalCredentials []byte  `db:"withdrawal_credentials"`
	Amount                uint64  `db:"amount"`
	Signature             []byte  `db:"signature"`
	BuilderIndex          *uint64 `db:"builder_index"`
	TxHash                []byte  `db:"tx_hash"`
	TxSender              []byte  `db:"tx_sender"`
	TxTarget              []byte  `db:"tx_target"`
	DequeueBlock          uint64  `db:"dequeue_block"`
}

const (
	BuilderExitRequestResultUnknown uint8 = 0
	BuilderExitRequestResultSuccess uint8 = 1

	// errors
	BuilderExitRequestResultBuilderNotFound      uint8 = 20
	BuilderExitRequestResultNotActive            uint8 = 21
	BuilderExitRequestResultInvalidSource        uint8 = 22
	BuilderExitRequestResultHasPendingWithdrawal uint8 = 23
)

// BuilderExit is the consensus-layer view of a builder exit request
// (Gloas/EIP-8282), attributed to the slot that processes it.
type BuilderExit struct {
	SlotNumber    uint64  `db:"slot_number"`
	SlotRoot      []byte  `db:"slot_root"`
	SlotIndex     uint64  `db:"slot_index"`
	Orphaned      bool    `db:"orphaned"`
	ForkId        uint64  `db:"fork_id"`
	SourceAddress []byte  `db:"source_address"`
	PublicKey     []byte  `db:"public_key"`
	BuilderIndex  *uint64 `db:"builder_index"`
	TxHash        []byte  `db:"tx_hash"`
	BlockNumber   uint64  `db:"block_number"`
	Result        uint8   `db:"result"`
}

// BuilderExitTx is the execution-layer view of a builder exit request, indexed
// from the builder exit system contract.
type BuilderExitTx struct {
	BlockNumber   uint64  `db:"block_number"`
	BlockIndex    uint64  `db:"block_index"`
	BlockTime     uint64  `db:"block_time"`
	BlockRoot     []byte  `db:"block_root"`
	ForkId        uint64  `db:"fork_id"`
	SourceAddress []byte  `db:"source_address"`
	PublicKey     []byte  `db:"public_key"`
	BuilderIndex  *uint64 `db:"builder_index"`
	TxHash        []byte  `db:"tx_hash"`
	TxSender      []byte  `db:"tx_sender"`
	TxTarget      []byte  `db:"tx_target"`
	DequeueBlock  uint64  `db:"dequeue_block"`
}

type Validator struct {
	ValidatorIndex             uint64 `db:"validator_index"`
	Pubkey                     []byte `db:"pubkey"`
	WithdrawalCredentials      []byte `db:"withdrawal_credentials"`
	EffectiveBalance           uint64 `db:"effective_balance"`
	Slashed                    bool   `db:"slashed"`
	ActivationEligibilityEpoch int64  `db:"activation_eligibility_epoch"`
	ActivationEpoch            int64  `db:"activation_epoch"`
	ExitEpoch                  int64  `db:"exit_epoch"`
	WithdrawableEpoch          int64  `db:"withdrawable_epoch"`
	CredType                   uint8  `db:"cred_type"`
	VrfRoot                    []byte `db:"vrf_root"`
	MaxEffectiveBalance        *int64 `db:"max_effective_balance"`
}

// EL Explorer types

type ElBlock struct {
	BlockUid     uint64  `db:"block_uid"`
	Status       uint32  `db:"status"`
	Events       uint32  `db:"events"`
	Transactions uint32  `db:"transactions"`
	Transfers    uint32  `db:"transfers"`
	DataStatus   uint16  `db:"data_status"` // bit flags: 0x01=events, 0x02=call traces, 0x04=state changes
	DataSize     int64   `db:"data_size"`   // compressed size in bytes of blockdb object
	FeeAmount    float64 `db:"fee_amount"`
	FeeAmountRaw []byte  `db:"fee_amount_raw"`
	FeeAccountID *uint64 `db:"fee_account_id"`
}

// ElBlock DataStatus bit flags
const (
	ElBlockDataReceiptMeta  = 0x01
	ElBlockDataEvents       = 0x02
	ElBlockDataCallTraces   = 0x04
	ElBlockDataStateChanges = 0x08
)

// ElNonce is a transaction nonce as el_transactions stores it.
//
// The column is a signed 64-bit integer and a nonce uses the whole unsigned range: the
// single-use form of an EIP-8250 keyed nonce is a sequence of 2^64-1. The value is stored
// as its two's-complement bit pattern, so every nonce a transaction can carry round-trips
// unchanged and the ones below 2^63 read as the number they are.
type ElNonce uint64

// Value implements driver.Valuer.
func (n ElNonce) Value() (driver.Value, error) {
	return int64(n), nil
}

// Scan implements sql.Scanner.
func (n *ElNonce) Scan(src any) error {
	switch v := src.(type) {
	case int64:
		*n = ElNonce(v)
	case nil:
		*n = 0
	default:
		return fmt.Errorf("cannot scan %T into a nonce", src)
	}

	return nil
}

type ElTransaction struct {
	TxUid       uint64  `db:"tx_uid"` // block_uid << 16 | tx_index
	BlockUid    uint64  `db:"block_uid"`
	TxHash      []byte  `db:"tx_hash"`
	FromID      uint64  `db:"from_id"`
	ToID        uint64  `db:"to_id"`
	Nonce       ElNonce `db:"nonce"`
	RevertID    uint32  `db:"revert_id"` // 0 = success, 1 = reverted/unknown, >=10 = el_revert_reason id
	Amount      float64 `db:"amount"`
	AmountRaw   []byte  `db:"amount_raw"`
	MethodID    []byte  `db:"method_id"`
	GasLimit    uint64  `db:"gas_limit"`
	GasUsed     uint64  `db:"gas_used"`
	GasPrice    float64 `db:"gas_price"` // Legacy: gas price; EIP-1559+: maxFeePerGas (in Gwei)
	TipPrice    float64 `db:"tip_price"` // maxPriorityFeePerGas (in Gwei)
	BlobCount   uint32  `db:"blob_count"`
	BlockNumber uint64  `db:"block_number"`
	TxType      uint8   `db:"tx_type"`       // EVM tx type in bits 0-6; create flag in bit 7 (see ElTxType* below)
	EffGasPrice float64 `db:"eff_gas_price"` // Effective gas price actually paid (in Gwei)
	EventCount  uint16  `db:"event_count"`   // number of logs emitted (badge count; full event data in blockdb)
}

// Reserved revert_id values on el_transactions. 0 = success; 1-99 are fixed
// sentinels for well-known errors; dynamic deduped reasons are assigned ids
// >= RevertIDDynamicMin. Well-known EVM errors map to a reserved id (matched by
// substring) instead of a dynamic reason row, bounding cardinality — their full
// message is still visible in the internal-transactions (call trace) tab.
const (
	RevertIDSuccess        uint32 = 0   // not reverted
	RevertIDUnknown        uint32 = 1   // reverted, reason unavailable (no trace)
	RevertIDOutOfGas       uint32 = 2   // "out of gas"
	RevertIDStackUnderflow uint32 = 3   // "stack underflow"
	RevertIDInvalidOpcode  uint32 = 4   // "invalid opcode"
	RevertIDDynamicMin     uint32 = 100 // first id assigned to a deduped reason
)

// ElRevertReason is one deduplicated transaction revert reason. reason_hash is
// the first 16 bytes of sha256(reason); last_tx_uid is the highest tx_uid that
// referenced it (drives orphan reclaim).
type ElRevertReason struct {
	ID         uint32 `db:"id"`
	Reason     string `db:"reason"`
	ReasonHash []byte `db:"reason_hash"`
	LastTxUid  uint64 `db:"last_tx_uid"`
}

// ElTxHash is one entry of the long-lived tx-hash index: a 10-byte tx-hash
// prefix mapped to its tx_uid. Backs by-hash lookups after el_transactions rows
// are pruned; lives with the blockdb (details) retention.
type ElTxHash struct {
	Hash10 []byte `db:"hash10"`
	TxUid  uint64 `db:"tx_uid"`
}

// el_transactions.tx_type packs a flag into the top bit so no extra column is
// needed: the create flag is bit 7; the EVM tx type is everything below it.
const (
	ElTxTypeMask   uint8 = 0x7F // bits 0-6: EVM tx type
	ElTxFlagCreate uint8 = 0x80 // bit 7: contract-creation tx (raw recipient was null)

	// ElTxTypeFrame is the EIP-8141 frame transaction type.
	ElTxTypeFrame uint8 = 0x06
)

// IsMultiTarget reports whether a transaction addresses more than one recipient.
//
// Such a transaction has no recipient of its own, so its el_transactions row carries
// to_id 0 - the id no account has - and its targets are read from the transaction
// itself. Callers must not read that as a contract creation, which is the other reason
// a row has no recipient.
func IsMultiTarget(txType uint8) bool {
	return txType&ElTxTypeMask == ElTxTypeFrame
}

// ElTransactionInternal is a per-account aggregate of internal calls within a
// transaction. One row per (tx_uid, account_id) regardless of how many sub-
// calls touched the account — keeps insert volume bounded for call-heavy txs.
type ElTransactionInternal struct {
	TxUid        uint64  `db:"tx_uid"`         // block_uid << 16 | tx_index
	AccountID    uint64  `db:"account_id"`     // touched account (from, to, or both)
	InCount      uint16  `db:"in_count"`       // calls where account = callee (clamped)
	OutCount     uint16  `db:"out_count"`      // calls where account = caller (clamped)
	CallTypeMask uint16  `db:"call_type_mask"` // bitmap of incoming call types (account = to-side): bit n = 1 << n
	ValueIn      float64 `db:"value_in"`       // sum of value where account was callee (ETH)
	ValueOut     float64 `db:"value_out"`      // sum of value where account was caller (ETH)
	GasUsed      uint64  `db:"gas_used"`       // sum of gas_used across calls involving the account
}

type ElAccount struct {
	ID           uint64 `db:"id"`
	Address      []byte `db:"address"`
	FunderID     uint64 `db:"funder_id"`
	Funded       uint64 `db:"funded"`
	IsContract   bool   `db:"is_contract"`
	LastNonce    uint64 `db:"last_nonce"`
	LastBlockUid uint64 `db:"last_block_uid"`
	Delegation   []byte `db:"delegation"`
}

// EnsName holds a resolved primary ENS name for an execution address on one network.
// An empty Network is the local network (the chain this explorer indexes); an empty
// Name is a persisted negative result (address has no primary name on that network).
type EnsName struct {
	Address      []byte `db:"address"`
	Network      string `db:"network"`
	Name         string `db:"name"`
	ResolvedTime int64  `db:"resolved_time"`
}

// Token type constants
const (
	TokenTypeERC20   = 1
	TokenTypeERC721  = 2
	TokenTypeERC1155 = 3
)

// Token flag constants
const (
	TokenFlagMetadataLoaded = 0x01
)

type ElToken struct {
	ID          uint64 `db:"id"`
	Contract    []byte `db:"contract"`
	TokenType   uint8  `db:"token_type"`
	Name        string `db:"name"`
	Symbol      string `db:"symbol"`
	Decimals    uint8  `db:"decimals"`
	Flags       uint8  `db:"flags"`
	MetadataURI string `db:"metadata_uri"`
	NameSynced  uint64 `db:"name_synced"`
}

type ElBalance struct {
	AccountID  uint64  `db:"account_id"`
	TokenID    uint64  `db:"token_id"`
	Balance    float64 `db:"balance"`
	BalanceRaw []byte  `db:"balance_raw"`
	Updated    uint64  `db:"updated"`
}

type ElTokenTransfer struct {
	TxUid      uint64  `db:"tx_uid"` // block_uid << 16 | tx_index
	TxIdx      uint32  `db:"tx_idx"` // Transfer index within transaction
	TokenID    uint64  `db:"token_id"`
	TokenType  uint8   `db:"token_type"`
	TokenIndex []byte  `db:"token_index"`
	FromID     uint64  `db:"from_id"`
	ToID       uint64  `db:"to_id"`
	Amount     float64 `db:"amount"`
	AmountRaw  []byte  `db:"amount_raw"`
}

// ePBS types

type BlockBid struct {
	ParentRoot   []byte `db:"parent_root"`
	ParentHash   []byte `db:"parent_hash"`
	BlockHash    []byte `db:"block_hash"`
	FeeRecipient []byte `db:"fee_recipient"`
	GasLimit     uint64 `db:"gas_limit"`
	BuilderIndex int64  `db:"builder_index"`
	Slot         uint64 `db:"slot"`
	Value        uint64 `db:"value"`
	ElPayment    uint64 `db:"el_payment"`
	// SeenCount is the number of clients that observed the bid on gossip.
	// SeenTotal is the number of connected clients that could have seen it
	// (0/0 = unknown, e.g. rows from before seen tracking existed).
	SeenCount uint32 `db:"seen_count"`
	SeenTotal uint32 `db:"seen_total"`
}

type Builder struct {
	Pubkey            []byte `db:"pubkey"`
	BuilderIndex      uint64 `db:"builder_index"`
	Version           uint8  `db:"version"`
	ExecutionAddress  []byte `db:"execution_address"`
	DepositEpoch      int64  `db:"deposit_epoch"`
	WithdrawableEpoch int64  `db:"withdrawable_epoch"`
	Superseded        bool   `db:"superseded"`
}

// Withdrawal types
const (
	WithdrawalTypeFullWithdrawal        = 1 // Full withdrawal after validator exit
	WithdrawalTypeSweepWithdrawal       = 2 // Regular scheduled sweep (excess balance)
	WithdrawalTypeRequestedWithdrawal   = 3 // EIP-7002 requested partial withdrawal
	WithdrawalTypeBuilderFullWithdrawal = 4 // Builder sweep (full balance withdrawal)
	WithdrawalTypeBuilderPayment        = 5 // Builder direct payment (payload delivered)
	WithdrawalTypeBuilderDelayedPayment = 6 // Builder delayed/quorum payment (missed payload)
	WithdrawalTypeBuilderUnknownPayment = 7 // Builder unknown payment (dora tracking is not accurate under terrible network conditions)
	WithdrawalTypeDepositRefund         = 8 // Izar refund of a legacy deposit
)

type Withdrawal struct {
	BlockUid  uint64 `db:"block_uid"`
	BlockIdx  int16  `db:"block_idx"`
	Type      uint8  `db:"type"` // 1=full, 2=sweep, 3=requested, 4=builder_payment, 5=builder_full, 6=builder_delayed
	Orphaned  bool   `db:"orphaned"`
	ForkId    uint64 `db:"fork_id"`
	Validator uint64 `db:"validator"`
	AccountID uint64 `db:"account_id"`
	Address   []byte
	RefSlot   *uint64 `db:"ref_slot"` // Reference slot (for builder payments: the slot the payment is for)
	Amount    uint64  `db:"amount"`   // Gwei
}
