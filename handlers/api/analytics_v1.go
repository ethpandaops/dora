package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/ethpandaops/dora/analytics"
	"github.com/ethpandaops/dora/utils"
	"github.com/sirupsen/logrus"
)

// APISlotPQData contains EIP-7934 block sizing headroom, EIP-7976 calldata floor,
// EIP-8141 frame/witness, frame signature scheme, and inner signature precompile
// telemetry derived from the columnar Parquet analytics store (hot buffer or
// LRU-cached finalized Parquet chunks; zero per-slot S3 block/exec_data reads).
type APISlotPQData struct {
	TxCount                  uint64   `json:"tx_count"`
	TotalTxReceiptGas        uint64   `json:"total_tx_receipt_gas"`
	FrameTxCount             uint64   `json:"frame_tx_count"`
	RLPBlockBytes            uint64   `json:"rlp_block_bytes"`
	TxBytes                  uint64   `json:"tx_bytes,omitempty"`
	FrameDataBytes           uint64   `json:"frame_data_bytes"`
	WitnessBytes             uint64   `json:"witness_bytes"`
	FrameWitnessTotalBytes   uint64   `json:"frame_witness_total_bytes"`
	EIP7934Margin2MiBBytes   int64    `json:"eip7934_margin_2mib_bytes"`
	EIP7934Headroom2MiBBytes *int64   `json:"eip7934_headroom_2mib_bytes,omitempty"`
	EIP7934Util2MiBPct       *float64 `json:"eip7934_utilization_2mib_pct,omitempty"`
	EIP7934Cap8MiBBytes      int64    `json:"eip7934_cap_8mib_bytes"`
	EIP7934Headroom8MiBBytes *int64   `json:"eip7934_headroom_8mib_bytes,omitempty"`
	EIP7934Util8MiBPct       *float64 `json:"eip7934_utilization_8mib_pct,omitempty"`
	FloorBoundTxCount        uint64   `json:"floor_bound_tx_count"`
	FloorBoundTxPct          float64  `json:"floor_bound_tx_pct"`
	FloorBoundGas            uint64   `json:"floor_bound_gas"`
	FrameFloorWasteGas       uint64   `json:"frame_floor_waste_gas"`
	FloorBoundGasPct         float64  `json:"floor_bound_gas_pct"`
	FrameSigSecp256k1Count   uint64   `json:"frame_sig_secp256k1_count"`
	FrameSigP256Count        uint64   `json:"frame_sig_p256_count"`
	FrameSigArbitraryCount   uint64   `json:"frame_sig_arbitrary_count"`
	InnerEcRecoverCalls      uint64   `json:"inner_ecrecover_calls"`
	InnerEcRecoverTxs        uint64   `json:"inner_ecrecover_txs"`
	InnerP256VerifyCalls     uint64   `json:"inner_p256verify_calls"`
	InnerP256VerifyTxs       uint64   `json:"inner_p256verify_txs"`
	TracesAvailable          bool     `json:"traces_available"`
}

func buildAPISlotPQData(row *analytics.BlockMetricsRow) *APISlotPQData {
	if row == nil {
		return nil
	}

	data := &APISlotPQData{
		TxCount:                uint64(row.TxCount),
		TotalTxReceiptGas:      row.TotalTxReceiptGas,
		FrameTxCount:           uint64(row.FrameTxCount),
		RLPBlockBytes:          row.RLPBlockBytes,
		TxBytes:                row.TxBytes,
		FrameDataBytes:         row.FrameDataBytes,
		WitnessBytes:           row.WitnessBytes,
		FrameWitnessTotalBytes: row.FrameDataBytes + row.WitnessBytes,
		EIP7934Margin2MiBBytes: utils.EIP7934SafetyMargin2MiB,
		EIP7934Cap8MiBBytes:    utils.EIP7934MaxBlockSize8MiB,
		FloorBoundTxCount:      uint64(row.FloorBoundTxCount),
		FloorBoundGas:          row.FloorBoundGas,
		FrameFloorWasteGas:     row.FrameFloorWasteGas,
		FrameSigSecp256k1Count: uint64(row.FrameSigSecp256k1),
		FrameSigP256Count:      uint64(row.FrameSigP256),
		FrameSigArbitraryCount: uint64(row.FrameSigArbitrary),
		InnerEcRecoverCalls:    uint64(row.InnerEcRecoverCalls),
		InnerEcRecoverTxs:      uint64(row.InnerEcRecoverTxs),
		InnerP256VerifyCalls:   uint64(row.InnerP256VerifyCalls),
		InnerP256VerifyTxs:     uint64(row.InnerP256VerifyTxs),
		TracesAvailable:        row.TracesAvailable,
	}

	// Only report EIP-7934 headroom/utilization when exact len(rlp(block)) was measured.
	if row.RLPBlockBytes > 0 {
		h2 := utils.EIP7934SafetyMargin2MiB - int64(row.RLPBlockBytes)
		u2 := float64(row.RLPBlockBytes) / float64(utils.EIP7934SafetyMargin2MiB) * 100.0
		h8 := utils.EIP7934MaxBlockSize8MiB - int64(row.RLPBlockBytes)
		u8 := float64(row.RLPBlockBytes) / float64(utils.EIP7934MaxBlockSize8MiB) * 100.0
		data.EIP7934Headroom2MiBBytes = &h2
		data.EIP7934Util2MiBPct = &u2
		data.EIP7934Headroom8MiBBytes = &h8
		data.EIP7934Util8MiBPct = &u8
	}

	if data.TxCount > 0 {
		data.FloorBoundTxPct = float64(data.FloorBoundTxCount) / float64(data.TxCount) * 100.0
	}
	if data.TotalTxReceiptGas > 0 {
		data.FloorBoundGasPct = float64(data.FloorBoundGas) / float64(data.TotalTxReceiptGas) * 100.0
	}

	return data
}

// APIAnalyticsBlocksResponse wraps GET /api/v1/analytics/blocks.
type APIAnalyticsBlocksResponse struct {
	Status string                  `json:"status"`
	Data   *APIAnalyticsBlocksData `json:"data"`
}

// APIAnalyticsBlocksData holds a range of columnar block metrics rows.
type APIAnalyticsBlocksData struct {
	Blocks    []analytics.BlockMetricsRow `json:"blocks"`
	Count     int                         `json:"count"`
	MinSlot   uint64                      `json:"min_slot"`
	MaxSlot   uint64                      `json:"max_slot"`
	ChunkSize uint64                      `json:"chunk_size"`
}

// APIAnalyticsManifestResponse wraps GET /api/v1/analytics/manifest.
type APIAnalyticsManifestResponse struct {
	Status string              `json:"status"`
	Data   *analytics.Manifest `json:"data"`
}

// APIAnalyticsBlocksV1 returns block-level columnar telemetry across a slot range
// from the Parquet analytics store (merging finalized chunks and the live hot buffer).
// @Summary Get columnar block analytics for a slot range
// @Description Returns per-block execution, EIP-7934 sizing, EIP-7976 floor, EIP-8141 frame/witness, and inner signature precompile metrics from Dora's columnar Parquet store (cold S3/local chunks plus hot buffer).
// @Tags Analytics
// @Produce json
// @Param min_slot query int false "Minimum slot number (inclusive)"
// @Param max_slot query int false "Maximum slot number (inclusive)"
// @Param limit query int false "Maximum rows to return (default 1000, max 10000)"
// @Success 200 {object} APIAnalyticsBlocksResponse
// @Failure 400 {object} map[string]string "Invalid query parameter"
// @Failure 503 {object} map[string]string "Analytics store not enabled"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/analytics/blocks [get]
// @ID getAnalyticsBlocks
func APIAnalyticsBlocksV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	store := analytics.GlobalStore
	if store == nil {
		http.Error(w, `{"status": "ERROR: analytics parquet store is not enabled"}`, http.StatusServiceUnavailable)
		return
	}

	q := r.URL.Query()
	limit := 1000
	if q.Has("limit") {
		parsed, err := strconv.Atoi(q.Get("limit"))
		if err != nil || parsed <= 0 {
			http.Error(w, `{"status": "ERROR: invalid limit"}`, http.StatusBadRequest)
			return
		}
		if parsed > 10000 {
			parsed = 10000
		}
		limit = parsed
	}

	var minSlot, maxSlot uint64
	hasMin := q.Has("min_slot")
	hasMax := q.Has("max_slot")
	if hasMin {
		v, err := strconv.ParseUint(q.Get("min_slot"), 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid min_slot"}`, http.StatusBadRequest)
			return
		}
		minSlot = v
	}
	if hasMax {
		v, err := strconv.ParseUint(q.Get("max_slot"), 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid max_slot"}`, http.StatusBadRequest)
			return
		}
		maxSlot = v
	}

	// Default range when omitted: latest available window of `limit` slots.
	if !hasMax {
		manifest := store.Manifest()
		if manifest.HotMaxSlot > 0 {
			maxSlot = manifest.HotMaxSlot
		} else if len(manifest.Chunks) > 0 {
			maxSlot = manifest.Chunks[len(manifest.Chunks)-1].EndSlot
		}
	}
	if !hasMin {
		if maxSlot >= uint64(limit-1) {
			minSlot = maxSlot - uint64(limit-1)
		} else {
			minSlot = 0
		}
	}
	if maxSlot < minSlot {
		http.Error(w, `{"status": "ERROR: max_slot must be >= min_slot"}`, http.StatusBadRequest)
		return
	}
	// Guard against unbounded scans across millions of slots.
	const maxSlotSpan = 100_000
	if maxSlot-minSlot > maxSlotSpan {
		http.Error(w, `{"status": "ERROR: slot range exceeds maximum span of 100000 slots"}`, http.StatusBadRequest)
		return
	}

	rows, err := store.QueryBlockMetricsRange(r.Context(), minSlot, maxSlot, limit)
	if err != nil {
		logrus.WithError(err).Error("failed to query analytics block metrics")
		http.Error(w, `{"status": "ERROR: failed to query analytics blocks"}`, http.StatusInternalServerError)
		return
	}

	resp := APIAnalyticsBlocksResponse{
		Status: "OK",
		Data: &APIAnalyticsBlocksData{
			Blocks:    rows,
			Count:     len(rows),
			MinSlot:   minSlot,
			MaxSlot:   maxSlot,
			ChunkSize: store.ChunkSize(),
		},
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		logrus.WithError(err).Error("failed to encode analytics blocks response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
	}
}

// APIAnalyticsManifestV1 returns the manifest of published Parquet chunks and live hot-buffer state
// so external tools (DuckDB, ClickHouse, Polars, scripts) can discover S3 Parquet paths directly.
// @Summary Get columnar Parquet analytics manifest
// @Description Lists published Parquet chunk object keys, slot ranges, row counts, byte sizes, and hot-buffer summary.
// @Tags Analytics
// @Produce json
// @Success 200 {object} APIAnalyticsManifestResponse
// @Failure 503 {object} map[string]string "Analytics store not enabled"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/analytics/manifest [get]
// @ID getAnalyticsManifest
func APIAnalyticsManifestV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	store := analytics.GlobalStore
	if store == nil {
		http.Error(w, `{"status": "ERROR: analytics parquet store is not enabled"}`, http.StatusServiceUnavailable)
		return
	}

	manifest := store.Manifest()
	resp := APIAnalyticsManifestResponse{
		Status: "OK",
		Data:   &manifest,
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		logrus.WithError(err).Error("failed to encode analytics manifest response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
	}
}
