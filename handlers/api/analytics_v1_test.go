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

	// Wire up a local Parquet store with 1 finalized chunk + live hot rows.
	backend, err := analytics.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	store, err := analytics.NewStore(backend, analytics.StoreOptions{
		ChunkSize:       8,
		FinalizedSlotFn: func() uint64 { return 10 },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for s := uint64(0); s <= 12; s++ {
		store.RecordBlockMetrics(analytics.BlockMetricsRow{
			Slot:          s,
			BlockUID:      (s << 16) | 1,
			BlockNumber:   500 + s,
			RLPBlockBytes: 1000 + s,
			FrameTxCount:  1,
		})
	}
	if flushed, err := store.FlushFinalized(context.Background()); err != nil || flushed != 1 {
		t.Fatalf("FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}
	analytics.SetGlobalStore(store)

	// Manifest endpoint returns 1 cold chunk + 5 hot blocks.
	rec = httptest.NewRecorder()
	APIAnalyticsManifestV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var mResp APIAnalyticsManifestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mResp); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if mResp.Data == nil || mResp.Data.ChunkCount != 1 || mResp.Data.HotBlocks != 5 {
		t.Fatalf("unexpected manifest: %+v", mResp.Data)
	}

	// Range endpoint spans cold chunk [0..7] + hot [8..12].
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=5&max_slot=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("blocks status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var bResp APIAnalyticsBlocksResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("decode blocks: %v", err)
	}
	if bResp.Data == nil || bResp.Data.Count != 6 || bResp.Data.Blocks[0].Slot != 5 || bResp.Data.Blocks[5].Slot != 10 {
		t.Fatalf("unexpected blocks range: %+v", bResp.Data)
	}

	// Validation: inverted range returns 400.
	rec = httptest.NewRecorder()
	APIAnalyticsBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/analytics/blocks?min_slot=20&max_slot=10", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("inverted range status = %d, want 400", rec.Code)
	}
}
