package analytics

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
	dtypes "github.com/ethpandaops/dora/types"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/sirupsen/logrus"
)

// GlobalStore is the process-wide columnar Parquet analytics store (nil when disabled).
var GlobalStore *Store

// SlotFinalityFn returns all persisted finality records in [startSlot, endSlot] from
// the finalized slots table. Returning a nil slice with nil error disables filtering.
type SlotFinalityFn func(ctx context.Context, startSlot, endSlot uint64) ([]dbtypes.SlotFinalityRow, error)

// StoreOptions configures callbacks and tuning parameters for a Store.
type StoreOptions struct {
	ChunkSize       uint64
	FlushInterval   time.Duration
	MaxHotBlocks    int
	ChunkCacheSize  int
	FinalizedSlotFn func() uint64
	SlotFinalityFn  SlotFinalityFn
	Publisher       CatalogPublisher
	Logger          logrus.FieldLogger
}

// Store manages a two-tier columnar analytics pipeline:
//   - Hot tier: bounded in-memory buffer keyed by block_uid for live/unfinalized blocks.
//   - Cold tier: immutable Zstd-compressed Parquet chunks on S3/local FS (one per slot window),
//     backed by an in-memory LRU cache so reading one chunk warms chunkSize slots at once.
type Store struct {
	backend         ObjectStore
	chunkSize       uint64
	flushInterval   time.Duration
	maxHotBlocks    int
	finalizedSlotFn func() uint64
	slotFinalityFn  SlotFinalityFn
	logger          logrus.FieldLogger

	mu            sync.RWMutex
	publisher     CatalogPublisher
	hotByUID      map[uint64]BlockMetricsRow
	hotBySlot     map[uint64][]uint64
	flushedChunks map[uint64]ChunkMeta

	chunkCache *lru.Cache[uint64, []BlockMetricsRow]

	flushMu sync.Mutex
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewStore creates a Store over the given ObjectStore.
func NewStore(backend ObjectStore, opts StoreOptions) (*Store, error) {
	if backend == nil {
		return nil, errors.New("analytics object store backend is nil")
	}
	if opts.ChunkSize == 0 {
		opts.ChunkSize = DefaultChunkSize
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.MaxHotBlocks <= 0 {
		opts.MaxHotBlocks = DefaultMaxHotBlocks
	}
	if opts.ChunkCacheSize <= 0 {
		opts.ChunkCacheSize = DefaultChunkCacheSize
	}
	if opts.Logger == nil {
		opts.Logger = logrus.StandardLogger().WithField("module", "analytics")
	}

	cache, err := lru.New[uint64, []BlockMetricsRow](opts.ChunkCacheSize)
	if err != nil {
		return nil, fmt.Errorf("init analytics chunk cache: %w", err)
	}

	return &Store{
		backend:         backend,
		chunkSize:       opts.ChunkSize,
		flushInterval:   opts.FlushInterval,
		maxHotBlocks:    opts.MaxHotBlocks,
		finalizedSlotFn: opts.FinalizedSlotFn,
		slotFinalityFn:  opts.SlotFinalityFn,
		publisher:       opts.Publisher,
		logger:          opts.Logger,
		hotByUID:        make(map[uint64]BlockMetricsRow),
		hotBySlot:       make(map[uint64][]uint64),
		flushedChunks:   make(map[uint64]ChunkMeta),
		chunkCache:      cache,
	}, nil
}

// InitGlobalStore initializes and starts GlobalStore according to cfg.
// When cfg.Enabled is false, GlobalStore remains nil with zero overhead.
func InitGlobalStore(
	ctx context.Context,
	cfg dtypes.AnalyticsConfig,
	fallbackS3 dtypes.S3BlockDBConfig,
	finalizedSlotFn func() uint64,
	slotFinalityFn SlotFinalityFn,
	logger logrus.FieldLogger,
) error {
	if !cfg.Enabled {
		return nil
	}

	engine := cfg.Engine
	if engine == "" {
		engine = "s3"
	}

	var backend ObjectStore
	var err error
	switch engine {
	case "s3":
		s3Cfg := ResolveS3Config(cfg.S3, fallbackS3)
		backend, err = NewS3Store(ctx, s3Cfg)
	case "local":
		backend, err = NewLocalStore(cfg.LocalPath)
	default:
		return fmt.Errorf("unsupported analytics engine %q (expected \"s3\" or \"local\")", engine)
	}
	if err != nil {
		return err
	}

	store, err := NewStore(backend, StoreOptions{
		ChunkSize:       cfg.ChunkSize,
		FlushInterval:   cfg.FlushInterval,
		MaxHotBlocks:    cfg.MaxHotBlocks,
		ChunkCacheSize:  cfg.ChunkCacheSize,
		FinalizedSlotFn: finalizedSlotFn,
		SlotFinalityFn:  slotFinalityFn,
		Logger:          logger,
	})
	if err != nil {
		_ = backend.Close()
		return err
	}

	if err := store.Start(ctx); err != nil {
		_ = backend.Close()
		return err
	}

	GlobalStore = store
	logger.WithFields(logrus.Fields{
		"engine":    backend.Engine(),
		"prefix":    backend.Prefix(),
		"chunkSize": store.chunkSize,
	}).Info("columnar parquet analytics store initialized")
	return nil
}

// StopGlobalStore flushes completed finalized chunks and closes GlobalStore.
func StopGlobalStore() {
	if GlobalStore == nil {
		return
	}
	GlobalStore.Stop()
	GlobalStore = nil
}

// SetCatalogPublisher registers an optional CatalogPublisher (e.g. Iceberg) to receive
// notifications whenever a finalized Parquet chunk is written.
func (s *Store) SetCatalogPublisher(pub CatalogPublisher) {
	s.mu.Lock()
	s.publisher = pub
	s.mu.Unlock()
}

// ChunkSize returns the configured number of slots per Parquet chunk.
func (s *Store) ChunkSize() uint64 {
	return s.chunkSize
}

// Start discovers existing Parquet chunks in object storage and launches the
// periodic finalized-chunk flusher.
func (s *Store) Start(ctx context.Context) error {
	discoverCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := s.discoverChunks(discoverCtx); err != nil {
		s.logger.WithError(err).Warn("failed to list existing analytics parquet chunks on startup")
	}

	runCtx, runCancel := context.WithCancel(ctx)
	s.cancel = runCancel
	s.wg.Add(1)
	go s.flushLoop(runCtx)
	return nil
}

// Stop stops the background flusher, performs one final flush of finalized chunks,
// and closes the backend and optional catalog publisher.
func (s *Store) Stop() {
	if s.cancel != nil {
		s.cancel()
		s.wg.Wait()
		s.cancel = nil
	}

	flushCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if _, err := s.FlushFinalized(flushCtx); err != nil {
		s.logger.WithError(err).Warn("final analytics parquet flush failed on shutdown")
	}
	cancel()

	s.mu.RLock()
	pub := s.publisher
	s.mu.RUnlock()
	if pub != nil {
		_ = pub.Close()
	}
	_ = s.backend.Close()
}

func (s *Store) discoverChunks(ctx context.Context) error {
	objects, err := s.backend.List(ctx, TableBlockMetrics+"/data")
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, obj := range objects {
		chunkID, startSlot, endSlot, ok := ParseChunkObjectKey(TableBlockMetrics, obj.Key, s.chunkSize)
		if !ok {
			continue
		}
		s.flushedChunks[chunkID] = ChunkMeta{
			Table:     TableBlockMetrics,
			ChunkID:   chunkID,
			StartSlot: startSlot,
			EndSlot:   endSlot,
			ObjectKey: obj.Key,
			SizeBytes: obj.Size,
			UpdatedAt: obj.LastModified,
		}
	}
	return nil
}

func (s *Store) flushLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			flushCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			flushed, err := s.FlushFinalized(flushCtx)
			cancel()
			if err != nil {
				s.logger.WithError(err).Warn("analytics parquet flush failed")
			} else if flushed > 0 {
				s.logger.WithField("chunks", flushed).Debug("flushed finalized analytics parquet chunks")
			}
		}
	}
}

// RecordBlockMetrics inserts or updates a block's telemetry row in the hot buffer.
func (s *Store) RecordBlockMetrics(row BlockMetricsRow) {
	if row.BlockUID == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if prev, exists := s.hotByUID[row.BlockUID]; exists {
		if prev.Slot != row.Slot {
			s.removeUIDFromSlotLocked(prev.Slot, row.BlockUID)
			s.hotBySlot[row.Slot] = append(s.hotBySlot[row.Slot], row.BlockUID)
		}
		s.hotByUID[row.BlockUID] = row
		return
	}

	s.hotByUID[row.BlockUID] = row
	s.hotBySlot[row.Slot] = append(s.hotBySlot[row.Slot], row.BlockUID)

	if len(s.hotByUID) > s.maxHotBlocks {
		s.evictOldestHotLocked(len(s.hotByUID) - s.maxHotBlocks)
	}
}

func (s *Store) removeUIDFromSlotLocked(slot, uid uint64) {
	uids := s.hotBySlot[slot]
	for i, existing := range uids {
		if existing == uid {
			uids = append(uids[:i], uids[i+1:]...)
			break
		}
	}
	if len(uids) == 0 {
		delete(s.hotBySlot, slot)
	} else {
		s.hotBySlot[slot] = uids
	}
}

func (s *Store) evictOldestHotLocked(excess int) {
	if excess <= 0 || len(s.hotBySlot) == 0 {
		return
	}
	slots := make([]uint64, 0, len(s.hotBySlot))
	for slot := range s.hotBySlot {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })

	removed := 0
	for _, slot := range slots {
		if removed >= excess {
			break
		}
		for _, uid := range s.hotBySlot[slot] {
			delete(s.hotByUID, uid)
			removed++
		}
		delete(s.hotBySlot, slot)
	}
}

// FlushFinalized writes every buffered chunk whose endSlot <= finalizedSlot to
// object storage as an immutable Zstd-compressed Parquet file, merging with any
// existing chunk for crash/restart safety, and evicts flushed rows from the hot buffer.
func (s *Store) FlushFinalized(ctx context.Context) (int, error) {
	if s.finalizedSlotFn == nil {
		return 0, nil
	}
	finalizedSlot := s.finalizedSlotFn()
	if finalizedSlot == 0 {
		return 0, nil
	}

	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	// Snapshot candidate chunks from the hot buffer.
	type chunkCandidate struct {
		chunkID uint64
		rows    []BlockMetricsRow
	}

	s.mu.RLock()
	byChunk := make(map[uint64][]BlockMetricsRow)
	for _, row := range s.hotByUID {
		chunkID := row.Slot / s.chunkSize
		endSlot := (chunkID+1)*s.chunkSize - 1
		if endSlot <= finalizedSlot {
			byChunk[chunkID] = append(byChunk[chunkID], row)
		}
	}
	s.mu.RUnlock()

	if len(byChunk) == 0 {
		return 0, nil
	}

	candidates := make([]chunkCandidate, 0, len(byChunk))
	for chunkID, rows := range byChunk {
		candidates = append(candidates, chunkCandidate{chunkID: chunkID, rows: rows})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].chunkID < candidates[j].chunkID })

	flushedCount := 0
	for _, cand := range candidates {
		flushed, err := s.flushOneChunk(ctx, cand.chunkID, cand.rows)
		if err != nil {
			return flushedCount, err
		}
		if flushed {
			flushedCount++
		}
	}
	return flushedCount, nil
}

func (s *Store) flushOneChunk(ctx context.Context, chunkID uint64, hotRows []BlockMetricsRow) (bool, error) {
	startSlot := chunkID * s.chunkSize
	endSlot := startSlot + s.chunkSize - 1
	rowsToWrite := hotRows
	if s.slotFinalityFn != nil {
		finalityRows, err := s.slotFinalityFn(ctx, startSlot, endSlot)
		if err != nil {
			return false, fmt.Errorf("lookup slot finality for chunk %d [%d..%d]: %w", chunkID, startSlot, endSlot, err)
		}
		statusByUID := make(map[uint64]dbtypes.SlotStatus, len(finalityRows))
		canonicalBySlot := make(map[uint64]uint64, len(finalityRows))
		slotPersisted := make(map[uint64]bool, len(finalityRows))
		for _, fr := range finalityRows {
			slotPersisted[fr.Slot] = true
			if fr.BlockUid > 0 {
				statusByUID[fr.BlockUid] = fr.Status
				if fr.Status == dbtypes.Canonical {
					canonicalBySlot[fr.Slot] = fr.BlockUid
				}
			}
		}

		filtered := make([]BlockMetricsRow, 0, len(hotRows))
		for _, r := range hotRows {
			if status, known := statusByUID[r.BlockUID]; known {
				if status == dbtypes.Canonical {
					filtered = append(filtered, r)
				}
				// Explicitly Orphaned or Missing -> exclude from immutable Parquet.
				continue
			}
			// If SQL has already persisted a different canonical block for this slot
			// (or explicitly recorded this slot as missing/orphaned), this blockUID was
			// reorged out -> safely exclude it.
			if canonUID, hasCanon := canonicalBySlot[r.Slot]; hasCanon && canonUID != r.BlockUID {
				continue
			}
			if slotPersisted[r.Slot] {
				continue
			}
			// Slot has not been persisted to the finalized slots table yet: defer the
			// entire chunk until SQL catches up so we never silently drop finalized blocks.
			return false, nil
		}
		rowsToWrite = filtered
	}

	// If every hot row in this finalized chunk was explicitly marked orphaned/missing,
	// evict them cleanly without writing an empty Parquet file.
	if len(rowsToWrite) == 0 {
		s.evictHotUIDs(hotRows)
		return false, nil
	}

	objectKey := ChunkObjectKey(TableBlockMetrics, chunkID, s.chunkSize)

	// Merge with an existing chunk file if one already exists (crash/restart/backfill safety).
	mergedByUID := make(map[uint64]BlockMetricsRow, len(rowsToWrite))
	if existingBytes, err := s.backend.Get(ctx, objectKey); err == nil && len(existingBytes) > 0 {
		if existingRows, decErr := DecodeBlockMetricsParquet(existingBytes); decErr == nil {
			for _, r := range existingRows {
				mergedByUID[r.BlockUID] = r
			}
		} else {
			s.logger.WithError(decErr).WithField("key", objectKey).Warn("failed to decode existing parquet chunk during merge, overwriting")
		}
	} else if err != nil && !errors.Is(err, ErrObjectNotFound) {
		return false, fmt.Errorf("read existing chunk %s: %w", objectKey, err)
	}

	for _, r := range rowsToWrite {
		mergedByUID[r.BlockUID] = r
	}

	merged := make([]BlockMetricsRow, 0, len(mergedByUID))
	var minBlockNum, maxBlockNum uint64
	for _, r := range mergedByUID {
		merged = append(merged, r)
		if minBlockNum == 0 || (r.BlockNumber > 0 && r.BlockNumber < minBlockNum) {
			minBlockNum = r.BlockNumber
		}
		if r.BlockNumber > maxBlockNum {
			maxBlockNum = r.BlockNumber
		}
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Slot != merged[j].Slot {
			return merged[i].Slot < merged[j].Slot
		}
		return merged[i].BlockUID < merged[j].BlockUID
	})

	parquetBytes, err := EncodeBlockMetricsParquet(merged)
	if err != nil {
		return false, fmt.Errorf("encode chunk %s: %w", objectKey, err)
	}

	if err := s.backend.Put(ctx, objectKey, parquetBytes, "application/vnd.apache.parquet"); err != nil {
		return false, fmt.Errorf("put chunk %s: %w", objectKey, err)
	}

	meta := ChunkMeta{
		Table:          TableBlockMetrics,
		ChunkID:        chunkID,
		StartSlot:      chunkID * s.chunkSize,
		EndSlot:        (chunkID+1)*s.chunkSize - 1,
		ObjectKey:      objectKey,
		RowCount:       len(merged),
		SizeBytes:      int64(len(parquetBytes)),
		MinBlockNumber: minBlockNum,
		MaxBlockNumber: maxBlockNum,
		UpdatedAt:      time.Now().UTC(),
	}

	s.mu.RLock()
	pub := s.publisher
	s.mu.RUnlock()
	if pub != nil {
		if err := pub.PublishChunk(ctx, meta); err != nil {
			s.logger.WithError(err).WithField("key", objectKey).Warn("catalog publisher failed for parquet chunk")
		}
	}

	s.chunkCache.Add(chunkID, merged)

	s.mu.Lock()
	s.flushedChunks[chunkID] = meta
	s.mu.Unlock()

	s.evictHotUIDs(hotRows)
	return true, nil
}

func (s *Store) evictHotUIDs(rows []BlockMetricsRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rows {
		// Only evict if the hot entry has not been replaced by a newer record.
		if current, ok := s.hotByUID[r.BlockUID]; ok && current == r {
			delete(s.hotByUID, r.BlockUID)
			s.removeUIDFromSlotLocked(r.Slot, r.BlockUID)
		}
	}
}

// GetBlockMetrics returns the BlockMetricsRow for a single block (hot buffer first,
// then LRU-cached cold Parquet chunk). Returns (nil, nil) if not indexed.
func (s *Store) GetBlockMetrics(ctx context.Context, slot uint64, blockUID uint64) (*BlockMetricsRow, error) {
	// 1. Hot buffer lookup (O(1), zero I/O).
	s.mu.RLock()
	if blockUID > 0 {
		if row, ok := s.hotByUID[blockUID]; ok {
			s.mu.RUnlock()
			return &row, nil
		}
	} else if uids := s.hotBySlot[slot]; len(uids) > 0 {
		row := s.hotByUID[uids[0]]
		s.mu.RUnlock()
		return &row, nil
	}
	chunkID := slot / s.chunkSize
	_, chunkKnown := s.flushedChunks[chunkID]
	s.mu.RUnlock()

	if !chunkKnown {
		return nil, nil
	}

	// 2. Cold Parquet chunk lookup (LRU cache -> single S3 GET warming chunkSize slots).
	rows, err := s.loadChunk(ctx, chunkID)
	if err != nil {
		if errors.Is(err, ErrObjectNotFound) {
			return nil, nil
		}
		return nil, err
	}

	// Binary search by slot, then match blockUID when specified.
	idx := sort.Search(len(rows), func(i int) bool { return rows[i].Slot >= slot })
	for i := idx; i < len(rows) && rows[i].Slot == slot; i++ {
		if blockUID == 0 || rows[i].BlockUID == blockUID {
			row := rows[i]
			return &row, nil
		}
	}
	return nil, nil
}

// QueryBlockMetricsRange returns rows in [minSlot, maxSlot] sorted by (Slot, BlockUID),
// merging cold Parquet chunks and the live hot buffer, capped at limit.
func (s *Store) QueryBlockMetricsRange(ctx context.Context, minSlot, maxSlot uint64, limit int) ([]BlockMetricsRow, error) {
	if maxSlot < minSlot {
		return []BlockMetricsRow{}, nil
	}
	if limit <= 0 {
		limit = 1000
	}

	startChunk := minSlot / s.chunkSize
	endChunk := maxSlot / s.chunkSize

	// Snapshot known cold chunk IDs and matching hot rows under a single read lock.
	s.mu.RLock()
	var chunkIDs []uint64
	for cid := range s.flushedChunks {
		if cid >= startChunk && cid <= endChunk {
			chunkIDs = append(chunkIDs, cid)
		}
	}
	hotMatches := make([]BlockMetricsRow, 0)
	for slot, uids := range s.hotBySlot {
		if slot < minSlot || slot > maxSlot {
			continue
		}
		for _, uid := range uids {
			if row, ok := s.hotByUID[uid]; ok {
				hotMatches = append(hotMatches, row)
			}
		}
	}
	s.mu.RUnlock()

	sort.Slice(chunkIDs, func(i, j int) bool { return chunkIDs[i] < chunkIDs[j] })

	byUID := make(map[uint64]BlockMetricsRow)
	for _, cid := range chunkIDs {
		rows, err := s.loadChunk(ctx, cid)
		if err != nil {
			if errors.Is(err, ErrObjectNotFound) {
				continue
			}
			return nil, err
		}
		idx := sort.Search(len(rows), func(i int) bool { return rows[i].Slot >= minSlot })
		for i := idx; i < len(rows) && rows[i].Slot <= maxSlot; i++ {
			byUID[rows[i].BlockUID] = rows[i]
		}
	}

	// Hot buffer overrides cold entries if both exist.
	for _, r := range hotMatches {
		byUID[r.BlockUID] = r
	}

	result := make([]BlockMetricsRow, 0, len(byUID))
	for _, r := range byUID {
		result = append(result, r)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Slot != result[j].Slot {
			return result[i].Slot < result[j].Slot
		}
		return result[i].BlockUID < result[j].BlockUID
	})
	if len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

func (s *Store) loadChunk(ctx context.Context, chunkID uint64) ([]BlockMetricsRow, error) {
	if cached, ok := s.chunkCache.Get(chunkID); ok {
		return cached, nil
	}

	objectKey := ChunkObjectKey(TableBlockMetrics, chunkID, s.chunkSize)
	data, err := s.backend.Get(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	rows, err := DecodeBlockMetricsParquet(data)
	if err != nil {
		return nil, fmt.Errorf("decode parquet chunk %s: %w", objectKey, err)
	}
	s.chunkCache.Add(chunkID, rows)
	return rows, nil
}

// Manifest returns the current manifest of published Parquet chunks and hot-tier stats.
func (s *Store) Manifest() Manifest {
	s.mu.RLock()
	defer s.mu.RUnlock()

	chunks := make([]ChunkMeta, 0, len(s.flushedChunks))
	var totalBytes int64
	for _, meta := range s.flushedChunks {
		chunks = append(chunks, meta)
		totalBytes += meta.SizeBytes
	}
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].ChunkID < chunks[j].ChunkID })

	var hotMin, hotMax uint64
	first := true
	for slot := range s.hotBySlot {
		if first || slot < hotMin {
			hotMin = slot
		}
		if first || slot > hotMax {
			hotMax = slot
		}
		first = false
	}

	return Manifest{
		Engine:     s.backend.Engine(),
		Table:      TableBlockMetrics,
		Prefix:     s.backend.Prefix(),
		ChunkSize:  s.chunkSize,
		HotBlocks:  len(s.hotByUID),
		HotMinSlot: hotMin,
		HotMaxSlot: hotMax,
		ChunkCount: len(chunks),
		TotalBytes: totalBytes,
		Chunks:     chunks,
	}
}
