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

const (
	defaultAnalyticsBlocksLimit = 1000
	maxAnalyticsBlocksLimit     = 8192
	maxAnalyticsBlocksSlotSpan  = 8192
)

// APIAnalyticsManifestResponse wraps GET /api/v1/analytics/manifest.
type APIAnalyticsManifestResponse struct {
	Status string                  `json:"status"`
	Data   *analytics.ManifestPage `json:"data"`
}

// APIAnalyticsBlocksV1 returns block-level columnar telemetry across a slot range
// from the Parquet analytics store (merging finalized row groups and the live hot buffer).
// @Summary Get columnar block analytics for a slot range
// @Description Returns per-block execution, EIP-7934 sizing, EIP-7976 floor, EIP-8141 frame/witness, and inner signature precompile metrics from Dora's columnar Parquet store (cold S3/local row groups via HTTP Range plus hot buffer).
// @Tags Analytics
// @Produce json
// @Param min_slot query int false "Minimum slot number (inclusive)"
// @Param max_slot query int false "Maximum slot number (inclusive)"
// @Param limit query int false "Maximum rows to return (default 1000, max 8192)"
// @Success 200 {object} APIAnalyticsBlocksResponse
// @Failure 400 {object} map[string]string "Invalid query parameter"
// @Failure 503 {object} map[string]string "Analytics store not enabled"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/analytics/blocks [get]
// @ID getAnalyticsBlocks
func APIAnalyticsBlocksV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	store := analytics.GetGlobalStore()
	if store == nil {
		http.Error(w, `{"status": "ERROR: analytics parquet store is not enabled"}`, http.StatusServiceUnavailable)
		return
	}

	q := r.URL.Query()
	limit := defaultAnalyticsBlocksLimit
	if q.Has("limit") {
		parsed, err := strconv.Atoi(q.Get("limit"))
		if err != nil || parsed <= 0 {
			http.Error(w, `{"status": "ERROR: invalid limit"}`, http.StatusBadRequest)
			return
		}
		if parsed > maxAnalyticsBlocksLimit {
			parsed = maxAnalyticsBlocksLimit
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

	// Default range when omitted:
	// - Neither min_slot nor max_slot: latest available window of `limit` slots.
	// - Only min_slot: forward page [min_slot, min(min_slot+limit-1, latestSlot)] (empty 200 if min_slot > latestSlot).
	// - Only max_slot: trailing window of `limit` slots ending at max_slot.
	if hasMin && !hasMax {
		latest := store.LatestSlot()
		if minSlot > latest {
			resp := APIAnalyticsBlocksResponse{
				Status: "OK",
				Data: &APIAnalyticsBlocksData{
					Blocks:    []analytics.BlockMetricsRow{},
					Count:     0,
					MinSlot:   minSlot,
					MaxSlot:   minSlot,
					ChunkSize: store.ChunkSize(),
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		maxSlot = minSlot + uint64(limit-1)
		if maxSlot > latest {
			maxSlot = latest
		}
	} else {
		if !hasMax {
			maxSlot = store.LatestSlot()
		}
		if !hasMin {
			if maxSlot >= uint64(limit-1) {
				minSlot = maxSlot - uint64(limit-1)
			} else {
				minSlot = 0
			}
		}
	}
	if maxSlot < minSlot {
		http.Error(w, `{"status": "ERROR: max_slot must be >= min_slot"}`, http.StatusBadRequest)
		return
	}
	if maxSlot-minSlot > maxAnalyticsBlocksSlotSpan {
		http.Error(w, `{"status": "ERROR: slot range exceeds maximum span"}`, http.StatusBadRequest)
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

// APIAnalyticsManifestV1 returns a paginated view of published immutable Parquet files
// and live hot-buffer state so external tools (DuckDB, ClickHouse, Polars, scripts) can
// discover S3 Parquet paths or read block_metrics/manifest.json directly.
// @Summary Get columnar Parquet analytics manifest
// @Description Lists published immutable Parquet data files (paginated by slot range), row counts, byte sizes, and hot-buffer summary.
// @Tags Analytics
// @Produce json
// @Param min_slot query int false "Filter files overlapping slots >= min_slot"
// @Param max_slot query int false "Filter files overlapping slots <= max_slot"
// @Param cursor query string false "Pagination cursor from previous response's next_cursor"
// @Param limit query int false "Maximum files to return per page (default 200, max 2000)"
// @Success 200 {object} APIAnalyticsManifestResponse
// @Failure 400 {object} map[string]string "Invalid query parameter"
// @Failure 503 {object} map[string]string "Analytics store not enabled"
// @Failure 500 {object} map[string]string "Internal server error"
// @Router /v1/analytics/manifest [get]
// @ID getAnalyticsManifest
func APIAnalyticsManifestV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	store := analytics.GetGlobalStore()
	if store == nil {
		http.Error(w, `{"status": "ERROR: analytics parquet store is not enabled"}`, http.StatusServiceUnavailable)
		return
	}

	q := r.URL.Query()
	limit := analytics.DefaultManifestPageLimit
	if q.Has("limit") {
		parsed, err := strconv.Atoi(q.Get("limit"))
		if err != nil || parsed <= 0 {
			http.Error(w, `{"status": "ERROR: invalid limit"}`, http.StatusBadRequest)
			return
		}
		if parsed > analytics.MaxManifestPageLimit {
			parsed = analytics.MaxManifestPageLimit
		}
		limit = parsed
	}

	var minSlotPtr, maxSlotPtr *uint64
	if q.Has("min_slot") {
		v, err := strconv.ParseUint(q.Get("min_slot"), 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid min_slot"}`, http.StatusBadRequest)
			return
		}
		minSlotPtr = &v
	}
	if q.Has("max_slot") {
		v, err := strconv.ParseUint(q.Get("max_slot"), 10, 64)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid max_slot"}`, http.StatusBadRequest)
			return
		}
		maxSlotPtr = &v
	}
	if minSlotPtr != nil && maxSlotPtr != nil && *maxSlotPtr < *minSlotPtr {
		http.Error(w, `{"status": "ERROR: max_slot must be >= min_slot"}`, http.StatusBadRequest)
		return
	}

	var cursorPtr *analytics.ManifestCursor
	if rawCursor := q.Get("cursor"); rawCursor != "" {
		parsed, err := analytics.ParseManifestCursor(rawCursor)
		if err != nil {
			http.Error(w, `{"status": "ERROR: invalid cursor"}`, http.StatusBadRequest)
			return
		}
		cursorPtr = &parsed
	}

	page := store.ManifestPage(minSlotPtr, maxSlotPtr, cursorPtr, limit)
	resp := APIAnalyticsManifestResponse{
		Status: "OK",
		Data:   &page,
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		logrus.WithError(err).Error("failed to encode analytics manifest response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
	}
}
