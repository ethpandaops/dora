package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethpandaops/dora/analytics"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"
)

// APISlotExecMetrics groups optional execution-layer block analytics derived from Dora's
// columnar Parquet store (hot buffer or HTTP Range-read Parquet row groups; zero per-slot
// S3 block/exec_data reads). Fork- and trace-specific sub-objects are omitted when absent.
type APISlotExecMetrics struct {
	BlockSize   *APISlotBlockSizeMetrics  `json:"block_size,omitempty"`
	Gas         *APISlotGasMetrics        `json:"gas,omitempty"`
	FrameTxs    *APISlotFrameTxMetrics    `json:"frame_txs,omitempty"`
	Precompiles *APISlotPrecompileMetrics `json:"precompiles,omitempty"`
}

// APISlotBlockSizeMetrics reports encoded execution block and transaction payload sizes.
type APISlotBlockSizeMetrics struct {
	RLPBytes uint64 `json:"rlp_bytes,omitempty"`
	TxBytes  uint64 `json:"tx_bytes,omitempty"`
}

// APISlotGasMetrics reports execution receipt gas and calldata-floor gas usage.
type APISlotGasMetrics struct {
	TotalTxReceiptGas    uint64 `json:"total_tx_receipt_gas"`
	CalldataFloorTxCount uint64 `json:"calldata_floor_tx_count"`
	CalldataFloorGas     uint64 `json:"calldata_floor_gas"`
}

// APISlotFrameTxMetrics reports EIP-8141 frame transaction counts, payload sizes, and
// frame signature scheme breakdown (omitted on blocks without frame transactions).
type APISlotFrameTxMetrics struct {
	Count         uint64 `json:"count"`
	DataBytes     uint64 `json:"data_bytes"`
	WitnessBytes  uint64 `json:"witness_bytes"`
	FloorWasteGas uint64 `json:"floor_waste_gas"`
	SigSecp256k1  uint64 `json:"sig_secp256k1"`
	SigP256       uint64 `json:"sig_p256"`
	SigArbitrary  uint64 `json:"sig_arbitrary"`
}

// APISlotPrecompileMetrics reports inner signature precompile call counts extracted from
// execution traces (omitted when execution traces were not available for the block).
type APISlotPrecompileMetrics struct {
	EcRecoverCalls  uint64 `json:"ecrecover_calls"`
	EcRecoverTxs    uint64 `json:"ecrecover_txs"`
	P256VerifyCalls uint64 `json:"p256verify_calls"`
	P256VerifyTxs   uint64 `json:"p256verify_txs"`
}

func buildAPISlotExecMetrics(row *analytics.BlockMetricsRow) *APISlotExecMetrics {
	if row == nil {
		return nil
	}

	m := &APISlotExecMetrics{}
	if row.RLPBlockBytes > 0 || row.TxBytes > 0 {
		m.BlockSize = &APISlotBlockSizeMetrics{
			RLPBytes: row.RLPBlockBytes,
			TxBytes:  row.TxBytes,
		}
	}
	if row.TotalTxReceiptGas > 0 || row.FloorBoundTxCount > 0 || row.FloorBoundGas > 0 {
		m.Gas = &APISlotGasMetrics{
			TotalTxReceiptGas:    row.TotalTxReceiptGas,
			CalldataFloorTxCount: uint64(row.FloorBoundTxCount),
			CalldataFloorGas:     row.FloorBoundGas,
		}
	}
	if row.FrameTxCount > 0 {
		m.FrameTxs = &APISlotFrameTxMetrics{
			Count:         uint64(row.FrameTxCount),
			DataBytes:     row.FrameDataBytes,
			WitnessBytes:  row.WitnessBytes,
			FloorWasteGas: row.FrameFloorWasteGas,
			SigSecp256k1:  uint64(row.FrameSigSecp256k1),
			SigP256:       uint64(row.FrameSigP256),
			SigArbitrary:  uint64(row.FrameSigArbitrary),
		}
	}
	if row.TracesAvailable {
		m.Precompiles = &APISlotPrecompileMetrics{
			EcRecoverCalls:  uint64(row.InnerEcRecoverCalls),
			EcRecoverTxs:    uint64(row.InnerEcRecoverTxs),
			P256VerifyCalls: uint64(row.InnerP256VerifyCalls),
			P256VerifyTxs:   uint64(row.InnerP256VerifyTxs),
		}
	}

	if m.BlockSize == nil && m.Gas == nil && m.FrameTxs == nil && m.Precompiles == nil {
		return nil
	}
	return m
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

var (
	validAnalyticsFileIDRe   = regexp.MustCompile(`^l[01]_[0-9]+_[0-9]+_[0-9a-f]+$`)
	analyticsFullDownloadSem = make(chan struct{}, 8)
)

const (
	analyticsFileStreamWriteTimeout = 2 * time.Minute
	maxSmallAnalyticsRangeBytes     = 4 * 1024 * 1024
)

// objectStoreReadSeeker adapts ObjectStore.OpenRange into a concurrency-safe io.ReadSeeker
// for Go's stdlib http.ServeContent (which can spawn a background writer goroutine on
// multi-range requests) with zero full-file heap buffering.
type objectStoreReadSeeker struct {
	mu           sync.Mutex
	closed       bool
	ctx          context.Context
	store        *analytics.Store
	objectKey    string
	size         int64
	pos          int64
	rangeEndHint int64

	rc       io.ReadCloser
	rcPos    int64
	rcEndPos int64
}

func (rs *objectStoreReadSeeker) Close() error {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.closed = true
	if rs.rc != nil {
		err := rs.rc.Close()
		rs.rc = nil
		return err
	}
	return nil
}

func (rs *objectStoreReadSeeker) Seek(offset int64, whence int) (int64, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.closed {
		return 0, io.ErrClosedPipe
	}
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = rs.pos + offset
	case io.SeekEnd:
		target = rs.size + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if target < 0 {
		return 0, errors.New("negative seek offset")
	}
	if rs.rc != nil && target != rs.rcPos {
		_ = rs.rc.Close()
		rs.rc = nil
	}
	rs.pos = target
	return rs.pos, nil
}

func (rs *objectStoreReadSeeker) Read(p []byte) (int, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.closed {
		return 0, io.ErrClosedPipe
	}
	for {
		if rs.pos >= rs.size {
			return 0, io.EOF
		}
		if rs.rc == nil || rs.pos != rs.rcPos || rs.pos >= rs.rcEndPos {
			if rs.rc != nil {
				_ = rs.rc.Close()
				rs.rc = nil
			}
			end := rs.size
			if rs.rangeEndHint > rs.pos && rs.rangeEndHint < end {
				end = rs.rangeEndHint
			}
			rc, err := rs.store.OpenBlockMetricsFileRange(rs.ctx, rs.objectKey, rs.pos, end-rs.pos)
			if err != nil {
				return 0, err
			}
			if rs.closed {
				_ = rc.Close()
				return 0, io.ErrClosedPipe
			}
			rs.rc = rc
			rs.rcPos = rs.pos
			rs.rcEndPos = end
		}
		n, err := rs.rc.Read(p)
		rs.pos += int64(n)
		rs.rcPos += int64(n)
		// If we hit EOF at the hint boundary before actual EOF (e.g. Range+If-Range mismatch
		// fell back to 200 OK full-file delivery), clear the hint and continue seamlessly.
		if err == io.EOF && rs.pos < rs.size && rs.pos == rs.rcEndPos {
			_ = rs.rc.Close()
			rs.rc = nil
			rs.rangeEndHint = 0
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

// parseSingleRangeSpan extracts (spanBytes, exclusiveEndHint, isSmallBoundedRange)
// for a single RFC 7233 byte range header. Returns (0, 0, false) for un-ranged,
// multi-range, open-ended, If-Range-qualified, or malformed headers.
func parseSingleRangeSpan(rangeHdr, ifRangeHdr string, size int64) (span int64, endHint int64, smallBounded bool) {
	if size <= 0 || ifRangeHdr != "" || !strings.HasPrefix(rangeHdr, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(rangeHdr, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, false
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])
	if startStr == "" {
		suffix, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		if suffix > size {
			suffix = size
		}
		return suffix, size, suffix <= maxSmallAnalyticsRangeBytes
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	if endStr == "" {
		span = size - start
		return span, size, span <= maxSmallAnalyticsRangeBytes
	}
	end, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	span = end - start + 1
	return span, end + 1, span <= maxSmallAnalyticsRangeBytes
}

// APIAnalyticsFileV1 streams one immutable Parquet data file (or an RFC 7233 byte range
// of it) from the configured ObjectStore (local FS or S3) so browser DuckDB-WASM and
// external DuckDB/ClickHouse clients can run HTTP Range queries directly against Dora
// without exposing S3 credentials or requiring an S3 server on local/Kurtosis setups.
// @Summary Stream or HTTP-Range-read a published Parquet analytics file
// @Description Serves an immutable Parquet file from Dora's manifest allowlist (including files inside the GC grace window) with full RFC 7233 Range and HEAD support.
// @Tags Analytics
// @Produce application/vnd.apache.parquet
// @Param fileID path string true "Immutable file ID from /api/v1/analytics/manifest"
// @Success 200 {file} binary
// @Success 206 {file} binary
// @Failure 400 {object} map[string]string "Invalid file ID"
// @Failure 404 {object} map[string]string "File not found"
// @Failure 416 {object} map[string]string "Requested range not satisfiable"
// @Failure 503 {object} map[string]string "Analytics store not enabled or busy"
// @Router /v1/analytics/files/{fileID}.parquet [get]
// @ID getAnalyticsFile
func APIAnalyticsFileV1(w http.ResponseWriter, r *http.Request) {
	store := analytics.GetGlobalStore()
	if store == nil {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"status": "ERROR: analytics parquet store is not enabled"}`, http.StatusServiceUnavailable)
		return
	}

	fileID := strings.TrimSuffix(mux.Vars(r)["fileID"], ".parquet")
	if !validAnalyticsFileIDRe.MatchString(fileID) {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"status": "ERROR: invalid analytics file id"}`, http.StatusBadRequest)
		return
	}

	meta, ok := store.LookupBlockMetricsFile(fileID)
	if !ok || meta.SizeBytes <= 0 {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"status": "ERROR: analytics file not found"}`, http.StatusNotFound)
		return
	}

	_, endHint, isSmallRange := parseSingleRangeSpan(r.Header.Get("Range"), r.Header.Get("If-Range"), meta.SizeBytes)

	// Bound concurrent large/full-file/multi-range downloads so S3 egress cannot be saturated.
	if r.Method == http.MethodGet && !isSmallRange {
		select {
		case analyticsFullDownloadSem <- struct{}{}:
			defer func() { <-analyticsFullDownloadSem }()
		default:
			w.Header().Set("Content-Type", "application/json")
			http.Error(w, `{"status": "ERROR: too many concurrent full analytics file downloads; use bounded HTTP Range requests"}`, http.StatusServiceUnavailable)
			return
		}
	}

	// Best-effort write deadline extension when the underlying ResponseWriter supports it.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(analyticsFileStreamWriteTimeout))

	w.Header().Set("Content-Type", "application/vnd.apache.parquet")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable, no-transform")
	w.Header().Set("ETag", `"`+meta.FileID+`"`)
	w.Header().Set("Accept-Ranges", "bytes")

	rs := &objectStoreReadSeeker{
		ctx:          r.Context(),
		store:        store,
		objectKey:    meta.ObjectKey,
		size:         meta.SizeBytes,
		rangeEndHint: endHint,
	}
	defer rs.Close()

	modTime := meta.CreatedAt
	if modTime.IsZero() {
		modTime = time.Unix(1, 0).UTC()
	}
	http.ServeContent(w, r, meta.FileID+".parquet", modTime, rs)
}
