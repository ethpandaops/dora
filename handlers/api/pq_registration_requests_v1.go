package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"
)

// APIPQRegistrationRequestsResponse represents the response structure for PQ registration requests list
type APIPQRegistrationRequestsResponse struct {
	Status string                         `json:"status"`
	Data   *APIPQRegistrationRequestsData `json:"data"`
}

// APIPQRegistrationRequestsData contains the PQ registration requests data
type APIPQRegistrationRequestsData struct {
	PQRegistrationRequests []*APIPQRegistrationRequestInfo `json:"pq_registration_requests"`
	Count                  uint64                          `json:"count"`
	TotalRequests          uint64                          `json:"total_requests"`
}

// APIPQRegistrationRequestInfo represents information about a single PQ registration request
type APIPQRegistrationRequestInfo struct {
	SlotNumber           uint64                             `json:"slot_number"`
	SlotRoot             string                             `json:"slot_root"`
	Time                 int64                              `json:"time"`
	Orphaned             bool                               `json:"orphaned"`
	Type                 string                             `json:"type"` // validator or builder
	SourceAddress        string                             `json:"source_address"`
	PublicKey            string                             `json:"public_key"`
	OwnerIndex           uint64                             `json:"owner_index,omitempty"`
	OwnerName            string                             `json:"owner_name,omitempty"`
	OwnerValid           bool                               `json:"owner_valid"`
	PQData               string                             `json:"pq_data"`
	PQPublicKey          string                             `json:"pq_public_key,omitempty"`
	VRFRoot              string                             `json:"vrf_root,omitempty"`
	IsConsolidation      bool                               `json:"is_consolidation"`
	TargetPublicKey      string                             `json:"target_public_key,omitempty"`
	TargetValidatorIndex uint64                             `json:"target_validator_index,omitempty"`
	TargetValidatorName  string                             `json:"target_validator_name,omitempty"`
	TargetValidatorValid bool                               `json:"target_validator_valid"`
	SweepThreshold       uint64                             `json:"sweep_threshold"`
	Result               uint8                              `json:"result"`
	ResultMessage        string                             `json:"result_message,omitempty"`
	TxStatus             uint64                             `json:"tx_status"` // 0=unknown, 1=confirmed, 2=orphaned
	TransactionHash      string                             `json:"transaction_hash,omitempty"`
	TransactionDetails   *APIPQRegistrationRequestTxDetails `json:"transaction_details,omitempty"`
}

// APIPQRegistrationRequestTxDetails represents transaction details for a PQ registration request
type APIPQRegistrationRequestTxDetails struct {
	BlockNumber  uint64  `json:"block_number"`
	BlockHash    string  `json:"block_hash"`
	BlockTime    int64   `json:"block_time"`
	TxOrigin     string  `json:"tx_origin"`
	TxTarget     string  `json:"tx_target"`
	TxHash       string  `json:"tx_hash"`
	Fee          *uint64 `json:"fee,omitempty"`
	DequeueBlock uint64  `json:"dequeue_block"`
}

// APIPQRegistrationRequestsV1 returns a list of PQ registration requests with filters
// @Summary Get PQ registration requests list
// @Description Returns a list of EIP-8483 validator or builder PQ registration requests (EL triggered) that were included in beacon blocks, with detailed information and filtering options. Pending requests (transactions not yet dequeued into a beacon block) are not part of this list.
// @Tags pq_registration_requests
// @Accept json
// @Produce json
// @Param limit query int false "Number of PQ registration requests to return (max 100)"
// @Param offset query int false "Offset for pagination"
// @Param type query string false "Registration type (validator or builder, default validator)"
// @Param min_slot query int false "Minimum slot number"
// @Param max_slot query int false "Maximum slot number"
// @Param source_address query string false "Filter by source address"
// @Param min_index query int false "Minimum validator or builder index"
// @Param max_index query int false "Maximum validator or builder index"
// @Param validator_name query string false "Filter by validator name (validator type only)"
// @Param target query string false "Filter consolidation registrations by target validator index or public key (validator type only)"
// @Param status query string false "Filter by result (applied, rejected or unknown)"
// @Param with_orphaned query int false "Include orphaned requests (2=orphaned only, 1=include all, 0=exclude orphaned)"
// @Param public_key query string false "Filter by public key"
// @Success 200 {object} APIPQRegistrationRequestsResponse
// @Failure 400 {object} map[string]string "Invalid parameters"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/pq_registration_requests [get]
// @ID getPQRegistrationRequests
func APIPQRegistrationRequestsV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	query := r.URL.Query()

	// Parse limit parameter
	limit := uint64(50)
	limitStr := query.Get("limit")
	if limitStr != "" {
		parsedLimit, err := strconv.ParseUint(limitStr, 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid limit parameter"}`, http.StatusBadRequest)
			return
		}
		if parsedLimit > 100 {
			parsedLimit = 100
		}
		if parsedLimit > 0 {
			limit = parsedLimit
		}
	}

	// Parse offset parameter
	offset := uint64(0)
	offsetStr := query.Get("offset")
	if offsetStr != "" {
		parsedOffset, err := strconv.ParseUint(offsetStr, 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid offset parameter"}`, http.StatusBadRequest)
			return
		}
		offset = parsedOffset
	}

	// Parse type parameter
	builder := false
	requestType := "validator"
	switch query.Get("type") {
	case "", "validator":
	case "builder":
		builder = true
		requestType = "builder"
	default:
		http.Error(w, `{"status": "ERROR: invalid type parameter"}`, http.StatusBadRequest)
		return
	}

	// Parse filter parameters
	var minSlot, maxSlot, minIndex, maxIndex uint64
	var sourceAddr, validatorName, target, pubkey string
	var withOrphaned uint8 = 1 // Default to include orphaned

	if minSlotStr := query.Get("min_slot"); minSlotStr != "" {
		if parsed, err := strconv.ParseUint(minSlotStr, 10, 64); err == nil {
			minSlot = parsed
		}
	}

	if maxSlotStr := query.Get("max_slot"); maxSlotStr != "" {
		if parsed, err := strconv.ParseUint(maxSlotStr, 10, 64); err == nil {
			maxSlot = parsed
		}
	}

	if minIndexStr := query.Get("min_index"); minIndexStr != "" {
		if parsed, err := strconv.ParseUint(minIndexStr, 10, 64); err == nil {
			minIndex = parsed
		}
	}

	if maxIndexStr := query.Get("max_index"); maxIndexStr != "" {
		if parsed, err := strconv.ParseUint(maxIndexStr, 10, 64); err == nil {
			maxIndex = parsed
		}
	}

	sourceAddr = query.Get("source_address")
	pubkey = query.Get("public_key")
	if !builder {
		validatorName = query.Get("validator_name")
		target = query.Get("target")
	}

	var results []uint8
	switch query.Get("status") {
	case "":
	case "applied":
		results = []uint8{
			dbtypes.PQRegistrationResultRegistered,
			dbtypes.PQRegistrationResultUpdated,
			dbtypes.PQRegistrationResultUnchanged,
			dbtypes.PQRegistrationResultAccepted,
		}
	case "rejected":
		results = []uint8{
			dbtypes.PQRegistrationResultNotFound,
			dbtypes.PQRegistrationResultExited,
			dbtypes.PQRegistrationResultInvalidCredentials,
			dbtypes.PQRegistrationResultInvalidSender,
			dbtypes.PQRegistrationResultDuplicateKey,
			dbtypes.PQRegistrationResultInvalidTarget,
			dbtypes.PQRegistrationResultInvalidSweepThreshold,
		}
	case "unknown":
		results = []uint8{dbtypes.PQRegistrationResultUnknown}
	default:
		http.Error(w, `{"status": "ERROR: invalid status parameter"}`, http.StatusBadRequest)
		return
	}

	if orphanedStr := query.Get("with_orphaned"); orphanedStr != "" {
		if parsed, err := strconv.ParseUint(orphanedStr, 10, 8); err == nil {
			withOrphaned = uint8(parsed)
		}
	}

	// Filter consolidation registrations by target: a validator index, or the PQ data naming a public key
	var targetIndex *uint64
	var targetPQData []byte
	if target != "" {
		if index, err := strconv.ParseUint(target, 10, 64); err == nil {
			targetIndex = &index
		} else {
			targetPQData = make([]byte, 80)
			if targetPubkey := utils.ParsePubKeyFilter(target); len(targetPubkey) == 48 {
				copy(targetPQData[32:], targetPubkey)
			} else {
				// not a public key: match nothing
				targetPQData[0] = 0xff
			}
		}
	}

	// Build PQ registration filter
	pqRegistrationFilter := &dbtypes.PQRegistrationFilter{
		Builder:       builder,
		MinSlot:       minSlot,
		MaxSlot:       maxSlot,
		PublicKey:     utils.ParsePubKeyFilter(pubkey),
		SourceAddress: common.FromHex(sourceAddr),
		MinIndex:      minIndex,
		MaxIndex:      maxIndex,
		OwnerName:     validatorName,
		TargetIndex:   targetIndex,
		PQData:        targetPQData,
		Results:       results,
		WithOrphaned:  withOrphaned,
	}

	// Get PQ registration requests from service
	dbPQRegistrations, totalRequests := services.GlobalBeaconService.GetPQRegistrationsByFilter(
		r.Context(), pqRegistrationFilter, offset, uint32(limit))

	chainState := services.GlobalBeaconService.GetChainState()

	pqRegistrationRequests := make([]*APIPQRegistrationRequestInfo, 0, len(dbPQRegistrations))
	for _, registration := range dbPQRegistrations {
		request := registration.Request
		requestInfo := &APIPQRegistrationRequestInfo{
			SlotNumber:     request.SlotNumber,
			SlotRoot:       fmt.Sprintf("0x%x", request.SlotRoot),
			Time:           chainState.SlotToTime(phase0.Slot(request.SlotNumber)).Unix(),
			Orphaned:       registration.RequestOrphaned,
			Type:           requestType,
			SourceAddress:  common.BytesToAddress(request.SourceAddress).Hex(),
			PublicKey:      fmt.Sprintf("0x%x", request.PublicKey),
			PQData:         fmt.Sprintf("0x%x", request.PQData),
			SweepThreshold: uint64(request.SweepThreshold),
			Result:         request.Result,
			ResultMessage:  getPQRegistrationResultMessage(request.Result, builder),
		}

		// Set owner information
		if request.OwnerIndex != nil {
			requestInfo.OwnerIndex = *request.OwnerIndex
			requestInfo.OwnerValid = true
			if builder {
				requestInfo.OwnerName = services.GlobalBeaconService.GetBuilderName(*request.OwnerIndex)
			} else {
				requestInfo.OwnerName = services.GlobalBeaconService.GetValidatorNameAt(*request.OwnerIndex, phase0.Slot(request.SlotNumber))
			}
		}

		// Set PQ key or consolidation target information
		if !builder && len(request.PQData) == 80 {
			if [32]byte(request.PQData[:32]) == [32]byte{} {
				targetPubkey := request.PQData[32:]
				requestInfo.IsConsolidation = true
				requestInfo.TargetPublicKey = fmt.Sprintf("0x%x", targetPubkey)

				targetValidator := request.TargetIndex
				if targetValidator == nil {
					if index, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(targetPubkey)); found {
						resolved := uint64(index)
						targetValidator = &resolved
					}
				}
				if targetValidator != nil {
					requestInfo.TargetValidatorIndex = *targetValidator
					requestInfo.TargetValidatorName = services.GlobalBeaconService.GetValidatorNameAt(*targetValidator, phase0.Slot(request.SlotNumber))
					requestInfo.TargetValidatorValid = true
				}
			} else {
				requestInfo.PQPublicKey = fmt.Sprintf("0x%x", request.PQData[:40])
				requestInfo.VRFRoot = fmt.Sprintf("0x%x", request.PQData[40:])
			}
		}

		// Set transaction information
		if transaction := registration.Transaction; transaction != nil {
			requestInfo.TransactionHash = fmt.Sprintf("0x%x", transaction.TxHash)
			requestInfo.TransactionDetails = &APIPQRegistrationRequestTxDetails{
				BlockNumber:  transaction.BlockNumber,
				BlockHash:    fmt.Sprintf("0x%x", transaction.BlockRoot),
				BlockTime:    int64(transaction.BlockTime),
				TxOrigin:     common.BytesToAddress(transaction.TxSender).Hex(),
				TxTarget:     common.BytesToAddress(transaction.TxTarget).Hex(),
				TxHash:       fmt.Sprintf("0x%x", transaction.TxHash),
				Fee:          transaction.Fee,
				DequeueBlock: transaction.DequeueBlock,
			}
			requestInfo.TxStatus = 1 // confirmed

			if registration.TransactionOrphaned {
				requestInfo.TxStatus = 2 // orphaned
			}
		}

		pqRegistrationRequests = append(pqRegistrationRequests, requestInfo)
	}

	response := APIPQRegistrationRequestsResponse{
		Status: "OK",
		Data: &APIPQRegistrationRequestsData{
			PQRegistrationRequests: pqRegistrationRequests,
			Count:                  uint64(len(pqRegistrationRequests)),
			TotalRequests:          totalRequests,
		},
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		logrus.WithError(err).Error("failed to encode pq registration requests response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
		return
	}
}

// getPQRegistrationResultMessage returns a human-readable message for the PQ registration result
func getPQRegistrationResultMessage(result uint8, builder bool) string {
	owner := "Validator"
	address := "withdrawal address"
	if builder {
		owner = "Builder"
		address = "execution address"
	}

	switch result {
	case dbtypes.PQRegistrationResultUnknown:
		return "Unknown result"
	case dbtypes.PQRegistrationResultRegistered:
		return "Registered"
	case dbtypes.PQRegistrationResultUpdated:
		return "Updated the existing registration"
	case dbtypes.PQRegistrationResultUnchanged:
		return "Repeated the existing registration"
	case dbtypes.PQRegistrationResultAccepted:
		return fmt.Sprintf("Applied (%v checks passed, registration state not loaded to tell new from update)", owner)
	case dbtypes.PQRegistrationResultNotFound:
		return fmt.Sprintf("Error: %v not found", owner)
	case dbtypes.PQRegistrationResultExited:
		return fmt.Sprintf("Error: %v has initiated exit", owner)
	case dbtypes.PQRegistrationResultInvalidCredentials:
		return "Error: Validator has no 0x01/0x02 withdrawal credentials"
	case dbtypes.PQRegistrationResultInvalidSender:
		return fmt.Sprintf("Error: Source address does not match the %v %v", owner, address)
	case dbtypes.PQRegistrationResultDuplicateKey:
		if builder {
			return "Error: PQ data is already registered"
		}
		return "Error: PQ key is already registered by another validator"
	case dbtypes.PQRegistrationResultInvalidTarget:
		return "Error: Consolidation target is not another active validator registered for itself"
	case dbtypes.PQRegistrationResultInvalidSweepThreshold:
		return "Error: Consolidation registration with a sweep threshold"
	default:
		return fmt.Sprintf("Unknown error code: %d", result)
	}
}
