package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
	"net/http"
	"strconv"
	"strings"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"
)

// parseSlotOrHashFilter parses a "slotOrHash" path parameter (slot number or
// 0x-prefixed 32-byte block root) into a BlockFilter with WithOrphaned=1.
// Returns nil after writing a 400 response when the value can't be parsed.
// Callers can layer extra filter fields (WithMissing, BuilderIndex, ...) on
// top of the returned filter as needed.
func parseSlotOrHashFilter(w http.ResponseWriter, slotOrHash string) *dbtypes.BlockFilter {
	if strings.HasPrefix(slotOrHash, "0x") && len(slotOrHash) == 66 {
		rootBytes, err := hex.DecodeString(strings.TrimPrefix(slotOrHash, "0x"))
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid root format"}`, http.StatusBadRequest)
			return nil
		}
		return &dbtypes.BlockFilter{
			BlockRoot:    rootBytes,
			WithOrphaned: 1,
		}
	}
	slot, err := strconv.ParseUint(slotOrHash, 10, 64)
	if err != nil {
		http.Error(w, `{"status": "ERROR: invalid slot number or root format"}`, http.StatusBadRequest)
		return nil
	}
	return &dbtypes.BlockFilter{
		Slot:         &slot,
		WithOrphaned: 1,
	}
}

// resolveSlotOrHash parses a "slotOrHash" path parameter and returns the
// matching slot record, preferring the canonical block over orphaned ones
// when a slot number matches several. Returns nil after writing the
// appropriate JSON error response when the value can't be parsed (400) or no
// block is found (404). Shared by all /v1/slot/{slotOrHash}/... endpoints
// that only make sense when an actual block exists.
func resolveSlotOrHash(ctx context.Context, w http.ResponseWriter, slotOrHash string) *dbtypes.Slot {
	filter := parseSlotOrHashFilter(w, slotOrHash)
	if filter == nil {
		return nil
	}

	var block *dbtypes.Slot

	for _, assignedSlot := range services.GlobalBeaconService.GetDbBlocksByFilter(ctx, filter, 0, 10, 0) {
		if assignedSlot.Block == nil {
			continue
		}

		if assignedSlot.Block.Status == dbtypes.Canonical {
			return assignedSlot.Block
		}

		if block == nil {
			block = assignedSlot.Block
		}
	}

	if block == nil {
		http.Error(w, `{"status": "ERROR: slot not found"}`, http.StatusNotFound)
	}

	return block
}

// APISlotResponse represents the response for slot information
type APISlotResponse struct {
	Status string       `json:"status"`
	Data   *APISlotData `json:"data"`
}

// APISlotData represents detailed slot information
type APISlotData struct {
	AttestationsCount          uint64         `json:"attestationscount"`
	AttesterSlashingsCount     uint64         `json:"attesterslashingscount"`
	BlockRoot                  string         `json:"blockroot"`
	DepositsCount              uint64         `json:"depositscount"`
	Epoch                      uint64         `json:"epoch"`
	ExecBaseFeePerGas          uint64         `json:"exec_base_fee_per_gas"`
	ExecBlockHash              string         `json:"exec_block_hash"`
	ExecBlockNumber            uint64         `json:"exec_block_number"`
	ExecExtraData              string         `json:"exec_extra_data"`
	ExecFeeRecipient           string         `json:"exec_fee_recipient"`
	ExecGasLimit               uint64         `json:"exec_gas_limit"`
	ExecGasUsed                uint64         `json:"exec_gas_used"`
	ExecTransactionsCount      uint64         `json:"exec_transactions_count"`
	Graffiti                   string         `json:"graffiti"`
	GraffitiText               string         `json:"graffiti_text"`
	ParentRoot                 string         `json:"parentroot"`
	Proposer                   uint64         `json:"proposer"`
	ProposerSlashingsCount     uint64         `json:"proposerslashingscount"`
	Slot                       uint64         `json:"slot"`
	StateRoot                  string         `json:"stateroot"`
	Status                     string         `json:"status"`
	SyncAggregateParticipation float64        `json:"syncaggregate_participation"`
	VoluntaryExitsCount        uint64         `json:"voluntaryexitscount"`
	WithdrawalCount            uint64         `json:"withdrawalcount"`
	BlobCount                  uint64         `json:"blob_count"`
	PQ                         *APISlotPQData `json:"pq,omitempty"`
}

// APISlotPQData represents the post-quantum fields of a pq fork block
type APISlotPQData struct {
	XMSSSignature        string `json:"xmss_signature"`
	XMSSLeafIndex        uint64 `json:"xmss_leaf_index"`
	VRFLeaf              string `json:"vrf_leaf"`
	VRFProof             string `json:"vrf_proof"`
	AttestationProofSize uint64 `json:"attestation_proof_size"`
}

// APISlotV1 returns information about a specific slot by slot number or block root
// @Summary Get slot information
// @Description Returns detailed information about a specific slot from the database. Accepts either slot number or block root (0x-prefixed hex)
// @Tags Slot
// @Produce json
// @Param slotOrHash path string true "Slot number or block root (0x-prefixed hex)"
// @Success 200 {object} APISlotResponse
// @Failure 400 {object} map[string]string "Invalid slot number or root format"
// @Failure 404 {object} map[string]string "Slot not found"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/slot/{slotOrHash} [get]
// @ID getSlot
func APISlotV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	filter := parseSlotOrHashFilter(w, mux.Vars(r)["slotOrHash"])
	if filter == nil {
		return
	}
	// Unlike the other slot endpoints, this one surfaces "Missing" slots when
	// queried by slot number — there's no block but the assignment still tells
	// us the proposer. Querying by root never matches a missing slot (no root
	// exists), so this flag only kicks in for slot-number queries.
	if filter.Slot != nil {
		filter.WithMissing = 1
	}

	chainState := services.GlobalBeaconService.GetChainState()
	assignedSlots := services.GlobalBeaconService.GetDbBlocksByFilter(r.Context(), filter, 0, 10, 0)

	if len(assignedSlots) == 0 {
		http.Error(w, `{"status": "ERROR: slot not found"}`, http.StatusNotFound)
		return
	}

	assignedSlot := assignedSlots[0]
	for _, candidate := range assignedSlots {
		if candidate.Block != nil && candidate.Block.Status == dbtypes.Canonical {
			assignedSlot = candidate
			break
		}
	}

	// Convert AssignedSlot to our API response format
	if assignedSlot.Block == nil {
		// Missing block - create minimal response
		response := APISlotResponse{
			Status: "OK",
			Data: &APISlotData{
				Slot:     assignedSlot.Slot,
				Proposer: assignedSlot.Proposer,
				Status:   "Missing",
				Epoch:    uint64(chainState.EpochOfSlot(phase0.Slot(assignedSlot.Slot))),
			},
		}

		if err := json.NewEncoder(w).Encode(response); err != nil {
			logrus.WithError(err).Error("failed to encode response")
			http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
		}
		return
	}

	// Process actual block data
	dbSlot := assignedSlot.Block

	// Convert status
	var status string
	switch dbSlot.Status {
	case dbtypes.Missing:
		status = "Missing"
	case dbtypes.Canonical:
		status = "Canonical"
	case dbtypes.Orphaned:
		status = "Orphaned"
	default:
		status = "Unknown"
	}

	// Build response
	data := &APISlotData{
		AttestationsCount:          dbSlot.AttestationCount,
		AttesterSlashingsCount:     dbSlot.AttesterSlashingCount,
		BlockRoot:                  fmt.Sprintf("0x%x", dbSlot.Root),
		DepositsCount:              dbSlot.DepositCount,
		Epoch:                      uint64(chainState.EpochOfSlot(phase0.Slot(dbSlot.Slot))),
		Graffiti:                   fmt.Sprintf("0x%x", dbSlot.Graffiti),
		GraffitiText:               dbSlot.GraffitiText,
		ParentRoot:                 fmt.Sprintf("0x%x", dbSlot.ParentRoot),
		Proposer:                   dbSlot.Proposer,
		ProposerSlashingsCount:     dbSlot.ProposerSlashingCount,
		Slot:                       dbSlot.Slot,
		StateRoot:                  fmt.Sprintf("0x%x", dbSlot.StateRoot),
		Status:                     status,
		SyncAggregateParticipation: float64(dbSlot.SyncParticipation),
		VoluntaryExitsCount:        dbSlot.ExitCount,
		WithdrawalCount:            dbSlot.WithdrawCount,
		ExecTransactionsCount:      dbSlot.EthTransactionCount,
		BlobCount:                  dbSlot.BlobCount,
	}

	// Add execution layer data if available
	if dbSlot.EthBlockNumber != nil {
		data.ExecBlockNumber = *dbSlot.EthBlockNumber
	}
	if len(dbSlot.EthBlockHash) > 0 {
		data.ExecBlockHash = fmt.Sprintf("0x%x", dbSlot.EthBlockHash)
	}
	if len(dbSlot.EthBlockExtra) > 0 {
		data.ExecExtraData = fmt.Sprintf("0x%x", dbSlot.EthBlockExtra)
	}
	if len(dbSlot.EthFeeRecipient) > 0 {
		data.ExecFeeRecipient = fmt.Sprintf("0x%x", dbSlot.EthFeeRecipient)
	}
	data.ExecGasLimit = dbSlot.EthGasLimit
	data.ExecGasUsed = dbSlot.EthGasUsed
	data.ExecBaseFeePerGas = dbSlot.EthBaseFee

	if chainState.IsPqEnabled(chainState.EpochOfSlot(phase0.Slot(dbSlot.Slot))) {
		blockData, err := services.GlobalBeaconService.GetSlotDetailsByBlockroot(r.Context(), phase0.Root(dbSlot.Root))
		if err == nil && blockData != nil && blockData.Block != nil && blockData.Block.Version == spec.DataVersionPQ {
			body := blockData.Block.Message.Body
			vrfProof := make([]byte, 0, pq.VRFProofLength*32)

			for i := range body.VRFReveal {
				vrfProof = append(vrfProof, body.VRFReveal[i][:]...)
			}

			signature := blockData.Block.XMSSSignature
			data.PQ = &APISlotPQData{
				XMSSSignature:        fmt.Sprintf("0x%x", signature[:]),
				XMSSLeafIndex:        uint64(signature.LeafIndex()),
				VRFLeaf:              fmt.Sprintf("0x%x", body.VRFReveal[0][:]),
				VRFProof:             fmt.Sprintf("0x%x", vrfProof),
				AttestationProofSize: uint64(len(body.AttestationProof)),
			}
		}
	}

	response := APISlotResponse{
		Status: "OK",
		Data:   data,
	}

	// Send response
	if err := json.NewEncoder(w).Encode(response); err != nil {
		logrus.WithError(err).Error("failed to encode response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
		return
	}
}
