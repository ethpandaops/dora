package analytics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
)

type spyPublisher struct {
	mu     sync.Mutex
	deltas []SnapshotDelta
	closed bool
}

func (p *spyPublisher) PublishSnapshot(_ context.Context, delta SnapshotDelta) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deltas = append(p.deltas, delta)
	return nil
}

func (p *spyPublisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

type countingStore struct {
	ObjectStore
	getCalls   atomic.Int64
	rangeCalls atomic.Int64
	rangeBytes atomic.Int64
}

func (c *countingStore) Get(ctx context.Context, key string) ([]byte, string, error) {
	c.getCalls.Add(1)
	return c.ObjectStore.Get(ctx, key)
}

func (c *countingStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	c.rangeCalls.Add(1)
	data, err := c.ObjectStore.GetRange(ctx, key, offset, length)
	c.rangeBytes.Add(int64(len(data)))
	return data, err
}

func pseudoHash(seed uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("block-seed-%d", seed)))
	return "0x" + hex.EncodeToString(sum[:])
}

func TestParquetEncodeDecodeAndRangeRowGroupPruning(t *testing.T) {
	ctx := context.Background()
	local, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	cs := &countingStore{ObjectStore: local}

	// Build 2,048 rows with unique SHA-256 hashes so the Zstd Parquet file spans >100 KiB
	// across 4 row groups of 512 rows each, forcing true HTTP Range row-group pruning.
	rows := make([]BlockMetricsRow, 2048)
	for i := range rows {
		s := uint64(i)
		rows[i] = BlockMetricsRow{
			Slot:                 s,
			Epoch:                s / 32,
			BlockUID:             (s << 16) | 1,
			BlockNumber:          10_000_000 + s,
			Timestamp:            1_700_000_000 + s*12,
			BlockRoot:            pseudoHash(s * 2),
			BlockHash:            pseudoHash(s*2 + 1),
			GasUsed:              15_000_000 + (s%100)*1000,
			GasLimit:             36_000_000,
			BaseFeePerGas:        1_000_000_000 + s,
			TxCount:              uint32(50 + s%200),
			BlobCount:            uint32(s % 6),
			TotalTxReceiptGas:    15_000_000,
			RLPBlockBytes:        120_000 + s,
			TxBytes:              118_500 + s,
			FrameTxCount:         uint32(s % 5),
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
		}
	}

	raw, rgCount, err := EncodeParquet(rows, 512)
	if err != nil {
		t.Fatalf("EncodeParquet: %v", err)
	}
	if rgCount != 4 {
		t.Fatalf("rgCount = %d, want 4", rgCount)
	}
	if len(raw) <= int(initialFooterRead) {
		t.Fatalf("expected multi-RG test file > %d bytes to exercise Range pruning, got %d", initialFooterRead, len(raw))
	}

	decoded, err := DecodeParquet[BlockMetricsRow](raw)
	if err != nil {
		t.Fatalf("DecodeParquet: %v", err)
	}
	if len(decoded) != len(rows) || decoded[0] != rows[0] || decoded[1234] != rows[1234] {
		t.Fatalf("round-trip mismatch (len=%d)", len(decoded))
	}

	key := "block_metrics/data/test_multi_rg.parquet"
	if _, err := cs.Put(ctx, key, raw, "application/vnd.apache.parquet"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	footer, err := ReadParquetFooter(ctx, cs, key, int64(len(raw)))
	if err != nil {
		t.Fatalf("ReadParquetFooter: %v", err)
	}
	if len(footer.RowGroups) != 4 {
		t.Fatalf("footer row groups = %d, want 4", len(footer.RowGroups))
	}
	for i, span := range footer.RowGroups {
		wantMin := uint64(i * 512)
		wantMax := uint64((i+1)*512 - 1)
		if !span.HasSlot || span.MinSlot != wantMin || span.MaxSlot != wantMax {
			t.Fatalf("rg[%d] slot stats = (has=%v [%d..%d]), want (true [%d..%d])",
				i, span.HasSlot, span.MinSlot, span.MaxSlot, wantMin, wantMax)
		}
	}

	// Read ONLY row group 0 (slots 0..511), outside the 64 KiB tail.
	rg0, err := ReadParquetRowGroup[BlockMetricsRow](ctx, cs, key, footer, 0)
	if err != nil {
		t.Fatalf("ReadParquetRowGroup(0): %v", err)
	}
	if len(rg0) != 512 || rg0[0] != rows[0] || rg0[511] != rows[511] {
		t.Fatalf("rg0 mismatch (len=%d)", len(rg0))
	}
	if cs.getCalls.Load() != 0 {
		t.Fatalf("expected 0 full Get() calls, got %d", cs.getCalls.Load())
	}
	if cs.rangeCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 GetRange() calls (1 footer + 1 RG), got %d", cs.rangeCalls.Load())
	}
	if cs.rangeBytes.Load() >= int64(len(raw)) {
		t.Fatalf("expected Range read bytes (%d) < full file size (%d)", cs.rangeBytes.Load(), len(raw))
	}
}

func TestStoreLifecycleFlushCanonicalFilterManifestPersistenceAndRestart(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	var finalizedSlot atomic.Uint64
	finalizedSlot.Store(10)

	orphanedUID := uint64(15<<16) | 2
	var sqlPersisted atomic.Bool
	pub := &spyPublisher{}

	store, err := NewStore(backend, StoreOptions{
		ChunkSize:          16,
		CompactTargetSlots: 64,
		RowGroupSize:       8,
		MaxHotBlocks:       128,
		ChunkCacheSize:     16,
		FinalizedSlotFn:    func() uint64 { return finalizedSlot.Load() },
		SlotFinalityFn: func(_ context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error) {
			if !sqlPersisted.Load() {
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

	// Before slot 15 is finalized, window 0 ([0..15]) must NOT flush.
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 0 {
		t.Fatalf("FlushFinalized before boundary = (%d, %v), want (0, nil)", flushed, err)
	}

	// Advance finality past window 0, but before SQL persists slots -> MUST defer.
	finalizedSlot.Store(20)
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 0 {
		t.Fatalf("FlushFinalized while SQL pending = (%d, %v), want (0, nil)", flushed, err)
	}
	if store.ManifestPage(nil, nil, nil, 100).HotBlocks != 22 {
		t.Fatalf("deferred window must remain in hot buffer, got %+v", store.ManifestPage(nil, nil, nil, 100))
	}

	// Once SQL persists finalized slot statuses, window 0 flushes cleanly to an immutable L0 file.
	sqlPersisted.Store(true)
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}

	if len(pub.deltas) != 1 || len(pub.deltas[0].AddFiles) != 1 || pub.deltas[0].AddFiles[0].RowCount != 16 {
		t.Fatalf("unexpected published deltas: %+v", pub.deltas)
	}

	page := store.ManifestPage(nil, nil, nil, 100)
	if page.TotalFiles != 1 || page.TotalRows != 16 || page.HotBlocks != 5 ||
		page.Files[0].MinBlockNumber != 1000 || page.Files[0].MaxBlockNumber != 1015 {
		t.Fatalf("unexpected manifest page: %+v", page)
	}

	rows, err := store.QueryBlockMetricsRange(ctx, 12, 18, 100)
	if err != nil {
		t.Fatalf("QueryBlockMetricsRange: %v", err)
	}
	if len(rows) != 7 || rows[0].Slot != 12 || rows[6].Slot != 18 {
		t.Fatalf("range rows = %d, want 7 [12..18]", len(rows))
	}
	for _, r := range rows {
		if r.BlockUID == orphanedUID {
			t.Fatalf("orphaned block %d leaked into flushed parquet file", orphanedUID)
		}
	}

	// Graceful Stop() checkpoints unfinalized/remaining hot rows, and Start() restores them
	// even when ChunkSize changes across restarts!
	finalizedSlot.Store(17) // 16..17 finalized (flushed partially), 18..20 unfinalized (checkpointed!)
	store.Stop()

	store2, err := NewStore(backend, StoreOptions{
		ChunkSize:          32,
		CompactTargetSlots: 128,
		FinalizedSlotFn:    func() uint64 { return finalizedSlot.Load() },
	})
	if err != nil {
		t.Fatalf("NewStore(restart): %v", err)
	}
	if err := store2.Start(ctx); err != nil {
		t.Fatalf("Start(restart): %v", err)
	}
	defer store2.Stop()

	page2 := store2.ManifestPage(nil, nil, nil, 100)
	if page2.TotalFiles != 2 || page2.TotalRows != 18 || page2.HotBlocks != 3 {
		t.Fatalf("manifest or hot-buffer checkpoint lost across restart: %+v", page2)
	}
	if page2.Files[0].RowCount != 16 || page2.Files[0].MinBlockNumber != 1000 || page2.Files[0].MaxBlockNumber != 1015 {
		t.Fatalf("file 0 metadata lost after restart: %+v", page2.Files[0])
	}

	// Unfinalized slot 20 survived restart in hot buffer!
	got20, err := store2.GetBlockMetrics(ctx, 20, (20<<16)|1)
	if err != nil || got20 == nil || got20.BlockNumber != 1020 {
		t.Fatalf("restored hot slot 20 = (%+v, %v), want BlockNumber=1020", got20, err)
	}

	// Re-recording slot 5 with updated metrics and flushing writes a NEW immutable L0 file;
	// reads return the newer row without dropping 0..15.
	store2.RecordBlockMetrics(BlockMetricsRow{
		Slot:          5,
		BlockUID:      (5 << 16) | 1,
		BlockNumber:   1005,
		RLPBlockBytes: 99_999,
	})
	if flushed, err := store2.FlushFinalizedPartial(ctx); err != nil || flushed != 1 {
		t.Fatalf("late update FlushFinalizedPartial = (%d, %v), want (1, nil)", flushed, err)
	}
	all0, err := store2.QueryBlockMetricsRange(ctx, 0, 15, 100)
	if err != nil || len(all0) != 16 {
		t.Fatalf("merged range len = %d (err=%v), want 16", len(all0), err)
	}
	if all0[5].RLPBlockBytes != 99_999 {
		t.Fatalf("updated slot 5 RLPBlockBytes = %d, want 99999", all0[5].RLPBlockBytes)
	}
}

func TestCompactionDelayedGCIndependentBucketsAndCorruptFileSafety(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	pub := &spyPublisher{}
	store, err := NewStore(backend, StoreOptions{
		ChunkSize:          16,
		CompactTargetSlots: 64,
		RowGroupSize:       16,
		GCGracePeriod:      10 * time.Minute,
		FinalizedSlotFn:    func() uint64 { return 127 },
		Publisher:          pub,
		NowFn:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Flush 4 L0 files covering bucket 0 [0..63].
	for s := uint64(0); s < 64; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{
			Slot:        s,
			BlockUID:    (s << 16) | 1,
			BlockNumber: 2000 + s,
			BlockHash:   pseudoHash(s),
		})
	}
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 4 {
		t.Fatalf("FlushFinalized = (%d, %v), want (4, nil)", flushed, err)
	}
	pageBefore := store.ManifestPage(nil, nil, nil, 100)
	oldL0Keys := make([]string, len(pageBefore.Files))
	for i, f := range pageBefore.Files {
		oldL0Keys[i] = f.ObjectKey
	}

	// Compact merges the 4 L0 files into 1 immutable L1 file with 4 row groups.
	compacted, err := store.Compact(ctx)
	if err != nil || compacted != 1 {
		t.Fatalf("Compact = (%d, %v), want (1, nil)", compacted, err)
	}
	pageAfter := store.ManifestPage(nil, nil, nil, 100)
	if pageAfter.TotalFiles != 1 || pageAfter.TotalRows != 64 ||
		pageAfter.Files[0].Level != 1 || pageAfter.Files[0].RowGroups != 4 {
		t.Fatalf("after compaction: %+v", pageAfter)
	}

	lastDelta := pub.deltas[len(pub.deltas)-1]
	if len(lastDelta.AddFiles) != 1 || len(lastDelta.RemoveFiles) != 4 {
		t.Fatalf("unexpected compaction SnapshotDelta: %+v", lastDelta)
	}

	// Superseded L0 files remain during GC grace period.
	if deleted, err := store.RunGC(ctx); err != nil || deleted != 0 {
		t.Fatalf("RunGC before grace period = (%d, %v), want (0, nil)", deleted, err)
	}
	for _, k := range oldL0Keys {
		if _, _, err := backend.Get(ctx, k); err != nil {
			t.Fatalf("superseded L0 file %s deleted before GC grace period: %v", k, err)
		}
	}

	// Advance clock past grace period -> RunGC deletes all 4 superseded L0 files.
	advance(11 * time.Minute)
	if deleted, err := store.RunGC(ctx); err != nil || deleted != 4 {
		t.Fatalf("RunGC after grace period = (%d, %v), want (4, nil)", deleted, err)
	}
	if store.Blocks.PendingDeleteCount() != 0 {
		t.Fatalf("PendingDeleteCount = %d, want 0", store.Blocks.PendingDeleteCount())
	}

	// Verify corrupt bucket 1 does NOT block compaction of healthy bucket 2!
	// Flush 2 L0 files in bucket 1 [64..95] and 2 L0 files in bucket 2 [128..159] (with finalized=200).
	store2, err := NewStore(backend, StoreOptions{
		ChunkSize:          16,
		CompactTargetSlots: 64,
		RowGroupSize:       16,
		GCGracePeriod:      10 * time.Minute,
		FinalizedSlotFn:    func() uint64 { return 255 },
		NowFn:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store2.Blocks.LoadManifest(ctx); err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	for s := uint64(64); s < 96; s++ {
		store2.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 2000 + s})
	}
	for s := uint64(128); s < 160; s++ {
		store2.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 2000 + s})
	}
	if flushed, err := store2.FlushFinalized(ctx); err != nil || flushed != 4 {
		t.Fatalf("FlushFinalized buckets 1 & 2 = (%d, %v), want (4, nil)", flushed, err)
	}

	// Corrupt one L0 file in bucket 1 [64..79].
	var corruptKey string
	for _, f := range store2.ManifestPage(nil, nil, nil, 100).Files {
		if f.MinSlot == 64 && f.Level == 0 {
			corruptKey = f.ObjectKey
		}
	}
	if _, err := backend.Put(ctx, corruptKey, []byte("corrupt-parquet-bytes"), "application/vnd.apache.parquet"); err != nil {
		t.Fatalf("corrupt Put: %v", err)
	}

	// Compact must return error for bucket 1, leave bucket 1 untouched, AND still compact healthy bucket 2!
	compacted, err = store2.Compact(ctx)
	if err == nil {
		t.Fatalf("expected error from corrupt bucket 1, got nil")
	}
	if compacted != 1 {
		t.Fatalf("expected healthy bucket 2 to compact despite corrupt bucket 1, got compacted=%d", compacted)
	}
	// Manifest now has: bucket 0 L1 (1 file) + bucket 1 L0s untouched (2 files) + bucket 2 L1 (1 file) = 4 files.
	if got := store2.ManifestPage(nil, nil, nil, 100).TotalFiles; got != 4 {
		t.Fatalf("TotalFiles = %d, want 4", got)
	}
}

func TestManifestCursorPaginationOverlappingFilesAndStartFailsClosed(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	store, err := NewStore(backend, StoreOptions{
		ChunkSize:          16,
		CompactTargetSlots: 64,
		FinalizedSlotFn:    func() uint64 { return 63 },
	})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	// Create L1 [0..63], then add overlapping L0 [10..10] — old slot cursor would loop forever on limit=1!
	for s := uint64(0); s < 64; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 100 + s})
	}
	if _, err := store.FlushFinalized(ctx); err != nil {
		t.Fatalf("FlushFinalized: %v", err)
	}
	if _, err := store.Compact(ctx); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	store.RecordBlockMetrics(BlockMetricsRow{Slot: 10, BlockUID: (10 << 16) | 1, BlockNumber: 110, RLPBlockBytes: 777})
	if _, err := store.FlushFinalizedPartial(ctx); err != nil {
		t.Fatalf("FlushFinalizedPartial: %v", err)
	}

	// Walk with limit=1 using cursor -> must yield exactly 2 unique files and terminate!
	seen := make(map[string]bool)
	var cursor *ManifestCursor
	pages := 0
	for {
		pages++
		if pages > 5 {
			t.Fatalf("manifest pagination looped infinitely!")
		}
		p := store.ManifestPage(nil, nil, cursor, 1)
		for _, f := range p.Files {
			if seen[f.FileID] {
				t.Fatalf("duplicate file %s returned across cursor pages", f.FileID)
			}
			seen[f.FileID] = true
		}
		if p.NextCursor == "" {
			break
		}
		c, err := ParseManifestCursor(p.NextCursor)
		if err != nil {
			t.Fatalf("ParseManifestCursor(%q): %v", p.NextCursor, err)
		}
		cursor = &c
	}
	if len(seen) != 2 {
		t.Fatalf("walked %d unique files, want 2", len(seen))
	}

	// Start() must fail closed when manifest.json is corrupt (never silently overwrite with empty manifest).
	if _, err := backend.Put(ctx, ManifestObjectKey(TableBlockMetrics), []byte("{corrupt json"), "application/json"); err != nil {
		t.Fatalf("Put corrupt manifest: %v", err)
	}
	badStore, err := NewStore(backend, StoreOptions{ChunkSize: 16})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := badStore.Start(ctx); err == nil {
		badStore.Stop()
		t.Fatalf("expected Start() to fail closed on corrupt manifest.json, got nil")
	}
}

func TestStaleReaderRefreshesManifestAfterExternalCompactionAndGC(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }

	writer, _ := NewStore(backend, StoreOptions{
		ChunkSize:          16,
		CompactTargetSlots: 64,
		GCGracePeriod:      time.Minute,
		FinalizedSlotFn:    func() uint64 { return 63 },
		NowFn:              nowFn,
	})
	for s := uint64(0); s < 64; s++ {
		writer.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 500 + s})
	}
	if _, err := writer.FlushFinalized(ctx); err != nil {
		t.Fatalf("writer FlushFinalized: %v", err)
	}

	// Reader loads the pre-compaction manifest (pointing at the 4 L0 files).
	reader, _ := NewStore(backend, StoreOptions{ChunkSize: 16})
	if err := reader.Blocks.LoadManifest(ctx); err != nil {
		t.Fatalf("reader LoadManifest: %v", err)
	}

	// Writer compacts L0 -> L1 and GC deletes all 4 old L0 files!
	if _, err := writer.Compact(ctx); err != nil {
		t.Fatalf("writer Compact: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if deleted, err := writer.RunGC(ctx); err != nil || deleted != 4 {
		t.Fatalf("writer RunGC = (%d, %v), want (4, nil)", deleted, err)
	}

	// Stale reader hits 404 on old L0 file -> refreshes manifest once -> succeeds from L1!
	got, err := reader.GetBlockMetrics(ctx, 42, (42<<16)|1)
	if err != nil || got == nil || got.BlockNumber != 542 {
		t.Fatalf("stale reader GetBlockMetrics(42) = (%+v, %v), want 542", got, err)
	}

	// If the L1 file itself is deleted without updating manifest, reader must return error (NOT silent empty 200!).
	l1Key := writer.ManifestPage(nil, nil, nil, 10).Files[0].ObjectKey
	if err := backend.Delete(ctx, l1Key); err != nil {
		t.Fatalf("Delete L1: %v", err)
	}
	freshReader, _ := NewStore(backend, StoreOptions{ChunkSize: 16})
	_ = freshReader.Blocks.LoadManifest(ctx)
	if _, err := freshReader.GetBlockMetrics(ctx, 42, (42<<16)|1); err == nil {
		t.Fatalf("expected error when referenced Parquet file is genuinely missing, got nil")
	}
}

func TestManifestETagConflictRetry(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	mkStore := func() *Store {
		s, err := NewStore(backend, StoreOptions{
			ChunkSize:       8,
			FinalizedSlotFn: func() uint64 { return 100 },
		})
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if err := s.Blocks.LoadManifest(ctx); err != nil {
			t.Fatalf("LoadManifest: %v", err)
		}
		return s
	}

	s1 := mkStore()
	s2 := mkStore()

	for s := uint64(0); s < 8; s++ {
		s1.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 100 + s})
	}
	if flushed, err := s1.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("s1 FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}

	for s := uint64(8); s < 16; s++ {
		s2.RecordBlockMetrics(BlockMetricsRow{Slot: s, BlockUID: (s << 16) | 1, BlockNumber: 100 + s})
	}
	if flushed, err := s2.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("s2 FlushFinalized after ETag conflict = (%d, %v), want (1, nil)", flushed, err)
	}

	page := s2.ManifestPage(nil, nil, nil, 100)
	if page.Generation != 2 || page.TotalFiles != 2 || page.TotalRows != 16 {
		t.Fatalf("expected merged manifest gen=2 files=2 rows=16, got %+v", page)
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

	for s := uint64(0); s < 64; s++ {
		store.RecordBlockMetrics(BlockMetricsRow{
			Slot:     s,
			BlockUID: (s << 16) | 1,
		})
	}
	m := store.ManifestPage(nil, nil, nil, 100)
	if m.HotBlocks != 32 || m.HotMinSlot != 32 || m.HotMaxSlot != 63 {
		t.Fatalf("hot eviction mismatch: %+v", m)
	}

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
			rows, err := DecodeParquet[BlockMetricsRow](payload)
			if err == nil {
				t.Fatalf("expected error for corrupt payload %q, got %d rows", name, len(rows))
			}
		})
	}
}

func TestRowByRowFinalityOrphanAtMissedSlotAndPartialShutdownFlush(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	// Simulate:
	// - Slots 0..13: Canonical persisted in SQL.
	// - Slot 14: Missed canonical slot where an Orphaned block existed (same proposer -> no Missing row in slots!).
	// - Slot 15: Lagging read replica (no SQL row yet -> only slot 15 deferred, does NOT block 0..13!).
	// - Slots 16..19: Canonical persisted in SQL (partial window 1).
	var slot15Persisted atomic.Bool
	store, err := NewStore(backend, StoreOptions{
		ChunkSize:       16,
		FinalizedSlotFn: func() uint64 { return 19 },
		SlotFinalityFn: func(_ context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error) {
			rows := make([]dbtypes.SlotFinalityRow, 0, endSlot-startSlot+1)
			for s := startSlot; s <= endSlot; s++ {
				switch s {
				case 14:
					// Missed canonical slot with an Orphaned row only!
					rows = append(rows, dbtypes.SlotFinalityRow{
						Slot:     14,
						BlockUid: (14 << 16) | 1,
						Status:   dbtypes.Orphaned,
					})
				case 15:
					if slot15Persisted.Load() {
						rows = append(rows, dbtypes.SlotFinalityRow{
							Slot:     15,
							BlockUid: (15 << 16) | 1,
							Status:   dbtypes.Canonical,
						})
					}
				default:
					rows = append(rows, dbtypes.SlotFinalityRow{
						Slot:     s,
						BlockUid: (s << 16) | 1,
						Status:   dbtypes.Canonical,
					})
				}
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

	// First flush: slots 0..13 flush cleanly, orphan at missed slot 14 is evicted cleanly,
	// and ONLY lagging slot 15 stays deferred in hot buffer alongside unclosed window 1 [16..19]!
	if flushed, err := store.FlushFinalized(ctx); err != nil || flushed != 1 {
		t.Fatalf("FlushFinalized = (%d, %v), want (1, nil)", flushed, err)
	}
	p := store.ManifestPage(nil, nil, nil, 100)
	if p.TotalFiles != 1 || p.TotalRows != 14 || p.HotBlocks != 5 {
		t.Fatalf("after row-by-row flush: %+v (want 1 file, 14 rows, 5 hot: slot 15 + 16..19)", p)
	}

	// Once slot 15 appears in SQL, FlushFinalizedPartial flushes slot 15 and partial window [16..19].
	slot15Persisted.Store(true)
	if flushed, err := store.FlushFinalizedPartial(ctx); err != nil || flushed != 2 {
		t.Fatalf("FlushFinalizedPartial = (%d, %v), want (2, nil)", flushed, err)
	}
	p = store.ManifestPage(nil, nil, nil, 100)
	if p.TotalFiles != 3 || p.TotalRows != 19 || p.HotBlocks != 0 {
		t.Fatalf("after partial shutdown flush: %+v", p)
	}
	// Orphaned slot 14 must NOT exist in storage; slot 19 must exist.
	if got14, err := store.GetBlockMetrics(ctx, 14, (14<<16)|1); err != nil || got14 != nil {
		t.Fatalf("orphaned slot 14 leaked: (%+v, %v)", got14, err)
	}
	if got19, err := store.GetBlockMetrics(ctx, 19, (19<<16)|1); err != nil || got19 == nil || got19.BlockNumber != 119 {
		t.Fatalf("slot 19 after partial flush = (%+v, %v), want BlockNumber=119", got19, err)
	}
}

// legacyBlockMetricsRowV1 mirrors the schema before MetaNetworkName and SlotStartDateTime
// were appended, proving historical Parquet files decode cleanly without migration.
type legacyBlockMetricsRowV1 struct {
	Slot                 uint64 `parquet:"slot,zstd"`
	Epoch                uint64 `parquet:"epoch,zstd"`
	BlockUID             uint64 `parquet:"block_uid,zstd"`
	BlockNumber          uint64 `parquet:"block_number,zstd"`
	Timestamp            uint64 `parquet:"timestamp,zstd"`
	BlockRoot            string `parquet:"block_root,zstd"`
	BlockHash            string `parquet:"block_hash,zstd"`
	GasUsed              uint64 `parquet:"gas_used,zstd"`
	GasLimit             uint64 `parquet:"gas_limit,zstd"`
	BaseFeePerGas        uint64 `parquet:"base_fee_per_gas,zstd"`
	TxCount              uint32 `parquet:"tx_count,zstd"`
	BlobCount            uint32 `parquet:"blob_count,zstd"`
	TotalTxReceiptGas    uint64 `parquet:"total_tx_receipt_gas,zstd"`
	RLPBlockBytes        uint64 `parquet:"rlp_block_bytes,zstd"`
	TxBytes              uint64 `parquet:"tx_bytes,zstd"`
	FrameTxCount         uint32 `parquet:"frame_tx_count,zstd"`
	FrameDataBytes       uint64 `parquet:"frame_data_bytes,zstd"`
	WitnessBytes         uint64 `parquet:"witness_bytes,zstd"`
	FloorBoundTxCount    uint32 `parquet:"floor_bound_tx_count,zstd"`
	FloorBoundGas        uint64 `parquet:"floor_bound_gas,zstd"`
	FrameFloorWasteGas   uint64 `parquet:"frame_floor_waste_gas,zstd"`
	FrameSigSecp256k1    uint32 `parquet:"frame_sig_secp256k1,zstd"`
	FrameSigP256         uint32 `parquet:"frame_sig_p256,zstd"`
	FrameSigArbitrary    uint32 `parquet:"frame_sig_arbitrary,zstd"`
	InnerEcRecoverCalls  uint32 `parquet:"inner_ecrecover_calls,zstd"`
	InnerEcRecoverTxs    uint32 `parquet:"inner_ecrecover_txs,zstd"`
	InnerP256VerifyCalls uint32 `parquet:"inner_p256verify_calls,zstd"`
	InnerP256VerifyTxs   uint32 `parquet:"inner_p256verify_txs,zstd"`
	TracesAvailable      bool   `parquet:"traces_available,zstd"`
}

func (r legacyBlockMetricsRowV1) RowSlot() uint64 { return r.Slot }
func (r legacyBlockMetricsRowV1) RowUID() uint64  { return r.BlockUID }

func TestParquetSchemaEvolutionBackwardCompatibility(t *testing.T) {
	ctx := context.Background()
	backend, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}

	v1Rows := []legacyBlockMetricsRowV1{
		{Slot: 10, BlockUID: (10 << 16) | 1, BlockNumber: 100, RLPBlockBytes: 50_000, TxCount: 12, TracesAvailable: true},
		{Slot: 11, BlockUID: (11 << 16) | 1, BlockNumber: 101, RLPBlockBytes: 60_000, TxCount: 15, TracesAvailable: false},
	}
	raw, rgCount, err := EncodeParquet(v1Rows, 1)
	if err != nil || rgCount != 2 {
		t.Fatalf("EncodeParquet(v1) = (rg=%d, err=%v), want (2, nil)", rgCount, err)
	}

	// 1. Full DecodeParquet[BlockMetricsRow] converts V1 cleanly.
	decoded, err := DecodeParquet[BlockMetricsRow](raw)
	if err != nil {
		t.Fatalf("DecodeParquet[BlockMetricsRow] on V1 file failed: %v", err)
	}
	if len(decoded) != 2 || decoded[0].RLPBlockBytes != 50_000 || decoded[1].RLPBlockBytes != 60_000 || decoded[0].MetaNetworkName != "" {
		t.Fatalf("unexpected converted rows: %+v", decoded)
	}

	// 2. Range ReadParquetRowGroup[BlockMetricsRow] converts V1 cleanly.
	key := "block_metrics/data/legacy_v1.parquet"
	if _, err := backend.Put(ctx, key, raw, "application/vnd.apache.parquet"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	footer, err := ReadParquetFooter(ctx, backend, key, int64(len(raw)))
	if err != nil {
		t.Fatalf("ReadParquetFooter: %v", err)
	}
	rg1, err := ReadParquetRowGroup[BlockMetricsRow](ctx, backend, key, footer, 1)
	if err != nil {
		t.Fatalf("ReadParquetRowGroup[BlockMetricsRow] on V1 file failed: %v", err)
	}
	if len(rg1) != 1 || rg1[0].Slot != 11 || rg1[0].RLPBlockBytes != 60_000 {
		t.Fatalf("unexpected converted rg1: %+v", rg1)
	}
}
