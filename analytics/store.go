package analytics

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
	dtypes "github.com/ethpandaops/dora/types"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/sirupsen/logrus"
)

// globalStore holds the process-wide columnar Parquet analytics store (nil when disabled).
var globalStore atomic.Pointer[Store]

// GetGlobalStore returns the active columnar Parquet analytics store, or nil when disabled.
// Safe for concurrent reads from indexers and HTTP handlers without locking.
func GetGlobalStore() *Store {
	return globalStore.Load()
}

// SetGlobalStore replaces the active global analytics store (intended for startup/shutdown and tests).
func SetGlobalStore(s *Store) {
	globalStore.Store(s)
}

// SlotFinalityFn returns all persisted finality records in [startSlot, endSlot] from
// the finalized slots table. Returning (nil, nil) disables finality filtering;
// returning an empty non-nil slice indicates no rows have been persisted for that range yet.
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

type chunkLoadCall struct {
	done chan struct{}
	rows []BlockMetricsRow
	err  error
}

// Store manages a two-tier columnar analytics pipeline:
//   - Hot tier: bounded in-memory buffer keyed by block_uid for live/unfinalized blocks.
//   - Cold tier: deterministic range-partitioned Zstd Parquet files on S3/local FS
//     (merged safely on partial-shutdown or late-backfill flushes), backed by an LRU
//     cache with per-chunk singleflight deduplication and generation anti-stomp protection.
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
	chunkGen      map[uint64]uint64

	loadMu   sync.Mutex
	inFlight map[uint64]*chunkLoadCall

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
	// Ensure hot buffer can hold at least two full chunks so a large chunkSize
	// never causes the open chunk to evict itself before flushing.
	if minHot := int(opts.ChunkSize * 2); minHot > 0 && opts.MaxHotBlocks < minHot {
		opts.MaxHotBlocks = minHot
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
		chunkGen:        make(map[uint64]uint64),
		inFlight:        make(map[uint64]*chunkLoadCall),
		chunkCache:      cache,
	}, nil
}

// InitGlobalStore initializes and starts the global analytics store according to cfg.
// When cfg.Enabled is false, GetGlobalStore() remains nil with zero overhead.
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

	SetGlobalStore(store)
	logger.WithFields(logrus.Fields{
		"engine":    backend.Engine(),
		"prefix":    backend.Prefix(),
		"chunkSize": store.chunkSize,
	}).Info("columnar parquet analytics store initialized")
	return nil
}

// StopGlobalStore flushes all finalized rows (including partial chunks) and closes the global store.
func StopGlobalStore() {
	store := globalStore.Swap(nil)
	if store == nil {
		return
	}
	store.Stop()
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

// LatestSlot returns the highest slot currently present in either the hot buffer
// or published Parquet chunks without allocating a full manifest.
func (s *Store) LatestSlot() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var latest uint64
	for slot := range s.hotBySlot {
		if slot > latest {
			latest = slot
		}
	}
	for _, meta := range s.flushedChunks {
		if meta.EndSlot > latest {
			latest = meta.EndSlot
		}
	}
	return latest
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

// Stop stops the background flusher, flushes all finalized rows (including partial
// open chunks so restarts do not leave holes), and closes the backend and publisher.
func (s *Store) Stop() {
	if s.cancel != nil {
		s.cancel()
		s.wg.Wait()
		s.cancel = nil
	}

	flushCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if _, err := s.FlushFinalizedPartial(flushCtx); err != nil {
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
		evicted := s.evictOldestHotLocked(len(s.hotByUID) - s.maxHotBlocks)
		if evicted > 0 {
			s.logger.WithFields(logrus.Fields{
				"evicted":      evicted,
				"maxHotBlocks": s.maxHotBlocks,
			}).Warn("analytics hot buffer exceeded maxHotBlocks; evicted oldest unflushed rows")
		}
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

func (s *Store) evictOldestHotLocked(excess int) int {
	if excess <= 0 || len(s.hotBySlot) == 0 {
		return 0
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
	return removed
}

// FlushFinalized writes every complete buffered chunk whose endSlot <= finalizedSlot
// to object storage as a Zstd-compressed Parquet file and evicts flushed rows.
func (s *Store) FlushFinalized(ctx context.Context) (int, error) {
	return s.flushFinalized(ctx, false)
}

// FlushFinalizedPartial writes all buffered rows whose Slot <= finalizedSlot,
// including partial open chunks (used on graceful shutdown to avoid leaving holes
// across restarts; later flushes merge cleanly with the partial file).
func (s *Store) FlushFinalizedPartial(ctx context.Context) (int, error) {
	return s.flushFinalized(ctx, true)
}

func (s *Store) flushFinalized(ctx context.Context, includePartial bool) (int, error) {
	if s.finalizedSlotFn == nil {
		return 0, nil
	}
	finalizedSlot := s.finalizedSlotFn()
	if finalizedSlot == 0 {
		return 0, nil
	}

	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	type chunkCandidate struct {
		chunkID uint64
		rows    []BlockMetricsRow
	}

	s.mu.RLock()
	byChunk := make(map[uint64][]BlockMetricsRow)
	for _, row := range s.hotByUID {
		chunkID := row.Slot / s.chunkSize
		endSlot := (chunkID+1)*s.chunkSize - 1
		if endSlot <= finalizedSlot || (includePartial && row.Slot <= finalizedSlot) {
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
		// A nil slice with nil error disables finality filtering (e.g. ReaderDb unavailable).
		if finalityRows != nil {
			canonicalUIDBySlot := make(map[uint64]uint64, len(finalityRows))
			missingSlot := make(map[uint64]bool)
			for _, fr := range finalityRows {
				switch fr.Status {
				case dbtypes.Canonical:
					if fr.BlockUid > 0 {
						canonicalUIDBySlot[fr.Slot] = fr.BlockUid
					}
				case dbtypes.Missing:
					missingSlot[fr.Slot] = true
				}
			}

			// Dora writes unfinalized pruned blocks to `slots` with Status=Orphaned until
			// finalization rewrites them as Canonical. Therefore, a block UID is only
			// provably orphaned when its slot already has a DIFFERENT Canonical block UID
			// or an explicit Missing row; otherwise defer the chunk so canonical blocks
			// are never silently dropped during finality lag.
			filtered := make([]BlockMetricsRow, 0, len(hotRows))
			for _, r := range hotRows {
				if canonUID, hasCanon := canonicalUIDBySlot[r.Slot]; hasCanon {
					if canonUID == r.BlockUID {
						filtered = append(filtered, r)
					}
					// Different canonical block won this slot -> provably orphaned.
					continue
				}
				if missingSlot[r.Slot] {
					// Slot finalized as missing -> provably orphaned.
					continue
				}
				// Neither Canonical nor Missing is persisted for r.Slot yet -> defer chunk.
				return false, nil
			}
			rowsToWrite = filtered
		}
	}

	// If every hot row in this chunk was provably superseded by another canonical/missing
	// block, evict them without writing an empty Parquet file.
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
		StartSlot:      startSlot,
		EndSlot:        endSlot,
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

	// Bump chunk generation and populate cache under lock so any concurrent loadChunk
	// that started before this write cannot overwrite the newer merged rows.
	s.mu.Lock()
	s.chunkGen[chunkID]++
	s.flushedChunks[chunkID] = meta
	s.chunkCache.Add(chunkID, merged)
	s.mu.Unlock()

	s.evictHotUIDs(hotRows)
	return true, nil
}

func (s *Store) evictHotUIDs(rows []BlockMetricsRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rows {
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

	// 2. Cold Parquet chunk lookup (LRU cache -> singleflight S3 GET warming chunkSize slots).
	rows, err := s.loadChunk(ctx, chunkID)
	if err != nil {
		if errors.Is(err, ErrObjectNotFound) {
			return nil, nil
		}
		return nil, err
	}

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
// merging cold Parquet chunks and the live hot buffer, capped at limit. Stops reading
// additional cold chunks once limit rows strictly below subsequent chunks are collected.
func (s *Store) QueryBlockMetricsRange(ctx context.Context, minSlot, maxSlot uint64, limit int) ([]BlockMetricsRow, error) {
	if maxSlot < minSlot {
		return []BlockMetricsRow{}, nil
	}
	if limit <= 0 {
		limit = 1000
	}

	startChunk := minSlot / s.chunkSize
	endChunk := maxSlot / s.chunkSize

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

	// Hot buffer entries for the requested window.
	hotByUID := make(map[uint64]BlockMetricsRow, len(hotMatches))
	for _, r := range hotMatches {
		hotByUID[r.BlockUID] = r
	}

	byUID := make(map[uint64]BlockMetricsRow, min(limit, 1024))
	for _, cid := range chunkIDs {
		// Early stop: chunks are disjoint and ascending in slot order, so once we
		// already have `limit` rows from earlier chunks (plus any hot rows strictly
		// inside those earlier chunks), later chunks cannot enter the top-limit slice.
		if len(byUID) >= limit {
			break
		}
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

	// Merge hot rows (hot overrides cold if both exist for the same BlockUID).
	for uid, r := range hotByUID {
		byUID[uid] = r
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

	// Deduplicate concurrent loads for the same chunkID.
	s.loadMu.Lock()
	if cached, ok := s.chunkCache.Get(chunkID); ok {
		s.loadMu.Unlock()
		return cached, nil
	}
	if call, ok := s.inFlight[chunkID]; ok {
		s.loadMu.Unlock()
		select {
		case <-call.done:
			return call.rows, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &chunkLoadCall{done: make(chan struct{})}
	s.inFlight[chunkID] = call
	s.loadMu.Unlock()

	// Snapshot chunk generation before I/O so we never stomp a concurrent flushOneChunk.
	s.mu.RLock()
	startGen := s.chunkGen[chunkID]
	s.mu.RUnlock()

	objectKey := ChunkObjectKey(TableBlockMetrics, chunkID, s.chunkSize)
	data, err := s.backend.Get(ctx, objectKey)
	var rows []BlockMetricsRow
	if err == nil {
		rows, err = DecodeBlockMetricsParquet(data)
		if err != nil {
			err = fmt.Errorf("decode parquet chunk %s: %w", objectKey, err)
		}
	}

	if err == nil {
		s.mu.Lock()
		if s.chunkGen[chunkID] == startGen {
			s.chunkCache.Add(chunkID, rows)
		} else if fresher, ok := s.chunkCache.Get(chunkID); ok {
			rows = fresher
		}
		s.mu.Unlock()
	}

	call.rows = rows
	call.err = err
	close(call.done)

	s.loadMu.Lock()
	delete(s.inFlight, chunkID)
	s.loadMu.Unlock()

	return rows, err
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
