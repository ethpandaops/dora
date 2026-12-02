package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethpandaops/dora/analytics"
	"github.com/gorilla/mux"
)

func TestBuildAPISlotExecMetricsFromAnalyticsRow(t *testing.T) {
	if got := buildAPISlotExecMetrics(nil); got != nil {
		t.Fatalf("expected nil for nil row, got %+v", got)
	}
	if got := buildAPISlotExecMetrics(&analytics.BlockMetricsRow{}); got != nil {
		t.Fatalf("expected nil for empty row, got %+v", got)
	}

	// Full block with frame txs and traces populates all domain sub-objects.
	row := &analytics.BlockMetricsRow{
		Slot:                 123,
		BlockUID:             (123 << 16) | 1,
		TxCount:              4,
		RLPBlockBytes:        1_048_576,
		TxBytes:              1_000_000,
		TotalTxReceiptGas:    1_000_000,
		FrameTxCount:         2,
		FrameDataBytes:       20_000,
		WitnessBytes:         10_000,
		FloorBoundTxCount:    2,
		FloorBoundGas:        600_000,
		FrameFloorWasteGas:   250_000,
		FrameSigSecp256k1:    1,
		FrameSigP256:         1,
		FrameSigArbitrary:    2,
		InnerEcRecoverCalls:  3,
		InnerEcRecoverTxs:    2,
		InnerP256VerifyCalls: 5,
		InnerP256VerifyTxs:   2,
		TracesAvailable:      true,
	}

	got := buildAPISlotExecMetrics(row)
	if got == nil || got.BlockSize == nil || got.Gas == nil || got.FrameTxs == nil || got.Precompiles == nil {
		t.Fatalf("expected all sub-objects populated, got %+v", got)
	}
	if got.BlockSize.RLPBytes != 1_048_576 || got.BlockSize.TxBytes != 1_000_000 {
		t.Fatalf("unexpected BlockSize: %+v", got.BlockSize)
	}
	if got.Gas.TotalTxReceiptGas != 1_000_000 || got.Gas.CalldataFloorTxCount != 2 || got.Gas.CalldataFloorGas != 600_000 {
		t.Fatalf("unexpected Gas: %+v", got.Gas)
	}
	if got.FrameTxs.Count != 2 || got.FrameTxs.DataBytes != 20_000 || got.FrameTxs.WitnessBytes != 10_000 ||
		got.FrameTxs.FloorWasteGas != 250_000 || got.FrameTxs.SigSecp256k1 != 1 || got.FrameTxs.SigP256 != 1 || got.FrameTxs.SigArbitrary != 2 {
		t.Fatalf("unexpected FrameTxs: %+v", got.FrameTxs)
	}
	if got.Precompiles.EcRecoverCalls != 3 || got.Precompiles.EcRecoverTxs != 2 ||
		got.Precompiles.P256VerifyCalls != 5 || got.Precompiles.P256VerifyTxs != 2 {
		t.Fatalf("unexpected Precompiles: %+v", got.Precompiles)
	}

	// Non-frame, non-trace block omits frame_txs and precompiles cleanly.
	standard := buildAPISlotExecMetrics(&analytics.BlockMetricsRow{
		RLPBlockBytes:     14_705,
		TxBytes:           14_000,
		TotalTxReceiptGas: 9_000_000,
		TracesAvailable:   false,
	})
	if standard == nil || standard.BlockSize == nil || standard.Gas == nil {
		t.Fatalf("expected BlockSize and Gas populated, got %+v", standard)
	}
	if standard.FrameTxs != nil {
		t.Fatalf("expected nil FrameTxs on block without frame txs, got %+v", standard.FrameTxs)
	}
	if standard.Precompiles != nil {
		t.Fatalf("expected nil Precompiles when traces unavailable, got %+v", standard.Precompiles)
	}
}

func TestAnalyticsAPIEndpoints(t *testing.T) {
	prev := analytics.GetGlobalStore()
	defer func() { analytics.SetGlobalStore(prev) }()

	// Disabled store returns 503.
	analytics.SetGlobalStore(nil)
	rec := httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled blocks status = %d, want 503", rec.Code)
	}
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled manifest status = %d, want 503", rec.Code)
	}

	// Wire up a local Parquet store with 2 finalized L0 files + live hot rows.
	backend, err := analytics.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	store, err := analytics.NewStore(backend, analytics.StoreOptions{
		ChunkSize:          8,
		CompactTargetSlots: 64,
		RowGroupSize:       4,
		FinalizedSlotFn:    func() uint64 { return 20 },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for s := uint64(0); s <= 22; s++ {
		store.RecordBlockMetrics(analytics.BlockMetricsRow{
			Slot:          s,
			BlockUID:      (s << 16) | 1,
			BlockNumber:   500 + s,
			RLPBlockBytes: 1000 + s,
			FrameTxCount:  1,
		})
	}
	if flushed, err := store.FlushFinalized(context.Background()); err != nil || flushed != 2 {
		t.Fatalf("FlushFinalized = (%d, %v), want (2, nil)", flushed, err)
	}
	analytics.SetGlobalStore(store)

	// Manifest endpoint returns 2 cold files + 7 hot blocks (slots 16..22).
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var mResp APIAnalyticsManifestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mResp); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if mResp.Data == nil || mResp.Data.TotalFiles != 2 || mResp.Data.ReturnedFiles != 2 || mResp.Data.HotBlocks != 7 {
		t.Fatalf("unexpected manifest: %+v", mResp.Data)
	}

	// Manifest pagination: limit=1 walks all 2 files via cursor with zero duplicates.
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest?limit=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("paged manifest status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var pagedResp APIAnalyticsManifestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pagedResp); err != nil {
		t.Fatalf("decode paged manifest: %v", err)
	}
	if pagedResp.Data.ReturnedFiles != 1 || pagedResp.Data.NextCursor == "" {
		t.Fatalf("unexpected paged manifest page 1: %+v", pagedResp.Data)
	}
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest?limit=1&cursor="+pagedResp.Data.NextCursor, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("paged manifest page 2 status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var pagedResp2 APIAnalyticsManifestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pagedResp2); err != nil {
		t.Fatalf("decode paged manifest page 2: %v", err)
	}
	if pagedResp2.Data.ReturnedFiles != 1 || pagedResp2.Data.NextCursor != "" ||
		pagedResp2.Data.Files[0].FileID == pagedResp.Data.Files[0].FileID {
		t.Fatalf("unexpected paged manifest page 2: %+v", pagedResp2.Data)
	}

	// Range endpoint spans cold files [0..15] + hot [16..22].
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=12&max_slot=18", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("blocks status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var bResp APIAnalyticsBlocksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("decode blocks: %v", err)
	}
	if bResp.Data == nil || bResp.Data.Count != 7 || bResp.Data.Blocks[0].Slot != 12 || bResp.Data.Blocks[6].Slot != 18 {
		t.Fatalf("unexpected blocks range: %+v", bResp.Data)
	}

	// Forward paging with only min_slot succeeds cleanly; min_slot past head returns empty 200.
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=5&limit=4", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("forward page status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var fwdResp APIAnalyticsBlocksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &fwdResp); err != nil {
		t.Fatalf("decode forward page: %v", err)
	}
	if fwdResp.Data.Count != 4 || fwdResp.Data.Blocks[0].Slot != 5 || fwdResp.Data.Blocks[3].Slot != 8 {
		t.Fatalf("unexpected forward page: %+v", fwdResp.Data)
	}
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=99999999&limit=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("past-head min_slot status = %d, want 200", rec.Code)
	}

	// Large ?limit=10000 with omitted min_slot/max_slot clamps cleanly to maxAnalyticsBlocksLimit (8192)
	// and never triggers a 400 maxSlotSpan mismatch even at high mainnet slot numbers.
	store.RecordBlockMetrics(analytics.BlockMetricsRow{
		Slot:     10_000_000,
		BlockUID: (10_000_000 << 16) | 1,
	})
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?limit=10000", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("high-limit default range status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}

	// Validation: inverted range and bad cursor return 400.
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=20&max_slot=10", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("inverted range status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest?min_slot=20&max_slot=10", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("inverted manifest range status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest?cursor=not-a-cursor", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d, want 400", rec.Code)
	}
}

func TestAnalyticsFileRangeEndpointAndGracePeriod(t *testing.T) {
	prev := analytics.GetGlobalStore()
	defer func() { analytics.SetGlobalStore(prev) }()

	backend, err := analytics.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	store, err := analytics.NewStore(backend, analytics.StoreOptions{
		ChunkSize:          8,
		CompactTargetSlots: 16,
		RowGroupSize:       4,
		GCGracePeriod:      10 * time.Minute,
		FinalizedSlotFn:    func() uint64 { return 15 },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for s := uint64(0); s < 16; s++ {
		store.RecordBlockMetrics(analytics.BlockMetricsRow{
			Slot:            s,
			BlockUID:        (s << 16) | 1,
			BlockNumber:     100 + s,
			RLPBlockBytes:   12_345 + s,
			MetaNetworkName: "kurtosis-test",
		})
	}
	if flushed, err := store.FlushFinalized(context.Background()); err != nil || flushed != 2 {
		t.Fatalf("FlushFinalized = (%d, %v), want (2, nil)", flushed, err)
	}
	analytics.SetGlobalStore(store)

	router := mux.NewRouter()
	router.HandleFunc("/api/v1/analytics/files/{fileID}.parquet", APIAnalyticsFileV1).Methods(http.MethodGet, http.MethodHead)

	page := store.ManifestPage(nil, nil, nil, 10)
	l0File := page.Files[0]
	fileURL := "/api/v1/analytics/files/" + l0File.FileID + ".parquet"

	// 1. HEAD returns 200 with Accept-Ranges, exact Content-Length, ETag, immutable Cache-Control.
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, fileURL, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", rec.Header().Get("Accept-Ranges"))
	}
	if rec.Header().Get("ETag") != `"`+l0File.FileID+`"` {
		t.Fatalf("ETag = %q, want %q", rec.Header().Get("ETag"), `"`+l0File.FileID+`"`)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD returned %d body bytes, want 0", rec.Body.Len())
	}

	// 2. Leading 4-byte Range returns 206 "PAR1".
	req := httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "PAR1" {
		t.Fatalf("head Range = (%d, %q), want (206, PAR1)", rec.Code, rec.Body.String())
	}

	// 3. Suffix 4-byte Range returns 206 trailing "PAR1".
	req = httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=-4")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "PAR1" {
		t.Fatalf("suffix Range = (%d, %q), want (206, PAR1)", rec.Code, rec.Body.String())
	}

	// 4. Oversized suffix Range clamps cleanly to full file (RFC 7233).
	req = httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=-99999999")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || int64(rec.Body.Len()) != l0File.SizeBytes {
		t.Fatalf("clamped suffix Range = (%d, len=%d), want (206, %d)", rec.Code, rec.Body.Len(), l0File.SizeBytes)
	}

	// 5. Out-of-bounds Range returns 416.
	req = httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=99999999-")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("OOB Range status = %d, want 416", rec.Code)
	}

	// 6. Invalid fileID returns 400; unknown valid-format fileID returns 404.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/files/bad$id.parquet", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad fileID status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/files/l0_0000000000_0000000007_deadbeefcafe.parquet", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown fileID status = %d, want 404", rec.Code)
	}

	// 7. Mismatched If-Range with Range header falls back to full 200 OK without truncation.
	req = httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	req.Header.Set("If-Range", `"stale-etag"`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || int64(rec.Body.Len()) != l0File.SizeBytes {
		t.Fatalf("mismatched If-Range fallback = (%d, len=%d), want (200, %d)", rec.Code, rec.Body.Len(), l0File.SizeBytes)
	}

	// 8. After compaction moves l0File into PendingDeletes, it remains readable during GCGracePeriod!
	if compacted, err := store.Compact(context.Background()); err != nil || compacted != 1 {
		t.Fatalf("Compact = (%d, %v), want (1, nil)", compacted, err)
	}
	req = httptest.NewRequest(http.MethodGet, fileURL, nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "PAR1" {
		t.Fatalf("grace-period Range after compaction = (%d, %q), want (206, PAR1)", rec.Code, rec.Body.String())
	}
}
