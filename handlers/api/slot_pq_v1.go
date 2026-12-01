package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ethpandaops/dora/blockdb"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/golang/snappy"
	"github.com/gorilla/mux"
	dynssz "github.com/pk910/dynamic-ssz"
	"github.com/sirupsen/logrus"
)

// APISlotPQResponse represents the response envelope for GET /api/v1/slot/{slotOrHash}/pq.
type APISlotPQResponse struct {
	Status string         `json:"status"`
	Data   *APISlotPQData `json:"data"`
}

// APISlotPQData contains post-quantum, frame transaction, EIP-7934 sizing headroom,
// EIP-7976 calldata floor, protocol frame-signature, and inner signature precompile
// telemetry for a single slot.
//
// EIP-7934 headroom and utilization are computed from RLPBlockBytes (exact len(rlp(block))
// reconstructed via utils.ExecutionBlockFromPayload, matching the slot page and
// utils.MaxRlpBlockSize = 8 MiB), while RLPBodyBytes reports summed raw transaction bytes.
type APISlotPQData struct {
	Slot                     uint64  `json:"slot"`
	BlockRoot                string  `json:"block_root"`
	ExecBlockNumber          uint64  `json:"exec_block_number"`
	ExecGasUsed              uint64  `json:"exec_gas_used"`
	TotalTxReceiptGas        uint64  `json:"total_tx_receipt_gas"`
	TxCount                  uint64  `json:"tx_count"`
	FrameTxCount             uint64  `json:"frame_tx_count"`
	DecodeErrorCount         uint64  `json:"decode_error_count,omitempty"`
	RLPBlockBytes            uint64  `json:"rlp_block_bytes"`
	RLPBodyBytes             uint64  `json:"rlp_body_bytes"`
	FrameDataBytes           uint64  `json:"frame_data_bytes"`
	WitnessBytes             uint64  `json:"witness_bytes"`
	FrameWitnessTotalBytes   uint64  `json:"frame_witness_total_bytes"`
	EIP7934Margin2MiBBytes   int64   `json:"eip7934_margin_2mib_bytes"`
	EIP7934Headroom2MiBBytes int64   `json:"eip7934_headroom_2mib_bytes"`
	EIP7934Util2MiBPct       float64 `json:"eip7934_utilization_2mib_pct"`
	EIP7934Cap8MiBBytes      int64   `json:"eip7934_cap_8mib_bytes"`
	EIP7934Headroom8MiBBytes int64   `json:"eip7934_headroom_8mib_bytes"`
	EIP7934Util8MiBPct       float64 `json:"eip7934_utilization_8mib_pct"`
	FloorBoundTxCount        uint64  `json:"floor_bound_tx_count"`
	FloorBoundTxPct          float64 `json:"floor_bound_tx_pct"`
	FloorBoundGas            uint64  `json:"floor_bound_gas"`
	FloorWasteGas            uint64  `json:"floor_waste_gas"`
	FloorBoundGasPct         float64 `json:"floor_bound_gas_pct"`
	FrameSigSecp256k1Count   uint64  `json:"frame_sig_secp256k1_count"`
	FrameSigP256Count        uint64  `json:"frame_sig_p256_count"`
	FrameSigArbitraryCount   uint64  `json:"frame_sig_arbitrary_count"`
	InnerEcRecoverCalls      uint64  `json:"inner_ecrecover_calls"`
	InnerEcRecoverTxs        uint64  `json:"inner_ecrecover_txs"`
	InnerP256VerifyCalls     uint64  `json:"inner_p256verify_calls"`
	InnerP256VerifyTxs       uint64  `json:"inner_p256verify_txs"`
	TracesAvailable          bool    `json:"traces_available"`
}

// APISlotPQV1 returns post-quantum, frame/witness sizing, EIP-7934 headroom,
// EIP-7976 floor-bound, protocol frame-signature, and inner signature precompile telemetry.
// @Summary Get PQ and frame telemetry for a slot
// @Description Returns exact EIP-7934 RLP block bytes, summed transaction RLP body bytes, frame/witness bytes, 2 MiB safety-margin and 8 MiB EIP-7934 headroom, floor-bound tx/gas percentages, frame signature scheme counts, and inner (depth > 0) ecrecover/P256VERIFY counts for a slot.
// @Tags Slot
// @Produce json
// @Param slotOrHash path string true "Slot number or block root (0x-prefixed hex)"
// @Success 200 {object} APISlotPQResponse
// @Failure 400 {object} map[string]string "Invalid slot number or root format"
// @Failure 404 {object} map[string]string "Slot or execution payload not found"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/slot/{slotOrHash}/pq [get]
// @ID getSlotPQ
func APISlotPQV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	dbSlot := resolveSlotOrHash(r.Context(), w, mux.Vars(r)["slotOrHash"])
	if dbSlot == nil {
		return
	}

	var resolvedRoot phase0.Root
	copy(resolvedRoot[:], dbSlot.Root)
	resolvedSlot := dbSlot.Slot

	var execBlockNum uint64
	if dbSlot.EthBlockNumber != nil {
		execBlockNum = *dbSlot.EthBlockNumber
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	blockData, err := services.GlobalBeaconService.GetSlotDetailsByBlockroot(ctx, resolvedRoot)
	if err != nil {
		logrus.WithError(err).Error("failed to load slot details for pq telemetry")
		http.Error(w, `{"status": "ERROR: failed to load slot details"}`, http.StatusInternalServerError)
		return
	}

	execTxs, payloadGasUsed, payloadBlockNum, rlpBlockBytes, hasPayload := extractSlotPayload(blockData)
	if !hasPayload {
		http.Error(w, `{"status": "ERROR: execution payload not available for slot"}`, http.StatusNotFound)
		return
	}

	rawTxs := make([][]byte, len(execTxs))
	for i, tx := range execTxs {
		rawTxs[i] = tx
	}

	execGasUsed := dbSlot.EthGasUsed
	if payloadGasUsed > 0 {
		execGasUsed = payloadGasUsed
	}
	if execBlockNum == 0 && payloadBlockNum > 0 {
		execBlockNum = payloadBlockNum
	}

	receipts, frameReceipts, precompileCounts, tracesAvailable := loadSlotBlockdbTelemetry(ctx, resolvedSlot, resolvedRoot[:])
	data := BuildSlotPQData(resolvedSlot, resolvedRoot[:], execBlockNum, execGasUsed, rlpBlockBytes, rawTxs, receipts, frameReceipts, precompileCounts, tracesAvailable)

	resp := APISlotPQResponse{
		Status: "OK",
		Data:   data,
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		logrus.WithError(err).Error("failed to encode slot pq response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
	}
}

// BuildSlotPQData computes slot-level PQ telemetry from raw RLP transactions,
// optional exact EIP-7934 RLP block size (rlpBlockBytes; falls back to summed tx
// RLP bytes when zero), receipt metadata, and inner precompile counts.
func BuildSlotPQData(
	slot uint64,
	blockRoot []byte,
	execBlockNumber uint64,
	execGasUsed uint64,
	rlpBlockBytes uint64,
	rawTxs [][]byte,
	receipts map[[32]byte]*bdbtypes.ReceiptMetaData,
	frameReceipts map[[32]byte]*bdbtypes.FrameReceiptData,
	precompileCounts map[[32]byte]utils.TxPrecompileCounts,
	tracesAvailable bool,
) *APISlotPQData {
	data := &APISlotPQData{
		Slot:                   slot,
		BlockRoot:              fmt.Sprintf("0x%x", blockRoot),
		ExecBlockNumber:        execBlockNumber,
		ExecGasUsed:            execGasUsed,
		TxCount:                uint64(len(rawTxs)),
		RLPBlockBytes:          rlpBlockBytes,
		EIP7934Margin2MiBBytes: utils.EIP7934SafetyMargin2MiB,
		EIP7934Cap8MiBBytes:    utils.EIP7934MaxBlockSize8MiB,
		TracesAvailable:        tracesAvailable,
	}

	var sumReceiptGas uint64

	for _, raw := range rawTxs {
		data.RLPBodyBytes += uint64(len(raw))

		ethTx, err := txtypes.DecodeTx(raw)
		if err != nil {
			data.DecodeErrorCount++
			continue
		}

		txHash := ethTx.Hash()
		var receiptGas uint64
		if receipts != nil {
			if rm, ok := receipts[txHash]; ok && rm != nil {
				receiptGas = rm.GasUsed
			}
		}
		sumReceiptGas += receiptGas

		var floorBound bool
		var floorWaste uint64
		var txFloorBilled uint64

		if ethTx.Type() == txtypes.FrameTxType {
			data.FrameTxCount++
			if frameTx, ok := ethTx.Inner().(*txtypes.FrameTx); ok && frameTx != nil {
				_, frameBytes, witnessBytes := utils.ExtractFrameTxDataChunks(frameTx)
				data.FrameDataBytes += frameBytes
				data.WitnessBytes += witnessBytes

				for _, sig := range frameTx.Signatures {
					if sig == nil {
						continue
					}
					switch sig.Scheme {
					case txtypes.SigSchemeSecp256k1:
						data.FrameSigSecp256k1Count++
					case txtypes.SigSchemeP256:
						data.FrameSigP256Count++
					case txtypes.SigSchemeArbitrary:
						data.FrameSigArbitraryCount++
					}
				}

				breakdown := utils.ComputeFrameTxCalldataCosts(frameTx)
				var hasFrameReceipt bool
				var sumExec, sumState uint64
				if frameReceipts != nil {
					if fr, ok := frameReceipts[txHash]; ok && fr != nil {
						hasFrameReceipt = true
						for _, fe := range fr.Frames {
							sumExec += fe.ExecGasUsed
							sumState += fe.StateGasUsed
						}
					}
				}
				floorBound, floorWaste = utils.EvaluateFrameTxFloor(breakdown, hasFrameReceipt, sumExec, sumState, receiptGas)
				txFloorBilled = receiptGas
				if txFloorBilled == 0 {
					txFloorBilled = breakdown.AmsterdamFloor + sumState
				}
			}
		} else {
			if len(ethTx.Data()) > 0 || len(ethTx.AccessList()) > 0 {
				breakdown := utils.ComputeNonFrameEthTxCalldataCosts(ethTx)
				floorBound, floorWaste = utils.EvaluateNonFrameFloor(breakdown, receiptGas)
				txFloorBilled = receiptGas
			}
		}

		if floorBound {
			data.FloorBoundTxCount++
			data.FloorBoundGas += txFloorBilled
			data.FloorWasteGas += floorWaste
		}

		if precompileCounts != nil {
			if pc, ok := precompileCounts[txHash]; ok {
				if pc.EcRecover > 0 {
					data.InnerEcRecoverCalls += pc.EcRecover
					data.InnerEcRecoverTxs++
				}
				if pc.P256Verify > 0 {
					data.InnerP256VerifyCalls += pc.P256Verify
					data.InnerP256VerifyTxs++
				}
			}
		}
	}

	data.TotalTxReceiptGas = sumReceiptGas
	if data.ExecGasUsed == 0 && sumReceiptGas > 0 {
		data.ExecGasUsed = sumReceiptGas
	}

	data.FrameWitnessTotalBytes = data.FrameDataBytes + data.WitnessBytes
	if data.RLPBlockBytes == 0 {
		data.RLPBlockBytes = data.RLPBodyBytes
	}
	data.EIP7934Headroom2MiBBytes = utils.EIP7934SafetyMargin2MiB - int64(data.RLPBlockBytes)
	data.EIP7934Util2MiBPct = float64(data.RLPBlockBytes) / float64(utils.EIP7934SafetyMargin2MiB) * 100.0
	data.EIP7934Headroom8MiBBytes = utils.EIP7934MaxBlockSize8MiB - int64(data.RLPBlockBytes)
	data.EIP7934Util8MiBPct = float64(data.RLPBlockBytes) / float64(utils.EIP7934MaxBlockSize8MiB) * 100.0

	if data.TxCount > 0 {
		data.FloorBoundTxPct = float64(data.FloorBoundTxCount) / float64(data.TxCount) * 100.0
	}

	// Use summed per-tx receipt gas as denominator when available so numerator and
	// denominator are in the same unit (preventing >100% ratios against EIP-8037's
	// header gas_used = max(sum_regular, sum_state)).
	gasDenom := sumReceiptGas
	if gasDenom == 0 {
		gasDenom = data.ExecGasUsed
	}
	if gasDenom > 0 {
		data.FloorBoundGasPct = float64(data.FloorBoundGas) / float64(gasDenom) * 100.0
	}

	return data
}

func extractSlotPayload(blockData *services.CombinedBlockResponse) (txs []bellatrix.Transaction, gasUsed uint64, blockNum uint64, rlpBlockBytes uint64, ok bool) {
	if blockData == nil {
		return nil, 0, 0, 0, false
	}

	var payload *all.ExecutionPayload
	var parentRoot phase0.Root
	var requests *all.ExecutionRequests

	if blockData.Header != nil && blockData.Header.Message != nil {
		parentRoot = blockData.Header.Message.ParentRoot
	}
	if blockData.Block != nil && blockData.Block.Message != nil && blockData.Block.Message.Body != nil {
		requests = blockData.Block.Message.Body.ExecutionRequests
	}

	if blockData.Payload != nil && blockData.Payload.Message != nil && blockData.Payload.Message.Payload != nil {
		payload = blockData.Payload.Message.Payload
		if blockData.Block == nil || blockData.Block.Version >= spec.DataVersionGloas {
			parentRoot = blockData.Payload.Message.ParentBeaconBlockRoot
			requests = blockData.Payload.Message.ExecutionRequests
		}
	} else if blockData.Block != nil && blockData.Block.Message != nil && blockData.Block.Message.Body != nil && blockData.Block.Message.Body.ExecutionPayload != nil {
		payload = blockData.Block.Message.Body.ExecutionPayload
	}

	if payload == nil {
		return nil, 0, 0, 0, false
	}

	if execBlock := utils.ExecutionBlockFromPayload(payload, parentRoot, requests, blockData.BlockAccessList); execBlock != nil {
		rlpBlockBytes = execBlock.Size
	}
	return payload.Transactions, payload.GasUsed, payload.BlockNumber, rlpBlockBytes, true
}

// loadSlotBlockdbTelemetry reads per-tx receipt metadata and streams call-trace
// decoding to count inner (Depth > 0) ecrecover / P256VERIFY calls without retaining
// full 16 KiB call-frame payloads in memory across the block.
func loadSlotBlockdbTelemetry(
	ctx context.Context,
	slot uint64,
	blockRoot []byte,
) (
	receipts map[[32]byte]*bdbtypes.ReceiptMetaData,
	frameReceipts map[[32]byte]*bdbtypes.FrameReceiptData,
	precompileCounts map[[32]byte]utils.TxPrecompileCounts,
	tracesAvailable bool,
) {
	if blockdb.GlobalBlockDb == nil || !blockdb.GlobalBlockDb.SupportsExecData() {
		return nil, nil, nil, false
	}

	rawBlob, err := blockdb.GlobalBlockDb.GetExecData(ctx, slot, blockRoot)
	if err != nil || len(rawBlob) == 0 {
		return nil, nil, nil, false
	}

	obj, err := bdbtypes.ParseExecDataIndex(rawBlob)
	if err != nil || obj == nil {
		return nil, nil, nil, false
	}

	txCount := uint32(len(obj.Transactions))
	receipts = make(map[[32]byte]*bdbtypes.ReceiptMetaData, txCount)
	frameReceipts = make(map[[32]byte]*bdbtypes.FrameReceiptData)
	precompileCounts = make(map[[32]byte]utils.TxPrecompileCounts)

	for i := range obj.Transactions {
		entry := &obj.Transactions[i]

		if entry.SectionsBitmap&bdbtypes.ExecDataSectionReceiptMeta != 0 && entry.ReceiptMetaCompLen > 0 {
			comp, err := bdbtypes.ExtractSectionData(rawBlob, txCount, entry.ReceiptMetaOffset, entry.ReceiptMetaCompLen)
			if err == nil && len(comp) > 0 {
				if uncomp, err := snappy.Decode(nil, comp); err == nil {
					if rm, fr, err := bdbtypes.DecodeReceiptMetaSection(uncomp); err == nil {
						if rm != nil {
							receipts[entry.TxHash] = rm
						}
						if fr != nil {
							frameReceipts[entry.TxHash] = fr
						}
					}
				}
			}
		}

		if entry.SectionsBitmap&bdbtypes.ExecDataSectionCallTrace != 0 && entry.CallTraceCompLen > 0 {
			comp, err := bdbtypes.ExtractSectionData(rawBlob, txCount, entry.CallTraceOffset, entry.CallTraceCompLen)
			if err == nil && len(comp) > 0 {
				if uncomp, err := snappy.Decode(nil, comp); err == nil {
					var frames []bdbtypes.FlatCallFrame
					if err := dynssz.GetGlobalDynSsz().UnmarshalSSZ(&frames, uncomp); err == nil {
						tracesAvailable = true
						counts := utils.CountInnerSigPrecompiles(frames)
						if counts.EcRecover > 0 || counts.P256Verify > 0 {
							precompileCounts[entry.TxHash] = counts
						}
					}
				}
			}
		}
	}

	return receipts, frameReceipts, precompileCounts, tracesAvailable
}
