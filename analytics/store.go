package analytics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
	dtypes "github.com/ethpandaops/dora/types"
	"github.com/sirupsen/logrus"
)

// globalStore holds the process-wide columnar Parquet analytics store (nil when disabled).
var globalStore atomic.Pointer[Store]

// GetGlobalStore returns the active columnar Parquet analytics store, or nil when disabled.
// Safe for concurrent reads from indexers and HTTP handlers without locking.
func GetGlobalStore() *Store {
	return globalStore.Load()
}

// GetGlobalMetricsReader returns the active BlockMetricsReader (or nil when disabled).
func GetGlobalMetricsReader() BlockMetricsReader {
	store := globalStore.Load()
	if store == nil {
		return nil
	}
	return store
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
	ChunkSize          uint64
	CompactTargetSlots uint64
	RowGroupSize       int
	FlushInterval      time.Duration
	GCGracePeriod      time.Duration
	MaxHotBlocks       int
	FooterCacheSize    int
	ChunkCacheSize     int
	FinalizedSlotFn    func() uint64
	SlotFinalityFn     SlotFinalityFn
	Publisher          CatalogPublisher
	Logger             logrus.FieldLogger
	NowFn              func() time.Time
}

// Store coordinates Dora's columnar Parquet analytics tables and background maintenance
// (L0 finalization flushes, L0->L1 compaction, and delayed GC of superseded files).
type Store struct {
	backend       ObjectStore
	flushInterval time.Duration
	logger        logrus.FieldLogger

	// Blocks stores per-block EL/PQ telemetry in block_metrics/.
	// Additional columnar tables (e.g. transactions, blobs, validators) can be added here.
	Blocks *Table[BlockMetricsRow]

	mu        sync.RWMutex
	publisher CatalogPublisher

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewStore creates a Store over the given ObjectStore.
func NewStore(backend ObjectStore, opts StoreOptions) (*Store, error) {
	if backend == nil {
		return nil, errors.New("analytics object store backend is nil")
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.Logger == nil {
		opts.Logger = logrus.StandardLogger().WithField("module", "analytics")
	}

	blocks, err := NewTable[BlockMetricsRow](backend, TableOptions{
		TableName:          TableBlockMetrics,
		FlushChunkSize:     opts.ChunkSize,
		CompactTargetSlots: opts.CompactTargetSlots,
		RowGroupSize:       opts.RowGroupSize,
		GCGracePeriod:      opts.GCGracePeriod,
		MaxHotBlocks:       opts.MaxHotBlocks,
		FooterCacheSize:    opts.FooterCacheSize,
		RowGroupCacheSize:  opts.ChunkCacheSize,
		FinalizedSlotFn:    opts.FinalizedSlotFn,
		SlotFinalityFn:     opts.SlotFinalityFn,
		Publisher:          opts.Publisher,
		Logger:             opts.Logger.WithField("table", TableBlockMetrics),
		NowFn:              opts.NowFn,
	})
	if err != nil {
		return nil, err
	}

	return &Store{
		backend:       backend,
		flushInterval: opts.FlushInterval,
		logger:        opts.Logger,
		Blocks:        blocks,
		publisher:     opts.Publisher,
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
		ChunkSize:          cfg.ChunkSize,
		CompactTargetSlots: cfg.CompactTargetSlots,
		RowGroupSize:       cfg.RowGroupSize,
		FlushInterval:      cfg.FlushInterval,
		GCGracePeriod:      cfg.GCGracePeriod,
		MaxHotBlocks:       cfg.MaxHotBlocks,
		FooterCacheSize:    cfg.FooterCacheSize,
		ChunkCacheSize:     cfg.ChunkCacheSize,
		FinalizedSlotFn:    finalizedSlotFn,
		SlotFinalityFn:     slotFinalityFn,
		Logger:             logger,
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
		"engine":             backend.Engine(),
		"prefix":             backend.Prefix(),
		"flushChunkSize":     store.Blocks.FlushChunkSize(),
		"compactTargetSlots": store.Blocks.CompactTargetSlots(),
		"rowGroupSize":       store.Blocks.RowGroupSize(),
	}).Info("columnar parquet analytics store initialized")
	return nil
}

// StopGlobalStore flushes all finalized rows (including partial windows) and closes the global store.
func StopGlobalStore() {
	store := globalStore.Swap(nil)
	if store == nil {
		return
	}
	store.Stop()
}

// SetCatalogPublisher registers an optional CatalogPublisher (e.g. Iceberg) across tables.
func (s *Store) SetCatalogPublisher(pub CatalogPublisher) {
	s.mu.Lock()
	s.publisher = pub
	s.mu.Unlock()
	s.Blocks.SetCatalogPublisher(pub)
}

// ChunkSize returns the configured L0 flush slot window size.
func (s *Store) ChunkSize() uint64 {
	return s.Blocks.FlushChunkSize()
}

// LatestSlot returns the highest slot currently present in either the hot buffer or manifest.
func (s *Store) LatestSlot() uint64 {
	return s.Blocks.LatestSlot()
}

// LatestColdSlot returns the highest slot durably committed in manifest.json.
func (s *Store) LatestColdSlot() uint64 {
	return s.Blocks.LatestColdSlot()
}

// LookupBlockMetricsFile resolves a FileID in O(1) across active and grace-period files.
func (s *Store) LookupBlockMetricsFile(fileID string) (DataFileMeta, bool) {
	return s.Blocks.LookupFile(fileID)
}

// OpenBlockMetricsFileRange streams [offset, offset+length) bytes directly from object storage.
func (s *Store) OpenBlockMetricsFileRange(ctx context.Context, objectKey string, offset, length int64) (io.ReadCloser, error) {
	return s.Blocks.OpenFileRange(ctx, objectKey, offset, length)
}

// Start loads the persisted table manifest in O(1) (1 GET, no bucket LIST), restores any
// hot-buffer checkpoint from a prior graceful shutdown, and launches the maintenance loop.
// Fails closed if an existing manifest cannot be read or parsed so startup never wipes history.
func (s *Store) Start(ctx context.Context) error {
	loadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := s.Blocks.LoadManifest(loadCtx); err != nil {
		return fmt.Errorf("load analytics table manifest on startup: %w", err)
	}
	if restored, err := s.Blocks.LoadHotBuffer(loadCtx); err != nil {
		s.logger.WithError(err).Warn("failed to restore analytics hot buffer checkpoint on startup")
	} else if restored > 0 {
		s.logger.WithField("rows", restored).Info("restored analytics hot buffer checkpoint")
	}

	runCtx, runCancel := context.WithCancel(ctx)
	s.cancel = runCancel
	s.wg.Add(1)
	go s.maintenanceLoop(runCtx)
	return nil
}

// Stop halts background maintenance, flushes all finalized rows (including partial open
// windows), checkpoints remaining unfinalized hot rows so restarts lose zero blocks,
// and closes the publisher and object store backend.
func (s *Store) Stop() {
	if s.cancel != nil {
		s.cancel()
		s.wg.Wait()
		s.cancel = nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if _, err := s.Blocks.FlushFinalizedPartial(shutdownCtx); err != nil {
		s.logger.WithError(err).Warn("final analytics parquet flush failed on shutdown")
	}
	if saved, err := s.Blocks.SaveHotBuffer(shutdownCtx); err != nil {
		s.logger.WithError(err).Warn("failed to checkpoint analytics hot buffer on shutdown")
	} else if saved > 0 {
		s.logger.WithField("rows", saved).Info("checkpointed unfinalized analytics hot buffer for restart")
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

func (s *Store) maintenanceLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			if _, err := s.Blocks.RefreshManifest(tickCtx); err != nil {
				s.logger.WithError(err).Warn("analytics manifest refresh failed")
			}

			flushed, err := s.Blocks.FlushFinalized(tickCtx)
			if err != nil {
				s.logger.WithError(err).Warn("analytics parquet flush failed")
			} else if flushed > 0 {
				s.logger.WithField("files", flushed).Debug("flushed finalized analytics L0 parquet files")
			}

			compacted, err := s.Blocks.Compact(tickCtx)
			if err != nil {
				s.logger.WithError(err).Warn("analytics parquet compaction failed")
			} else if compacted > 0 {
				s.logger.WithField("windows", compacted).Debug("compacted analytics L0 parquet files into L1")
			}

			deleted, err := s.Blocks.RunGC(tickCtx)
			if err != nil {
				s.logger.WithError(err).Warn("analytics parquet GC failed")
			} else if deleted > 0 {
				s.logger.WithField("deleted", deleted).Debug("garbage-collected superseded analytics parquet files")
			}
			cancel()
		}
	}
}

// RecordBlockMetrics inserts or updates a block's telemetry row in the hot buffer.
func (s *Store) RecordBlockMetrics(row BlockMetricsRow) {
	s.Blocks.Record(row)
}

// FlushFinalized flushes all complete finalized L0 windows to immutable Parquet files.
func (s *Store) FlushFinalized(ctx context.Context) (int, error) {
	return s.Blocks.FlushFinalized(ctx)
}

// FlushFinalizedPartial flushes all finalized hot rows including partial open windows.
func (s *Store) FlushFinalizedPartial(ctx context.Context) (int, error) {
	return s.Blocks.FlushFinalizedPartial(ctx)
}

// Compact merges eligible L0 Parquet files into compacted multi-row-group L1 files.
func (s *Store) Compact(ctx context.Context) (int, error) {
	return s.Blocks.Compact(ctx)
}

// RunGC deletes superseded Parquet files whose GC grace period has elapsed.
func (s *Store) RunGC(ctx context.Context) (int, error) {
	return s.Blocks.RunGC(ctx)
}

// GetBlockMetrics returns the BlockMetricsRow for a single block (hot buffer first,
// then HTTP Range row-group read on cold Parquet files). Returns (nil, nil) if absent.
func (s *Store) GetBlockMetrics(ctx context.Context, slot uint64, blockUID uint64) (*BlockMetricsRow, error) {
	return s.Blocks.Get(ctx, slot, blockUID)
}

// QueryBlockMetricsRange returns rows in [minSlot, maxSlot] sorted by (Slot, BlockUID),
// merging cold Parquet row groups and the live hot buffer, capped at limit.
func (s *Store) QueryBlockMetricsRange(ctx context.Context, minSlot, maxSlot uint64, limit int) ([]BlockMetricsRow, error) {
	return s.Blocks.QueryRange(ctx, minSlot, maxSlot, limit)
}

// ManifestPage returns a paginated view of the block_metrics manifest and hot-buffer state.
func (s *Store) ManifestPage(minSlot, maxSlot *uint64, cursor *ManifestCursor, limit int) ManifestPage {
	return s.Blocks.ManifestPage(minSlot, maxSlot, cursor, limit)
}
