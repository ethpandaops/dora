package analytics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ethpandaops/dora/dbtypes"
)

type spyPublisher struct {
	mu     sync.Mutex
	chunks []ChunkMeta
	closed bool
}

func (p *spyPublisher) PublishChunk(_ context.Context, meta ChunkMeta) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.chunks = append(p.chunks, meta)
	return nil
}

func (p *spyPublisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

func TestParquetEncodeDecodeRoundTrip(t *testing.T) {
	rows := []BlockMetricsRow{
		{
			Slot:                 20,
			Epoch:                0,
			BlockUID:             20 << 16,
			BlockNumber:          102,
			Timestamp:            1700000240,
			BlockRoot:            "0xaaaa",
			BlockHash:            "0xbbbb",
			GasUsed:              300_000,
			GasLimit:             36_000_000,
			BaseFeePerGas:        1_000_000_000,
			TxCount:              4,
			BlobCount:            2,
			TotalTxReceiptGas:    300_000,
			RLPBlockBytes:        120_000,
			TxBytes:              118_500,
			FrameTxCount:         2,
			FrameDataBytes:       10_000,
			WitnessBytes:         8_328,
			FloorBoundTxCount:    2,
			FloorBoundGas:        250_000,
			FrameFloorWasteGas:   120_000,
			FrameSigSecp256k1:    1,
			FrameSigP256:         1,
			FrameSigArbitrary:    2,
			InnerEcRecoverCalls:  3,
			InnerEcRecoverTxs:    2,
			InnerP256VerifyCalls: 5,
			InnerP256VerifyTxs:   2,
			TracesAvailable:      true,
		},
		{
			Slot:        10,
			Epoch:       0,
			BlockUID:    10 << 16,
			BlockNumber: 100,
			TxCount:     1,
		},
	}

	raw, err := EncodeBlockMetricsParquet(rows)
	if err != nil {
		t.Fatalf("EncodeBlockMetricsParquet: %v", err)
	}
	if len(raw) < 12 || string(raw[:4]) != "PAR1" || string(raw[len(raw)-4:]) != "PAR1" {
		t.Fatalf("output does not have PAR1 magic bytes (len=%d)", len(raw))
	}

	decoded, err := DecodeBlockMetricsParquet(raw)
	if err != nil {
		t.Fatalf("DecodeBlockMetricsParquet: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("decoded len = %d, want 2", len(decoded))
	}
	// Must be sorted by Slot ASC.
	if decoded[0] != rows[1] || decoded[1] != rows[0] {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, []BlockMetricsRow{rows[1], rows[0]})
	}
}

func TestStoreLifecycleFlushCanonicalFilterMergeAndQueries(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	backend, err := NewLocalStore(dir)
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	var finalizedSlot atomic.Uint64
	finalizedSlot.Store(10)

	// Mark UID (15<<16)|2 as orphaned so block status filtering excludes it on flush.
	orphanedUID := uint64(15<<16) | 2
	var sqlPersisted atomic.Bool
	pub := &spyPublisher{}

	store, err := NewStore(backend, StoreOptions{
		ChunkSize:      16,
		MaxHotBlocks:   128,
		ChunkCacheSize: 8,
		FinalizedSlotFn: func() uint64 {
			return finalizedSlot.Load()
		},
		SlotFinalityFn: func(_ context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error) {
			if !sqlPersisted.Load() {
				// Simulate beacon indexer DB write lag: no rows persisted yet in slots.
				return []dbtypes.SlotFinalityRow{}, nil
			}
			rows := make([]dbtypes.SlotFinalityRow, 0, endSlot-startSlot+2)
			for s := startSlot; s <= endSlot; s++ {
				rows = append(rows, dbtypes.SlotFinalityRow{
					Slot:     s,
					BlockUid: (s << 16) | 1,
					Status:   dbtypes.Canonical,
				})
				if s == 15 {
					rows = append(rows, dbtypes.SlotFinalityRow{
						Slot:     15,
						BlockUid: orphanedUID,
						Status:   dbtypes.Orphaned,
					})
				}
			}
			return rows, nil
		},
		Publisher: pub,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Record slots 0..20 (chunk 0 = [0..15], chunk 1 = [16..31]) plus one orphaned block at slot 15.
	for s := uint64(0); s <= 20; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{
			Slot:          s,
			Epoch:         s / 32,
			BlockUID:      (s << 16) | 1,
			BlockNumber:   1000 + s,
			RLPBlockBytes: 5000 + s*100,
			FrameTxCount:  1,
		})
	}
	store.RecordBlockMetrics(BlockMetricsRow{
		Slot:        15,
		BlockUID:    orphanedUID,
		BlockNumber: 9999,
	})

	// Before slot 15 is finalized, chunk 0 ([0..15]) must NOT flush.
	flushed, err := store.FlushFinalized(ctx)
	if err != nil || flushed != 0 {
		t.Fatalf("FlushFinalized before boundary = (%d, %v), want (0, nil)", flushed, err)
	}

	// Advance finality past chunk 0 (endSlot = 15), but before SQL has persisted slots:
	// chunk 0 must be DEFERRED (not dropped!).
	finalizedSlot.Store(20)
	flushed, err = store.FlushFinalized(ctx)
	if err != nil || flushed != 0 {
		t.Fatalf("FlushFinalized while SQL pending = (%d, %v), want (0, nil)", flushed, err)
	}
	if store.Manifest().HotBlocks != 22 {
		t.Fatalf("deferred chunk must remain in hot buffer, got HotBlocks=%d", store.Manifest().HotBlocks)
	}

	// Once SQL has persisted finalized slot statuses, chunk 0 flushes cleanly.
	sqlPersisted.Store(true)
	flushed, err = store.FlushFinalized(ctx)
	if err != nil || flushed != 1 {
		t.Fatalf("FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}

	// CatalogPublisher must have been notified once for chunk 0 with 16 canonical rows (orphan excluded).
	if len(pub.chunks) != 1 || pub.chunks[0].RowCount != 16 || pub.chunks[0].ChunkID != 0 {
		t.Fatalf("unexpected published chunks: %+v", pub.chunks)
	}

	// Manifest reports 1 cold chunk + 5 hot blocks (slots 16..20).
	manifest := store.Manifest()
	if manifest.ChunkCount != 1 || manifest.HotBlocks != 5 {
		t.Fatalf("manifest = %+v, want ChunkCount=1 HotBlocks=5", manifest)
	}

	// Query spanning cold chunk 0 + hot slots 16..20.
	rows, err := store.QueryBlockMetricsRange(ctx, 12, 18, 100)
	if err != nil {
		t.Fatalf("QueryBlockMetricsRange: %v", err)
	}
	if len(rows) != 7 || rows[0].Slot != 12 || rows[6].Slot != 18 {
		t.Fatalf("range rows = %d [%d..%d], want 7 [12..18]", len(rows), rows[0].Slot, rows[len(rows)-1].Slot)
	}
	// Orphaned block must not appear in flushed chunk 0.
	for _, r := range rows {
		if r.BlockUID == orphanedUID {
			t.Fatalf("orphaned block %d leaked into flushed parquet chunk", orphanedUID)
		}
	}

	// Simulate restart: new Store instance discovers chunk 0 on Start and reads cold Parquet from disk.
	store2, err := NewStore(backend, StoreOptions{
		ChunkSize: 16,
		FinalizedSlotFn: func() uint64 {
			return finalizedSlot.Load()
		},
	})
	if err != nil {
		t.Fatalf("NewStore(restart): %v", err)
	}
	if err := store2.discoverChunks(ctx); err != nil {
		t.Fatalf("discoverChunks: %v", err)
	}
	got5, err := store2.GetBlockMetrics(ctx, 5, (5<<16)|1)
	if err != nil || got5 == nil || got5.BlockNumber != 1005 {
		t.Fatalf("cold GetBlockMetrics(slot 5) = (%+v, %v), want BlockNumber=1005", got5, err)
	}

	// Crash-safe merge: re-recording slot 5 with updated metrics and flushing merges without dropping slots 0..15.
	store2.RecordBlockMetrics(BlockMetricsRow{
		Slot:          5,
		BlockUID:      (5 << 16) | 1,
		BlockNumber:   1005,
		RLPBlockBytes: 99_999,
	})
	if flushed, err := store2.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("merge FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}
	all0, err := store2.QueryBlockMetricsRange(ctx, 0, 15, 100)
	if err != nil || len(all0) != 16 {
		t.Fatalf("merged chunk 0 len = %d (err=%v), want 16", len(all0), err)
	}
	if all0[5].RLPBlockBytes != 99_999 {
		t.Fatalf("merged slot 5 RLPBlockBytes = %d, want 99999", all0[5].RLPBlockBytes)
	}
}

func TestStoreHotBufferEvictionAndConcurrency(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	store, err := NewStore(backend, StoreOptions{
		ChunkSize:    16,
		MaxHotBlocks: 32,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Insert 64 blocks without finality; hot buffer must stay capped at 32 (keeping newest slots).
	for s := uint64(0); s < 64; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{
			Slot:     s,
			BlockUID: (s << 16) | 1,
		})
	}
	m := store.Manifest()
	if m.HotBlocks != 32 || m.HotMinSlot != 32 || m.HotMaxSlot != 63 {
		t.Fatalf("hot eviction mismatch: %+v", m)
	}

	// Concurrent reads + writes under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := uint64(0); i < 50; i++ {
				slot := 100 + uint64(id)*50 + i
				store.RecordBlockMetrics(BlockMetricsRow{
					Slot:      slot,
					BlockUID:  slot << 16,
					BlockHash: fmt.Sprintf("0x%x", slot),
				})
				_, _ = store.GetBlockMetrics(ctx, slot, slot<<16)
				_, _ = store.QueryBlockMetricsRange(ctx, slot-5, slot, 10)
			}
		}(g)
	}
	wg.Wait()
}

func TestCorruptParquetReturnsErrorWithoutPanic(t *testing.T) {
	for name, payload := range map[string][]byte{
		"truncated": []byte("PAR1garbage"),
		"random":    []byte("not a parquet file at all 1234567890"),
	} {
		t.Run(name, func(t *testing.T) {
			rows, err := DecodeBlockMetricsParquet(payload)
			if err == nil {
				t.Fatalf("expected error for corrupt payload %q, got %d rows", name, len(rows))
			}
		})
	}
}

func TestPrunedAheadOrphanedDeferredAndPartialShutdownFlush(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	// Mode 0: pruned-ahead blocks stored with Status=Orphaned (no Canonical row yet) -> MUST defer!
	// Mode 1: finalized -> Status=Canonical for slots 0..19 -> chunk 0 flushes on FlushFinalized,
	//         and partial chunk 1 (slots 16..19) flushes on FlushFinalizedPartial (Stop).
	var mode atomic.Int32
	store, err := NewStore(backend, StoreOptions{
		ChunkSize:       16,
		FinalizedSlotFn: func() uint64 { return 19 },
		SlotFinalityFn: func(_ context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error) {
			rows := make([]dbtypes.SlotFinalityRow, 0, endSlot-startSlot+1)
			st := dbtypes.Orphaned
			if mode.Load() == 1 {
				st = dbtypes.Canonical
			}
			for s := startSlot; s <= endSlot; s++ {
				rows = append(rows, dbtypes.SlotFinalityRow{
					Slot:     s,
					BlockUid: (s << 16) | 1,
					Status:   st,
				})
			}
			return rows, nil
		},
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	for s := uint64(0); s <= 19; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{
			Slot:        s,
			BlockUID:    (s << 16) | 1,
			BlockNumber: 100 + s,
		})
	}

	// Pruned-ahead Orphaned rows without a Canonical/Missing replacement must NOT be dropped.
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 0 {
		t.Fatalf("pruned-ahead flush = (%d, %v), want (0, nil)", flushed, err)
	}
	if store.Manifest().HotBlocks != 20 {
		t.Fatalf("pruned-ahead rows were dropped! HotBlocks = %d, want 20", store.Manifest().HotBlocks)
	}

	// Once finalized as Canonical, FlushFinalized flushes complete chunk 0 [0..15] only.
	mode.Store(1)
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}
	if store.Manifest().ChunkCount != 1 || store.Manifest().HotBlocks != 4 {
		t.Fatalf("after chunk 0 flush: %+v", store.Manifest())
	}

	// FlushFinalizedPartial (called on Stop) flushes finalized rows [16..19] of partial chunk 1.
	if flushed, err := store.FlushFinalizedPartial(ctx); err != nil || flushed != 1 {
		t.Fatalf("FlushFinalizedPartial = (%d, %v), want (1, nil)", flushed, err)
	}
	if store.Manifest().ChunkCount != 2 || store.Manifest().HotBlocks != 0 {
		t.Fatalf("after partial shutdown flush: %+v", store.Manifest())
	}
	got19, err := store.GetBlockMetrics(ctx, 19, (19<<16)|1)
	if err != nil || got19 == nil || got19.BlockNumber != 119 {
		t.Fatalf("slot 19 after partial flush = (%+v, %v), want BlockNumber=119", got19, err)
	}
}
