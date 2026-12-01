package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethpandaops/dora/analytics"
	"github.com/ethpandaops/dora/utils"
)

func TestBuildAPISlotPQDataFromAnalyticsRow(t *testing.T) {
	if got := buildAPISlotPQData(nil); got != nil {
		t.Fatalf("expected nil for nil row, got %+v", got)
	}

	row := &analytics.BlockMetricsRow{
		Slot:                 123,
		BlockUID:             (123 << 16) | 1,
		TxCount:              4,
		RLPBlockBytes:        1_048_576, // 1 MiB (50% of 2 MiB, 12.5% of 8 MiB)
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

	got := buildAPISlotPQData(row)
	if got.FrameWitnessTotalBytes != 30_000 {
		t.Fatalf("FrameWitnessTotalBytes = %d, want 30000", got.FrameWitnessTotalBytes)
	}
	if got.EIP7934Headroom2MiBBytes == nil || *got.EIP7934Headroom2MiBBytes != utils.EIP7934SafetyMargin2MiB-1_048_576 {
		t.Fatalf("2 MiB headroom = %v, want %d", got.EIP7934Headroom2MiBBytes, utils.EIP7934SafetyMargin2MiB-1_048_576)
	}
	if got.EIP7934Util2MiBPct == nil || math.Abs(*got.EIP7934Util2MiBPct-50.0) > 1e-9 {
		t.Fatalf("2 MiB util = %v, want 50.0", got.EIP7934Util2MiBPct)
	}
	if got.EIP7934Headroom8MiBBytes == nil || *got.EIP7934Headroom8MiBBytes != utils.EIP7934MaxBlockSize8MiB-1_048_576 {
		t.Fatalf("8 MiB headroom = %v, want %d", got.EIP7934Headroom8MiBBytes, utils.EIP7934MaxBlockSize8MiB-1_048_576)
	}
	if got.EIP7934Util8MiBPct == nil || math.Abs(*got.EIP7934Util8MiBPct-12.5) > 1e-9 {
		t.Fatalf("8 MiB util = %v, want 12.5", got.EIP7934Util8MiBPct)
	}
	if math.Abs(got.FloorBoundTxPct-50.0) > 1e-9 {
		t.Fatalf("FloorBoundTxPct = %f, want 50.0", got.FloorBoundTxPct)
	}
	if math.Abs(got.FloorBoundGasPct-60.0) > 1e-9 {
		t.Fatalf("FloorBoundGasPct = %f, want 60.0", got.FloorBoundGasPct)
	}

	// When RLPBlockBytes == 0, EIP-7934 headroom/utilization pointers must be nil (never guessed from TxBytes).
	zeroSize := buildAPISlotPQData(&analytics.BlockMetricsRow{TxBytes: 4096})
	if zeroSize.EIP7934Headroom2MiBBytes != nil || zeroSize.EIP7934Util2MiBPct != nil ||
		zeroSize.EIP7934Headroom8MiBBytes != nil || zeroSize.EIP7934Util8MiBPct != nil {
		t.Fatalf("expected nil EIP-7934 headroom/util when RLPBlockBytes == 0, got %+v", zeroSize)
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
