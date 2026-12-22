package models

import (
	"time"

	"github.com/ethpandaops/dora/types"
)

// SlotPageData is a struct to hold info for the slot details page
type SlotPageData struct {
	Slot                   uint64                  `json:"slot"`
	Epoch                  uint64                  `json:"epoch"`
	EpochFinalized         bool                    `json:"epoch_finalized"`
	EpochParticipationRate float64                 `json:"epoch_participation_rate"`
	Ts                     time.Time               `json:"time"`
	NextSlot               uint64                  `json:"next_slot"`
	PreviousSlot           uint64                  `json:"prev_slot"`
	Status                 uint16                  `json:"status"`
	Future                 bool                    `json:"future"`
	Proposer               uint64                  `json:"proposer"`
	ProposerName           string                  `json:"proposer_name"`
	Block                  *SlotPageBlockData      `json:"block" ssz-type:"optional"`
	Badges                 []*SlotPageBlockBadge   `json:"badges"`
	SlotBlocks             []*SlotPageSlotBlock    `json:"slot_blocks"`
	TracoorUrl             string                  `json:"tracoor_url"`
	XatuEnabled            bool                    `json:"xatu_enabled"`
	XatuCbtEnabled         bool                    `json:"xatu_cbt_enabled"`
	AttestersEnabled       bool                    `json:"attesters_enabled"`
	SystemContracts        []*types.SystemContract `json:"system_contracts"`
	TransactionDetails     []*SlotPageTransaction  `json:"transaction_details"`

	EnsNameData
	UpgradeLink  string `json:"upgrade_link"`
	UpgradeTitle string `json:"upgrade_title"`
	UpgradeIcon  string `json:"upgrade_icon"`
}

// SlotPageSlotBlock represents a block entry for the slot (for multi-block display)
type SlotPageSlotBlock struct {
	BlockRoot []byte `json:"block_root" ssz-size:"32"`
	Status    uint16 `json:"status"` // 0: missed, 1: canonical, 2: orphaned
	IsCurrent bool   `json:"is_current"`
}

type SlotPageBlockBadge struct {
	Title       string `json:"title"`
	Icon        string `json:"icon"`
	Description string `json:"descr"`
	ClassName   string `json:"class"`
}

type SlotStatus uint16

const (
	SlotStatusMissed          SlotStatus = 0
	SlotStatusFound           SlotStatus = 1
	SlotStatusOrphaned        SlotStatus = 2
	SlotStatusDataUnavailable SlotStatus = 3
)

// SlotPageIzarData holds the block fields of the Izar fork.
type SlotPageIzarData struct {
	Signature          []byte `json:"signature"`
	SignatureLeafIndex uint64 `json:"signature_leaf_index"`
	VRFLeaf            []byte `json:"vrf_leaf" ssz-size:"40"`
	VRFProof           []byte `json:"vrf_proof"`
}

type SlotPageBlockData struct {
	BlockRoot                            []byte                  `json:"blockroot" ssz-size:"32"`
	ParentRoot                           []byte                  `json:"parentroot" ssz-size:"32"`
	StateRoot                            []byte                  `json:"stateroot" ssz-size:"32"`
	BodyRoot                             []byte                  `json:"bodyroot" ssz-size:"32"`
	Signature                            []byte                  `json:"signature" ssz-size:"96"`
	RandaoReveal                         []byte                  `json:"randaoreveal" ssz-size:"96"`
	Graffiti                             []byte                  `json:"graffiti"`
	HasEth1Data                          bool                    `json:"has_eth1_data"`
	Eth1dataDepositroot                  []byte                  `json:"eth1data_depositroot" ssz-size:"32"`
	Eth1dataDepositcount                 uint64                  `json:"eth1data_depositcount"`
	Eth1dataBlockhash                    []byte                  `json:"eth1data_blockhash" ssz-size:"32"`
	SyncAggregateBits                    []byte                  `json:"syncaggregate_bits"`
	SyncAggregateSignature               []byte                  `json:"syncaggregate_signature" ssz-size:"96"`
	SyncAggParticipation                 float64                 `json:"syncaggregate_participation"`
	SyncAggCommittee                     []types.NamedValidator  `json:"syncaggregate_committee"`
	ValidatorNames                       []SlotPageValidatorName `json:"validator_names"`
	ProposerSlashingsCount               uint64                  `json:"proposer_slashings_count"`
	AttesterSlashingsCount               uint64                  `json:"attester_slashings_count"`
	AttestationsCount                    uint64                  `json:"attestations_count"`
	DepositsCount                        uint64                  `json:"deposits_count"`
	WithdrawalsCount                     uint64                  `json:"withdrawals_count"`
	BLSChangesCount                      uint64                  `json:"bls_changes_count"`
	VoluntaryExitsCount                  uint64                  `json:"voluntaryexits_count"`
	SlashingsCount                       uint64                  `json:"slashings_count"`
	BlobsCount                           uint64                  `json:"blobs_count"`
	ExecutionProofsCount                 uint64                  `json:"execution_proofs_count"`
	TransactionsCount                    uint64                  `json:"transactions_count"`
	TransactionsIndexed                  bool                    `json:"transactions_indexed"` // At least one transaction has indexed execution data; the transaction list then shows the execution columns for every row
	DepositRequestsCount                 uint64                  `json:"deposit_receipts_count"`
	WithdrawalRequestsCount              uint64                  `json:"withdrawal_requests_count"`
	ConsolidationRequestsCount           uint64                  `json:"consolidation_requests_count"`
	BuilderDepositRequestsCount          uint64                  `json:"builder_deposit_requests_count"`
	BuilderExitRequestsCount             uint64                  `json:"builder_exit_requests_count"`
	ValidatorPQRegistrationRequestsCount uint64                  `json:"validator_pq_registration_requests_count"`
	BuilderPQRegistrationRequestsCount   uint64                  `json:"builder_pq_registration_requests_count"`
	PreregistrationsCount                uint64                  `json:"preregistrations_count"`
	VoluntaryExitRequestsCount           uint64                  `json:"voluntary_exit_requests_count"`
	SweepThresholdRequestsCount          uint64                  `json:"sweep_threshold_requests_count"`
	Izar                                 *SlotPageIzarData       `json:"izar,omitempty" ssz-type:"optional"`
	RequestsFromParentPayload            bool                    `json:"requests_from_parent_payload"`
	BidsCount                            uint64                  `json:"bids_count"`
	PtcVotesCount                        uint64                  `json:"ptc_votes_count"`

	SlotsPerEpoch        uint64 `json:"slots_per_epoch"`
	TargetCommitteeSize  uint64 `json:"target_committee_size"`
	MaxCommitteesPerSlot uint64 `json:"max_committees_per_slot"`

	PayloadHeader          *SlotPagePayloadHeader `json:"payload_header" ssz-type:"optional"`
	ExecutionData          *SlotPageExecutionData `json:"execution_data" ssz-type:"optional"`
	Sizes                  *SlotPageBlockSizes    `json:"sizes,omitempty" ssz-type:"optional"`
	PayloadDataUnavailable bool                   `json:"payload_data_unavailable"`

	Attestations                    []*SlotPageAttestation                    `json:"attestations"`                        // Attestations included in this block
	Deposits                        []*SlotPageDeposit                        `json:"deposits"`                            // Deposits included in this block
	VoluntaryExits                  []*SlotPageVoluntaryExit                  `json:"voluntary_exits"`                     // Voluntary Exits included in this block
	AttesterSlashings               []*SlotPageAttesterSlashing               `json:"attester_slashings"`                  // Attester Slashings included in this block
	ProposerSlashings               []*SlotPageProposerSlashing               `json:"proposer_slashings"`                  // Proposer Slashings included in this block
	BLSChanges                      []*SlotPageBLSChange                      `json:"bls_changes"`                         // BLSChanges included in this block
	Withdrawals                     []*SlotPageWithdrawal                     `json:"withdrawals"`                         // Withdrawals included in this block
	Blobs                           []*SlotPageBlob                           `json:"blobs"`                               // Blob sidecars included in this block
	Transactions                    []*SlotPageTransaction                    `json:"transactions"`                        // Transactions included in this block
	DepositRequests                 []*SlotPageDepositRequest                 `json:"deposit_receipts"`                    // DepositRequests included in this block
	WithdrawalRequests              []*SlotPageWithdrawalRequest              `json:"withdrawal_requests"`                 // WithdrawalRequests included in this block
	ConsolidationRequests           []*SlotPageConsolidationRequest           `json:"consolidation_requests"`              // ConsolidationRequests included in this block
	BuilderDepositRequests          []*SlotPageBuilderDepositRequest          `json:"builder_deposit_requests"`            // Builder deposit requests processed by this block (Gloas)
	BuilderExitRequests             []*SlotPageBuilderExitRequest             `json:"builder_exit_requests"`               // Builder exit requests processed by this block (Gloas)
	ValidatorPQRegistrationRequests []*SlotPageValidatorPQRegistrationRequest `json:"validator_pq_registration_requests"`  // Validator PQ registration requests processed by this block (Heze)
	BuilderPQRegistrationRequests   []*SlotPageBuilderPQRegistrationRequest   `json:"builder_pq_registration_requests"`    // Builder PQ registration requests processed by this block (Heze)
	Preregistrations                []*SlotPagePreregistration                `json:"preregistrations"`                    // Validator and builder preregistration requests (Izar)
	VoluntaryExitRequests           []*SlotPageVoluntaryExitRequest           `json:"voluntary_exit_requests"`             // Voluntary exit requests (Izar)
	SweepThresholdRequests          []*SlotPageSweepThresholdRequest          `json:"sweep_threshold_requests"`            // Set sweep threshold requests (Izar)
	Bids                            []*SlotPageBid                            `json:"bids"`                                // Execution payload bids for this block (ePBS)
	HasGossipBids                   bool                                      `json:"has_gossip_bids"`                     // At least one bid came from an external builder (self-built bids are not gossiped)
	PtcVotes                        *SlotPagePtcVotes                         `json:"ptc_votes" ssz-type:"optional"`       // PTC votes included in this block (for previous slot)
	BuilderPayment                  *SlotPageBuilderPayment                   `json:"builder_payment" ssz-type:"optional"` // Gloas builder-payment vote quorum for this slot
}

// SlotPageBlockSizes holds the encoded sizes of the block and its payload against their
// limits: SSZ sizes against the gossip MAX_PAYLOAD_SIZE, the EL block RLP size against
// EIP-7934's MAX_RLP_BLOCK_SIZE (the BAL is not part of it). Zero = unavailable.
type SlotPageBlockSizes struct {
	GossipLimit    uint64  `json:"gossip_limit"`
	BeaconBlock    uint64  `json:"beacon_block"` // SignedBeaconBlock SSZ
	BeaconBlockPct float64 `json:"beacon_block_pct"`
	Envelope       uint64  `json:"envelope,omitempty"` // SignedExecutionPayloadEnvelope SSZ (Gloas+)
	EnvelopePct    float64 `json:"envelope_pct,omitempty"`
	RlpBlock       uint64  `json:"rlp_block,omitempty"`
	RlpBlockPct    float64 `json:"rlp_block_pct,omitempty"`
	RlpBlockExact  bool    `json:"rlp_block_exact,omitempty"` // reconstructed header hash == block hash
	BAL            uint64  `json:"bal,omitempty"`             // raw BAL RLP

	BlockDownload      bool   `json:"block_download,omitempty"`       // EL block JSON/RLP downloads pass their block hash check
	BlockDownloadError string `json:"block_download_error,omitempty"` // why they are unavailable
}

type SlotPageExecutionData struct {
	ParentHash         []byte    `json:"parent_hash" ssz-size:"32"`
	FeeRecipient       []byte    `json:"fee_recipient"`
	StateRoot          []byte    `json:"state_root" ssz-size:"32"`
	ReceiptsRoot       []byte    `json:"receipts_root" ssz-size:"32"`
	LogsBloom          []byte    `json:"logs_bloom" ssz-size:"256"`
	Random             []byte    `json:"random" ssz-size:"32"`
	GasLimit           uint64    `json:"gas_limit"`
	GasUsed            uint64    `json:"gas_used"`
	Timestamp          uint64    `json:"timestamp"`
	Time               time.Time `json:"time"`
	ExtraData          []byte    `json:"extra_data"`
	BaseFeePerGas      uint64    `json:"base_fee_per_gas"`
	BlockHash          []byte    `json:"block_hash" ssz-size:"32"`
	BlockNumber        uint64    `json:"block_number"`
	BlobGasUsed        *uint64   `json:"blob_gas_used,omitempty" ssz-type:"optional"`
	BlobLimit          *uint64   `json:"blob_limit,omitempty" ssz-type:"optional"`
	BlobGasLimit       *uint64   `json:"blob_gas_limit,omitempty" ssz-type:"optional"`
	ExcessBlobGas      *uint64   `json:"excess_blob_gas,omitempty" ssz-type:"optional"`
	BlobBaseFee        *uint64   `json:"blob_base_fee,omitempty" ssz-type:"optional"`
	BlobBaseFeeEIP7918 *uint64   `json:"blob_base_fee_eip7918,omitempty" ssz-type:"optional"`
	IsEIP7918Active    bool      `json:"is_eip7918_active"`
	HasExecData        bool      `json:"has_exec_data"`

	// EIP-7928. The entries themselves are not part of the page model: they are
	// served by /slot/{slotOrHash}/bal and rendered client-side, since a block can touch
	// tens of thousands of addresses.
	BlockAccessListHash []byte              `json:"block_access_list_hash,omitempty"`
	BALSummary          *SlotPageBALSummary `json:"bal_summary,omitempty" ssz-type:"optional"`

	// EIP-7778: block gas delta. In Amsterdam block.gasUsed = max(sum_regular,sum_state)
	// while sum(receipt.gasUsed) includes both regular+state gas per tx (minus refunds).
	// Only set when EL indexing has enriched all tx receipts; nil otherwise.
	SumTxGasUsed        *uint64 `json:"sum_tx_gas_used,omitempty" ssz-type:"optional"`
	BlockGasDelta       *uint64 `json:"block_gas_delta,omitempty" ssz-type:"optional"` // absolute value of block.gasUsed - sum(receipt.gasUsed)
	BlockGasDeltaExcess bool    `json:"block_gas_delta_excess,omitempty"`              // true = block > sum (regular dominates), false = block < sum (state dominates)
}

type SlotPageValidatorName struct {
	Key   uint64 `json:"k"`
	Value string `json:"v"`
}

type SlotPagePayloadHeader struct {
	PayloadStatus      uint16   `json:"payload_status"`
	ParentBlockHash    []byte   `json:"parent_block_hash"`
	ParentBlockRoot    []byte   `json:"parent_block_root"`
	BlockHash          []byte   `json:"block_hash"`
	GasLimit           uint64   `json:"gas_limit"`
	BuilderIndex       uint64   `json:"builder_index"`
	BuilderName        string   `json:"builder_name"`
	BuilderURL         string   `json:"builder_url"`
	Slot               uint64   `json:"slot"`
	Value              uint64   `json:"value"`
	BlobKZGCommitments [][]byte `json:"blob_kzg_commitments"`
	Signature          []byte   `json:"signature"`
}

// SlotDutiesResponse is the JSON payload returned by the lazy duties endpoint
// (/slot/{slot}/duties). Validators holds the resolved global validator indices
// for the requested attester committees or the PTC, and Names lists the known
// names of those validators.
type SlotDutiesResponse struct {
	Validators []uint64        `json:"validators"`
	Names      []*SlotDutyName `json:"names"`
}

// SlotDutyName is the known name of one validator in a SlotDutiesResponse.
type SlotDutyName struct {
	Index uint64 `json:"index"`
	Name  string `json:"name"`
}

// SlotBidSeenResponse is the JSON payload returned by the lazy bid observation
// endpoint (/slot/{slot}/bidseen). Clients holds the observer client names;
// per-bid observations reference them by index.
type SlotBidSeenResponse struct {
	Clients []string          `json:"clients"`
	Bids    []*SlotBidSeenBid `json:"bids"`
}

// SlotBidSeenBid holds the observations for a single bid, identified by its
// dedup key tuple (parent root, parent hash, block hash, builder index).
type SlotBidSeenBid struct {
	ParentRoot   string                    `json:"parent_root"`
	ParentHash   string                    `json:"parent_hash"`
	BlockHash    string                    `json:"block_hash"`
	BuilderIndex int64                     `json:"builder_index"`
	Seen         []*SlotBidSeenObservation `json:"seen"`
}

// SlotBidSeenObservation is one client's first sighting of a bid.
type SlotBidSeenObservation struct {
	// Client is an index into SlotBidSeenResponse.Clients.
	Client uint32 `json:"client"`
	// Time is the first-seen offset in ms from the bid's slot start.
	Time int32 `json:"time"`
}

type SlotPageAttestation struct {
	Slot           uint64   `json:"slot"`
	CommitteeIndex []uint64 `json:"committeeindex"`
	TotalActive    uint64   `json:"total_active"`

	AggregationBits    []byte   `json:"aggregationbits"`
	Validators         []uint64 `json:"validators"`
	IncludedValidators []uint64 `json:"included_validators"`

	PayloadStatus *uint64 `json:"payload_status,omitempty" ssz-type:"optional"`

	Signature []byte `json:"signature" ssz-size:"96"`

	BeaconBlockRoot []byte `json:"beaconblockroot" ssz-size:"32"`
	BeaconBlockSlot uint64 `json:"beaconblockslot"`
	SourceEpoch     uint64 `json:"source_epoch"`
	SourceRoot      []byte `json:"source_root" ssz-size:"32"`
	TargetEpoch     uint64 `json:"target_epoch"`
	TargetRoot      []byte `json:"target_root" ssz-size:"32"`
}

type SlotPageDeposit struct {
	PublicKey             []byte `json:"publickey" ssz-size:"48"`
	Withdrawalcredentials []byte `json:"withdrawalcredentials" ssz-size:"32"`
	Amount                uint64 `json:"amount"`
	Signature             []byte `json:"signature" ssz-size:"96"`
}

type SlotPageVoluntaryExit struct {
	ValidatorIndex uint64 `json:"validatorindex"`
	ValidatorName  string `json:"validatorname"`
	IsBuilder      bool   `json:"is_builder"`
	Epoch          uint64 `json:"epoch"`
	Signature      []byte `json:"signature" ssz-size:"96"`
}

// BlockPageAttesterSlashing is a struct to hold data for attester slashings on the block page
type SlotPageAttesterSlashing struct {
	Attestation1Indices         []uint64               `json:"attestation1_indices"`
	Attestation1Signature       []byte                 `json:"attestation1_signature" ssz-size:"96"`
	Attestation1Slot            uint64                 `json:"attestation1_slot"`
	Attestation1Index           uint64                 `json:"attestation1_index"`
	Attestation1BeaconBlockRoot []byte                 `json:"attestation1_beaconblockroot" ssz-size:"32"`
	Attestation1SourceEpoch     uint64                 `json:"attestation1_source_epoch"`
	Attestation1SourceRoot      []byte                 `json:"attestation1_source_root" ssz-size:"32"`
	Attestation1TargetEpoch     uint64                 `json:"attestation1_target_epoch"`
	Attestation1TargetRoot      []byte                 `json:"attestation1_target_root" ssz-size:"32"`
	Attestation2Indices         []uint64               `json:"attestation2_indices"`
	Attestation2Signature       []byte                 `json:"attestation2_signature" ssz-size:"96"`
	Attestation2Slot            uint64                 `json:"attestation2_slot"`
	Attestation2Index           uint64                 `json:"attestation2_index"`
	Attestation2BeaconBlockRoot []byte                 `json:"attestation2_beaconblockroot" ssz-size:"32"`
	Attestation2SourceEpoch     uint64                 `json:"attestation2_source_epoch"`
	Attestation2SourceRoot      []byte                 `json:"attestation2_source_root" ssz-size:"32"`
	Attestation2TargetEpoch     uint64                 `json:"attestation2_target_epoch"`
	Attestation2TargetRoot      []byte                 `json:"attestation2_target_root" ssz-size:"32"`
	SlashedValidators           []types.NamedValidator `json:"validators"`
}

// BlockPageProposerSlashing is a struct to hold data for proposer slashings on the block page
type SlotPageProposerSlashing struct {
	ProposerIndex     uint64 `json:"proposerindex"`
	ProposerName      string `json:"proposername"`
	Header1Slot       uint64 `json:"header1_slot"`
	Header1ParentRoot []byte `json:"header1_parentroot" ssz-size:"32"`
	Header1StateRoot  []byte `json:"header1_stateroot" ssz-size:"32"`
	Header1BodyRoot   []byte `json:"header1_bodyroot" ssz-size:"32"`
	Header1Signature  []byte `json:"header1_signature"`
	Header2Slot       uint64 `json:"header2_slot"`
	Header2ParentRoot []byte `json:"header2_parentroot" ssz-size:"32"`
	Header2StateRoot  []byte `json:"header2_stateroot" ssz-size:"32"`
	Header2BodyRoot   []byte `json:"header2_bodyroot" ssz-size:"32"`
	Header2Signature  []byte `json:"header2_signature"`
}

type SlotPageBLSChange struct {
	ValidatorIndex uint64 `json:"validatorindex"`
	ValidatorName  string `json:"validatorname"`
	BlsPubkey      []byte `json:"pubkey" ssz-size:"48"`
	Address        []byte `json:"address" ssz-size:"20"`
	Signature      []byte `json:"signature" ssz-size:"96"`
}

type SlotPageWithdrawal struct {
	Index          uint64 `json:"index"`
	ValidatorIndex uint64 `json:"validatorindex"`
	ValidatorName  string `json:"validatorname"`
	IsBuilder      bool   `json:"is_builder"`
	Address        []byte `json:"address" ssz-size:"20"`
	Amount         uint64 `json:"amount"`
	Type           uint8  `json:"type"`
	RefSlot        uint64 `json:"ref_slot"`
	RefSlotRoot    []byte `json:"ref_slot_root" ssz-size:"32"`
}

type SlotPageBlob struct {
	Index         uint64 `json:"index"`
	KzgCommitment []byte `json:"kzg_commitment" ssz-size:"48"`
	KzgProof      []byte `json:"kzg_proof" ssz-size:"48"`
}

type SlotPageBlobDetails struct {
	Index         uint64 `json:"index"`
	Blob          string `json:"blob"`
	KzgCommitment string `json:"kzg_commitment"`
	KzgProof      string `json:"kzg_proof"`
}

type SlotPageTransaction struct {
	Index         uint64  `json:"index"`
	Hash          []byte  `json:"hash" ssz-size:"32"`
	From          []byte  `json:"from" ssz-size:"20"`
	To            []byte  `json:"to" ssz-size:"20"`
	Value         float64 `json:"value"`
	Data          []byte  `json:"data"`
	DataLen       uint64  `json:"datalen"`
	FuncSigStatus uint64  `json:"func_sig_status"`
	FuncBytes     string  `json:"func_bytes"`
	FuncName      string  `json:"func_name"`
	FuncSig       string  `json:"func_sig"`
	Type          uint64  `json:"type"`
	TypeName      string  `json:"type_name"`

	// IsMultiTarget marks a transaction that addresses several recipients rather than
	// one - an EIP-8141 frame transaction - so its missing recipient is not a contract
	// creation. FrameCount is how many calls it carries.
	IsMultiTarget bool   `json:"is_multi_target"`
	FrameCount    uint64 `json:"frame_count"`

	// EL-enriched data (only available when execution indexer is enabled)
	HasElData    bool    `json:"has_el_data"`
	Reverted     bool    `json:"reverted"`
	RevertReason string  `json:"revert_reason,omitempty"`
	GasUsed      uint64  `json:"gas_used"`
	GasLimit     uint64  `json:"gas_limit"`
	TxFee        float64 `json:"tx_fee"`        // Transaction fee in ETH
	EffGasPrice  float64 `json:"eff_gas_price"` // Effective gas price in Gwei
}

type SlotPageDepositRequest struct {
	PublicKey       []byte `db:"pubkey" ssz-size:"48"`
	Exists          bool   `db:"exists"`
	IsBuilder       bool   `db:"is_builder"`
	ValidatorIndex  uint64 `db:"valindex"`
	ValidatorName   string `db:"valname"`
	WithdrawalCreds []byte `db:"withdrawal_creds" ssz-size:"32"`
	Amount          uint64 `db:"amount"`
	Signature       []byte `db:"signature" ssz-size:"96"`
	Index           uint64 `db:"index"`
}

type SlotPageWithdrawalRequest struct {
	Address        []byte `db:"address" ssz-size:"20"`
	PublicKey      []byte `db:"pubkey" ssz-size:"48"`
	Exists         bool   `db:"exists"`
	ValidatorIndex uint64 `db:"valindex"`
	ValidatorName  string `db:"valname"`
	IsBuilder      bool   `db:"is_builder"`
	Amount         uint64 `db:"amount"`
}

type SlotPageConsolidationRequest struct {
	Address         []byte `db:"address" ssz-size:"20"`
	SourcePubkey    []byte `db:"source_pubkey" ssz-size:"48"`
	SourceFound     bool   `db:"source_bool"`
	SourceIndex     uint64 `db:"source_index"`
	SourceName      string `db:"source_name"`
	SourceIsBuilder bool   `db:"source_is_builder"`
	TargetPubkey    []byte `db:"target_pubkey" ssz-size:"48"`
	TargetFound     bool   `db:"target_bool"`
	TargetIndex     uint64 `db:"target_index"`
	TargetName      string `db:"target_name"`
	TargetIsBuilder bool   `db:"target_is_builder"`
	Epoch           uint64 `db:"epoch"`
}

type SlotPageBuilderDepositRequest struct {
	PublicKey         []byte `json:"pubkey" ssz-size:"48"`
	WithdrawalCreds   []byte `json:"withdrawal_creds" ssz-size:"32"`
	Amount            uint64 `json:"amount"`
	Signature         []byte `json:"signature" ssz-size:"96"`
	HasBuilderIndex   bool   `json:"has_builder_index"`
	BuilderIndex      uint64 `json:"builder_index"`
	IsInactiveBuilder bool   `json:"is_inactive_builder"` // pubkey is a known builder but its index was reused
}

// SlotPagePreregistration is a validator or builder preregistration request.
type SlotPagePreregistration struct {
	IsBuilder       bool   `json:"is_builder"`
	PublicKey       []byte `json:"pubkey" ssz-size:"48"`
	WithdrawalCreds []byte `json:"withdrawal_creds" ssz-size:"32"`
	VRFRoot         []byte `json:"vrf_root"`
}

// SlotPageVoluntaryExitRequest is an execution layer voluntary exit request.
type SlotPageVoluntaryExitRequest struct {
	PublicKey      []byte `json:"pubkey" ssz-size:"48"`
	Exists         bool   `json:"exists"`
	ValidatorIndex uint64 `json:"validator_index"`
	ValidatorName  string `json:"validator_name"`
}

// SlotPageSweepThresholdRequest is an execution layer set sweep threshold request (EIP-8148).
type SlotPageSweepThresholdRequest struct {
	SourceAddress  []byte `json:"source_address" ssz-size:"20"`
	PublicKey      []byte `json:"pubkey" ssz-size:"48"`
	Threshold      uint64 `json:"threshold"`
	Exists         bool   `json:"exists"`
	ValidatorIndex uint64 `json:"validator_index"`
	ValidatorName  string `json:"validator_name"`
}

type SlotPageBuilderExitRequest struct {
	SourceAddress     []byte `json:"source_address" ssz-size:"20"`
	PublicKey         []byte `json:"pubkey" ssz-size:"48"`
	HasBuilderIndex   bool   `json:"has_builder_index"`
	BuilderIndex      uint64 `json:"builder_index"`
	IsInactiveBuilder bool   `json:"is_inactive_builder"` // pubkey is a known builder but its index was reused
}

type SlotPageValidatorPQRegistrationRequest struct {
	SourceAddress  []byte `json:"source_address" ssz-size:"20"`
	PublicKey      []byte `json:"pubkey" ssz-size:"48"`
	PQData         []byte `json:"pq_data" ssz-size:"80"`
	SweepThreshold uint64 `json:"sweep_threshold"`
	Exists         bool   `json:"exists"`
	ValidatorIndex uint64 `json:"validator_index"`
	ValidatorName  string `json:"validator_name"`
	// A consolidation registration names the public key of its target instead of key material.
	IsConsolidation bool   `json:"is_consolidation"`
	TargetPublicKey []byte `json:"target_pubkey,omitempty"`
	TargetExists    bool   `json:"target_exists"`
	TargetIndex     uint64 `json:"target_index"`
	TargetName      string `json:"target_name"`
}

type SlotPageBuilderPQRegistrationRequest struct {
	SourceAddress     []byte `json:"source_address" ssz-size:"20"`
	PublicKey         []byte `json:"pubkey" ssz-size:"48"`
	PQData            []byte `json:"pq_data" ssz-size:"40"`
	HasBuilderIndex   bool   `json:"has_builder_index"`
	BuilderIndex      uint64 `json:"builder_index"`
	BuilderName       string `json:"builder_name"`
	IsInactiveBuilder bool   `json:"is_inactive_builder"` // pubkey is a known builder but its index was reused
}

type SlotPageBid struct {
	ParentRoot   []byte `json:"parent_root"`
	ParentHash   []byte `json:"parent_hash"`
	BlockHash    []byte `json:"block_hash"`
	FeeRecipient []byte `json:"fee_recipient"`
	GasLimit     uint64 `json:"gas_limit"`
	BuilderIndex uint64 `json:"builder_index"`
	BuilderName  string `json:"builder_name"`
	BuilderURL   string `json:"builder_url"`
	IsSelfBuilt  bool   `json:"is_self_built"`
	Slot         uint64 `json:"slot"`
	Value        uint64 `json:"value"`
	ElPayment    uint64 `json:"el_payment"`
	TotalValue   uint64 `json:"total_value"`
	IsWinning    bool   `json:"is_winning"`
	// ElPaymentUnknown: self-built bid whose payload fees (shown as its EL payment) are not
	// indexed, so the value is not known rather than 0.
	ElPaymentUnknown bool `json:"el_payment_unknown"`

	// Bid target classification: which parent tuple (parent_block_root, parent_block_hash)
	// the bid builds on, relative to the displayed block's parent chain.
	ClassLabel  string `json:"class_label"`   // badge text, e.g. "parent (full)", "grandparent (empty)"
	ClassColor  string `json:"class_color"`   // badge color key: success|warning|purple|secondary|dark|danger
	ClassTitle  string `json:"class_title"`   // tooltip with target block / EL head details
	ParentSlot  uint64 `json:"parent_slot"`   // slot of the targeted beacon parent block
	ParentKnown bool   `json:"parent_known"`  // targeted beacon parent block was resolved (enables linking)
	IsParentBid bool   `json:"is_parent_bid"` // targets the displayed block's actual parent root (others are listed last, grayed out)

	// Gossip visibility: how many of the connected clients observed the bid.
	// SeenTotal 0 = no observation data (rows from before seen tracking).
	SeenCount uint32 `json:"seen_count"`
	SeenTotal uint32 `json:"seen_total"`
	SeenColor string `json:"seen_color"` // badge color key: success|warning|danger
}

// SlotPageBuilderPayment holds the Gloas builder-payment vote quorum for a slot: the same-slot
// attester balance (Weight) versus the per-slot quorum base, and whether it reaches the 60% quorum
// that settles the builder's (delayed) payment.
type SlotPageBuilderPayment struct {
	Weight             uint64  `json:"weight"`               // Same-slot attester balance backing the payment (Gwei)
	Base               uint64  `json:"base"`                 // Per-slot quorum base = total active balance / slots-per-epoch (Gwei)
	Percent            float64 `json:"percent"`              // Weight as a percentage of Base
	Quorum             float64 `json:"quorum"`               // Quorum threshold percentage (60%)
	MetQuorum          bool    `json:"met_quorum"`           // Whether Percent >= Quorum (payment settles)
	PayloadNotIncluded bool    `json:"payload_not_included"` // Whether the payload was missed or orphaned (not canonical)
	BidValue           uint64  `json:"bid_value"`            // The builder's committed bid value (Gwei)
	WithdrawalEpoch    uint64  `json:"withdrawal_epoch"`     // Epoch the settled payment is withdrawn from the builder (N+2)
}

// SlotPagePtcVotes holds PTC (Payload Timeliness Committee) vote information for a slot.
// These are payload attestations included in this block for the PREVIOUS slot.
type SlotPagePtcVotes struct {
	VotedSlot       uint64                  `json:"voted_slot"`        // The slot the votes are for (previous slot)
	VotedBlockRoot  []byte                  `json:"voted_block_root"`  // The block root being voted on
	TotalPtcSize    uint64                  `json:"total_ptc_size"`    // Total PTC committee size
	Aggregates      []*SlotPagePtcAggregate `json:"aggregates"`        // Up to 4 aggregates for different vote flag combinations
	NonVoters       []types.NamedValidator  `json:"non_voters"`        // Validators that did not vote
	NonVoterCount   uint64                  `json:"non_voter_count"`   // Number of non-voters
	NonVoterPercent float64                 `json:"non_voter_percent"` // Percentage of non-voters
	Participation   float64                 `json:"participation"`     // Overall participation rate
}

// SlotPagePtcAggregate represents a single PTC vote aggregate for a specific vote flag combination.
type SlotPagePtcAggregate struct {
	PayloadPresent    bool                   `json:"payload_present"`     // Whether the payload was present
	BlobDataAvailable bool                   `json:"blob_data_available"` // Whether blob data was available
	AggregationBits   []byte                 `json:"aggregation_bits"`    // Bitfield of participating validators
	Validators        []types.NamedValidator `json:"validators"`          // Validators that voted
	Signature         []byte                 `json:"signature"`           // Aggregate signature
	VoteCount         uint64                 `json:"vote_count"`          // Number of votes in this aggregate
	VotePercent       float64                `json:"vote_percent"`        // Percentage of committee
}

// SlotExecutionProofsResponse is the JSON body of the lazy execution proofs tab of
// the slot page: the proofs of the block with what they commit to, and the public
// input the block expects a valid proof to commit to, which a verifier compares
// the proof's public values against.
type SlotExecutionProofsResponse struct {
	Slot      uint64 `json:"slot"`
	BlockRoot string `json:"block_root"`
	// ExpectedPublicInput is derived from the block's payload envelope; nil if
	// it is not available (ExpectedPublicInputError says why).
	ExpectedPublicInput      *SlotExecutionProofPublicInput `json:"expected_public_input" ssz-type:"optional"`
	ExpectedPublicInputError string                         `json:"expected_public_input_error,omitempty"`
	Proofs                   []*SlotExecutionProof          `json:"proofs"`
}

// SlotExecutionProofPublicInput is the public input of an execution proof: the
// root of the validated NewPayloadRequest, the outcome, the chain and the input
// schema. Raw is its 43-byte SSZ serialization, the form the zkVM guests reveal.
type SlotExecutionProofPublicInput struct {
	NewPayloadRequestRoot string `json:"new_payload_request_root"`
	SuccessfulValidation  bool   `json:"successful_validation"`
	ChainID               uint64 `json:"chain_id"`
	SchemaID              uint16 `json:"schema_id"`
	Raw                   string `json:"raw"`
}

// SlotExecutionProof is one EIP-8025 execution proof of the block, without the proof
// bytes (served by DownloadUrl), with what the explorer can tell about it short of
// verifying the zero knowledge proof.
type SlotExecutionProof struct {
	ProofType uint8  `json:"proof_type"`
	ProofName string `json:"proof_name"`
	// Guest and ZkVM identify the program and proof system of the proof type;
	// ProgramVK is the registered verification key of the program, in the
	// encoding the zkVM's verifier takes.
	Guest     string `json:"guest"`
	ZkVM      string `json:"zkvm"`
	ProgramVK string `json:"program_vk"`
	// Verification is the outcome of verifying the proof with the explorer's
	// embedded zkVM verifiers when it was collected: valid, invalid,
	// unverifiable (no verifier for the zkVM) or unknown; Verifier is the
	// verifier release that produced it.
	Verification string `json:"verification"`
	Verifier     string `json:"verifier,omitempty"`
	// The prover that signed the proof envelope; the signature was checked
	// against the block's validator set when the proof was collected.
	ValidatorIndex uint64 `json:"validator_index"`
	ValidatorName  string `json:"validator_name"`
	Signature      string `json:"signature"`
	SignatureValid bool   `json:"signature_valid"`
	ProverActive   bool   `json:"prover_active"`
	Size           uint32 `json:"size"`
	DownloadUrl    string `json:"download_url"`
	// The values read from the proof bytes: the public input it commits to, and
	// the zkVM-specific metadata around it (nil/empty where the zkVM has none).
	ProofMode            string                         `json:"proof_mode,omitempty"`
	SdkVersion           string                         `json:"sdk_version,omitempty"`
	CommittedPublicInput *SlotExecutionProofPublicInput `json:"committed_public_input" ssz-type:"optional"`
	CommittedProgramVK   string                         `json:"committed_program_vk,omitempty"`
	DecodeError          string                         `json:"decode_error,omitempty"`
	// PublicInputMatch tells whether the committed public input is the expected
	// one, ProgramVKMatch whether the key the proof carries is the registered
	// one; nil where unknown.
	PublicInputMatch *bool `json:"public_input_match" ssz-type:"optional"`
	ProgramVKMatch   *bool `json:"program_vk_match" ssz-type:"optional"`
}

// SlotBlockAccessListResponse is the JSON body of the lazy block access list
// endpoint (/slot/{slotOrHash}/bal) that the slot page's access list tab renders.
type SlotBlockAccessListResponse struct {
	Entries []*SlotPageBlockAccessListEntry `json:"entries"`
}

type SlotPageBlockAccessListEntry struct {
	Address        []byte                           `json:"address"`
	StorageChanges []*SlotPageBlockBALStorageChange `json:"storage_changes,omitempty"`
	StorageReads   [][]byte                         `json:"storage_reads,omitempty"`
	BalanceChanges []*SlotPageBlockBALBalanceChange `json:"balance_changes,omitempty"`
	NonceChanges   []*SlotPageBlockBALNonceChange   `json:"nonce_changes,omitempty"`
	CodeChanges    []*SlotPageBlockBALCodeChange    `json:"code_changes,omitempty"`
}

type SlotPageBlockBALStorageChange struct {
	Slot    []byte                               `json:"slot"`
	Changes []*SlotPageBlockBALStorageSlotChange `json:"changes"`
}

type SlotPageBlockBALStorageSlotChange struct {
	BlockAccessIndex uint16 `json:"block_access_index"`
	Value            []byte `json:"value"`
}

type SlotPageBlockBALBalanceChange struct {
	BlockAccessIndex uint16 `json:"block_access_index"`
	Balance          []byte `json:"balance"` // uint256 as bytes
}

type SlotPageBlockBALNonceChange struct {
	BlockAccessIndex uint16 `json:"block_access_index"`
	Nonce            uint64 `json:"nonce"`
}

type SlotPageBlockBALCodeChange struct {
	BlockAccessIndex uint16 `json:"block_access_index"`
	Code             []byte `json:"code"`
	CodeHash         []byte `json:"code_hash,omitempty"`
}

// SlotPageBALSummary holds block-level BAL aggregates for EIP-8038 visibility.
type SlotPageBALSummary struct {
	UniqueAddresses   uint64 `json:"unique_addresses"`
	StorageSlotWrites uint64 `json:"storage_slot_writes"`
	StorageWriteOps   uint64 `json:"storage_write_ops"`
	ColdStorageReads  uint64 `json:"cold_storage_reads"`
	BalanceChanges    uint64 `json:"balance_changes"`
	CodeChanges       uint64 `json:"code_changes"`
	NonceChanges      uint64 `json:"nonce_changes"`
}
