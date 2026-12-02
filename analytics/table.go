package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/sirupsen/logrus"
)

const (
	// l0CompactBatchThreshold triggers compaction once this many L0 files accumulate
	// in a bucket (either inside an open window or after an L1 file already exists),
	// keeping cold read fan-out bounded without quadratic L1 rewrites during backfill.
	l0CompactBatchThreshold = 16

	// maxManifestCommitRetries bounds optimistic ETag compare-and-swap retries on manifest.json.
	maxManifestCommitRetries = 5

	// sharedLoadTimeout bounds detached singleflight S3 Range reads so one disconnecting
	// HTTP client never cancels in-flight reads shared by other callers.
	sharedLoadTimeout = 30 * time.Second

	// DefaultManifestPageLimit is the default number of data files returned per manifest page.
	DefaultManifestPageLimit = 200

	// MaxManifestPageLimit is the maximum number of data files returned per manifest page.
	MaxManifestPageLimit = 2000
)

// ErrInvalidCursor is returned when a manifest pagination cursor cannot be parsed.
var ErrInvalidCursor = errors.New("invalid analytics manifest cursor")

// ManifestCursor identifies an exact position in the deterministic file sort order
// (MinSlot, MaxSlot, Level, FileID) so paginated manifest walks never duplicate or loop.
type ManifestCursor struct {
	MinSlot uint64
	MaxSlot uint64
	Level   int
	FileID  string
}

// FormatManifestCursor serializes a file's sort key as an opaque pagination cursor.
func FormatManifestCursor(f DataFileMeta) string {
	return fmt.Sprintf("%d:%d:%d:%s", f.MinSlot, f.MaxSlot, f.Level, f.FileID)
}

// ParseManifestCursor decodes a pagination cursor produced by FormatManifestCursor.
func ParseManifestCursor(raw string) (ManifestCursor, error) {
	parts := strings.SplitN(raw, ":", 4)
	if len(parts) != 4 || parts[3] == "" {
		return ManifestCursor{}, fmt.Errorf("%w: %q", ErrInvalidCursor, raw)
	}
	minSlot, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return ManifestCursor{}, fmt.Errorf("%w: %q", ErrInvalidCursor, raw)
	}
	maxSlot, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return ManifestCursor{}, fmt.Errorf("%w: %q", ErrInvalidCursor, raw)
	}
	level, err := strconv.Atoi(parts[2])
	if err != nil {
		return ManifestCursor{}, fmt.Errorf("%w: %q", ErrInvalidCursor, raw)
	}
	return ManifestCursor{
		MinSlot: minSlot,
		MaxSlot: maxSlot,
		Level:   level,
		FileID:  parts[3],
	}, nil
}

func isFileAfterCursor(f DataFileMeta, c ManifestCursor) bool {
	if f.MinSlot != c.MinSlot {
		return f.MinSlot > c.MinSlot
	}
	if f.MaxSlot != c.MaxSlot {
		return f.MaxSlot > c.MaxSlot
	}
	if f.Level != c.Level {
		return f.Level > c.Level
	}
	return f.FileID > c.FileID
}

// TableOptions configures one generic LSM-compacted columnar Parquet Table[T].
type TableOptions struct {
	TableName          string
	FlushChunkSize     uint64
	CompactTargetSlots uint64
	RowGroupSize       int
	GCGracePeriod      time.Duration
	MaxHotBlocks       int
	FooterCacheSize    int
	RowGroupCacheSize  int
	FinalizedSlotFn    func() uint64
	SlotFinalityFn     SlotFinalityFn
	Publisher          CatalogPublisher
	Logger             logrus.FieldLogger
	NowFn              func() time.Time
}

type rgCacheKey struct {
	objectKey string
	rgIdx     int
}

type footerLoadCall struct {
	done   chan struct{}
	footer *ParquetFooter
	err    error
}

type rgLoadCall[T Row] struct {
	done chan struct{}
	rows []T
	err  error
}

// Table is a generic, mainnet-scale columnar Apache Parquet table backed by strictly
// immutable data files, an ETag-guarded manifest.json, background L0->L1 compaction,
// delayed garbage collection, and HTTP Range row-group pruning.
type Table[T Row] struct {
	backend            ObjectStore
	tableName          string
	flushChunkSize     uint64
	compactTargetSlots uint64
	rowGroupSize       int
	gcGracePeriod      time.Duration
	maxHotBlocks       int
	finalizedSlotFn    func() uint64
	slotFinalityFn     SlotFinalityFn
	logger             logrus.FieldLogger
	nowFn              func() time.Time

	mu           sync.RWMutex
	publisher    CatalogPublisher
	hotByUID     map[uint64]T
	hotSeq       map[uint64]uint64
	hotBySlot    map[uint64][]uint64
	nextSeq      uint64
	manifest     TableManifest
	manifestETag string
	fileIndex    map[string]DataFileMeta

	// writeMu serializes flushes, compactions, and GC manifest commits in-process.
	writeMu sync.Mutex

	footerLoadMu   sync.Mutex
	footerInFlight map[string]*footerLoadCall
	footerCache    *lru.Cache[string, *ParquetFooter]

	rgLoadMu   sync.Mutex
	rgInFlight map[rgCacheKey]*rgLoadCall[T]
	rgCache    *lru.Cache[rgCacheKey, []T]
}

// NewTable initializes a generic columnar Parquet Table[T] over backend.
func NewTable[T Row](backend ObjectStore, opts TableOptions) (*Table[T], error) {
	if backend == nil {
		return nil, errors.New("analytics object store backend is nil")
	}
	if opts.TableName == "" {
		return nil, errors.New("analytics table name is required")
	}
	if opts.FlushChunkSize == 0 {
		opts.FlushChunkSize = DefaultFlushChunkSize
	}
	if opts.CompactTargetSlots == 0 {
		opts.CompactTargetSlots = DefaultCompactTargetSlots
	}
	if opts.CompactTargetSlots < opts.FlushChunkSize {
		opts.CompactTargetSlots = opts.FlushChunkSize
	}
	// Align CompactTargetSlots up to an exact multiple of FlushChunkSize so L0 windows
	// never straddle L1 compaction bucket boundaries.
	if rem := opts.CompactTargetSlots % opts.FlushChunkSize; rem != 0 {
		opts.CompactTargetSlots += opts.FlushChunkSize - rem
	}
	if opts.RowGroupSize <= 0 {
		opts.RowGroupSize = DefaultRowGroupSize
	}
	if opts.GCGracePeriod < 0 {
		opts.GCGracePeriod = 0
	} else if opts.GCGracePeriod == 0 {
		opts.GCGracePeriod = DefaultGCGracePeriod
	}
	if opts.MaxHotBlocks <= 0 {
		opts.MaxHotBlocks = DefaultMaxHotBlocks
	}
	if minHot := int(opts.FlushChunkSize * 2); minHot > 0 && opts.MaxHotBlocks < minHot {
		opts.MaxHotBlocks = minHot
	}
	if opts.FooterCacheSize <= 0 {
		opts.FooterCacheSize = DefaultFooterCacheSize
	}
	if opts.RowGroupCacheSize <= 0 {
		opts.RowGroupCacheSize = DefaultRowGroupCacheSize
	}
	if opts.Logger == nil {
		opts.Logger = logrus.StandardLogger().WithField("module", "analytics").WithField("table", opts.TableName)
	}
	if opts.NowFn == nil {
		opts.NowFn = func() time.Time { return time.Now().UTC() }
	}

	footerCache, err := lru.New[string, *ParquetFooter](opts.FooterCacheSize)
	if err != nil {
		return nil, fmt.Errorf("init analytics footer cache: %w", err)
	}
	rgCache, err := lru.New[rgCacheKey, []T](opts.RowGroupCacheSize)
	if err != nil {
		return nil, fmt.Errorf("init analytics row-group cache: %w", err)
	}

	return &Table[T]{
		backend:            backend,
		tableName:          opts.TableName,
		flushChunkSize:     opts.FlushChunkSize,
		compactTargetSlots: opts.CompactTargetSlots,
		rowGroupSize:       opts.RowGroupSize,
		gcGracePeriod:      opts.GCGracePeriod,
		maxHotBlocks:       opts.MaxHotBlocks,
		finalizedSlotFn:    opts.FinalizedSlotFn,
		slotFinalityFn:     opts.SlotFinalityFn,
		publisher:          opts.Publisher,
		logger:             opts.Logger,
		nowFn:              opts.NowFn,
		hotByUID:           make(map[uint64]T),
		hotSeq:             make(map[uint64]uint64),
		hotBySlot:          make(map[uint64][]uint64),
		manifest: TableManifest{
			FormatVersion: ManifestFormatVersion,
			Table:         opts.TableName,
			Files:         []DataFileMeta{},
		},
		fileIndex:      make(map[string]DataFileMeta),
		footerInFlight: make(map[string]*footerLoadCall),
		footerCache:    footerCache,
		rgInFlight:     make(map[rgCacheKey]*rgLoadCall[T]),
		rgCache:        rgCache,
	}, nil
}

// SetCatalogPublisher registers an optional CatalogPublisher (e.g. Iceberg).
func (t *Table[T]) SetCatalogPublisher(pub CatalogPublisher) {
	t.mu.Lock()
	t.publisher = pub
	t.mu.Unlock()
}

// FlushChunkSize returns the L0 flush slot window size.
func (t *Table[T]) FlushChunkSize() uint64 {
	return t.flushChunkSize
}

// CompactTargetSlots returns the L1 compaction slot window size.
func (t *Table[T]) CompactTargetSlots() uint64 {
	return t.compactTargetSlots
}

// RowGroupSize returns the Parquet row-group size.
func (t *Table[T]) RowGroupSize() int {
	return t.rowGroupSize
}

// LoadManifest reads <table>/manifest.json in O(1) (1 GET, never LISTing the bucket).
func (t *Table[T]) LoadManifest(ctx context.Context) error {
	key := ManifestObjectKey(t.tableName)
	data, etag, err := t.backend.Get(ctx, key)
	if errors.Is(err, ErrObjectNotFound) {
		t.mu.Lock()
		t.manifest = TableManifest{
			FormatVersion: ManifestFormatVersion,
			Table:         t.tableName,
			Files:         []DataFileMeta{},
		}
		t.manifestETag = ""
		t.fileIndex = make(map[string]DataFileMeta)
		t.mu.Unlock()
		return nil
	}
	if err != nil {
		return fmt.Errorf("read analytics manifest %s: %w", key, err)
	}
	return t.applyManifestBytes(key, data, etag)
}

// RefreshManifest checks <table>/manifest.json with an ETag conditional GET and reloads
// the in-memory file index only when another writer changed the manifest.
func (t *Table[T]) RefreshManifest(ctx context.Context) (bool, error) {
	t.mu.RLock()
	knownETag := t.manifestETag
	t.mu.RUnlock()

	key := ManifestObjectKey(t.tableName)
	data, etag, changed, err := t.backend.GetIfChanged(ctx, key, knownETag)
	if errors.Is(err, ErrObjectNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("refresh analytics manifest %s: %w", key, err)
	}
	if !changed {
		return false, nil
	}
	if err := t.applyManifestBytes(key, data, etag); err != nil {
		return false, err
	}
	return true, nil
}

func (t *Table[T]) applyManifestBytes(key string, data []byte, etag string) error {
	var parsed TableManifest
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse analytics manifest %s: %w", key, err)
	}
	if parsed.FormatVersion != ManifestFormatVersion {
		return fmt.Errorf("unsupported analytics manifest format_version %d in %s", parsed.FormatVersion, key)
	}
	if parsed.Table == "" {
		parsed.Table = t.tableName
	}
	if parsed.Files == nil {
		parsed.Files = []DataFileMeta{}
	}
	sortDataFiles(parsed.Files)

	t.mu.Lock()
	t.manifest = parsed
	t.manifestETag = etag
	t.fileIndex = buildFileIndex(parsed)
	t.mu.Unlock()
	return nil
}

func buildFileIndex(m TableManifest) map[string]DataFileMeta {
	idx := make(map[string]DataFileMeta, len(m.Files)+len(m.PendingDeletes))
	// Include PendingDeletes first so active Files take precedence if ever duplicated,
	// preserving GCGracePeriod availability for in-flight HTTP Range readers.
	for _, pd := range m.PendingDeletes {
		if pd.FileID != "" && pd.SizeBytes > 0 {
			idx[pd.FileID] = DataFileMeta{
				FileID:    pd.FileID,
				Table:     m.Table,
				ObjectKey: pd.ObjectKey,
				SizeBytes: pd.SizeBytes,
				CreatedAt: pd.CreatedAt,
			}
		}
	}
	for _, f := range m.Files {
		idx[f.FileID] = f
	}
	return idx
}

// LookupFile resolves a FileID in O(1) across active manifest files and files awaiting
// delayed GC deletion (so active browser/external HTTP Range queries never 404 on compaction).
func (t *Table[T]) LookupFile(fileID string) (DataFileMeta, bool) {
	t.mu.RLock()
	meta, ok := t.fileIndex[fileID]
	t.mu.RUnlock()
	return meta, ok
}

// OpenFileRange streams [offset, offset+length) bytes directly from the underlying ObjectStore.
func (t *Table[T]) OpenFileRange(ctx context.Context, objectKey string, offset, length int64) (io.ReadCloser, error) {
	return t.backend.OpenRange(ctx, objectKey, offset, length)
}

// LatestColdSlot returns the highest slot committed to a cold Parquet file in manifest.json.
func (t *Table[T]) LatestColdSlot() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var latest uint64
	for _, f := range t.manifest.Files {
		if f.MaxSlot > latest {
			latest = f.MaxSlot
		}
	}
	return latest
}

// SaveHotBuffer checkpoints any remaining unfinalized/unflushed hot rows to
// <table>/hot_buffer.parquet on graceful shutdown so restarts never drop in-flight blocks.
func (t *Table[T]) SaveHotBuffer(ctx context.Context) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	t.mu.RLock()
	rows := make([]T, 0, len(t.hotByUID))
	for _, r := range t.hotByUID {
		rows = append(rows, r)
	}
	t.mu.RUnlock()

	key := HotBufferObjectKey(t.tableName)
	if len(rows) == 0 {
		_ = t.backend.Delete(ctx, key)
		return 0, nil
	}

	sortRows(rows)
	raw, _, err := EncodeParquet(rows, t.rowGroupSize)
	if err != nil {
		return 0, fmt.Errorf("encode hot buffer checkpoint %s: %w", key, err)
	}
	if _, err := t.backend.Put(ctx, key, raw, "application/vnd.apache.parquet"); err != nil {
		return 0, fmt.Errorf("put hot buffer checkpoint %s: %w", key, err)
	}
	return len(rows), nil
}

// LoadHotBuffer restores rows checkpointed by SaveHotBuffer on startup before live indexing starts.
func (t *Table[T]) LoadHotBuffer(ctx context.Context) (int, error) {
	key := HotBufferObjectKey(t.tableName)
	raw, _, err := t.backend.Get(ctx, key)
	if errors.Is(err, ErrObjectNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read hot buffer checkpoint %s: %w", key, err)
	}
	rows, err := DecodeParquet[T](raw)
	if err != nil {
		return 0, fmt.Errorf("decode hot buffer checkpoint %s: %w", key, err)
	}
	for _, r := range rows {
		t.Record(r)
	}
	// Remove consumed checkpoint so a later crash does not replay stale rows.
	_ = t.backend.Delete(ctx, key)
	return len(rows), nil
}

// LatestSlot returns the highest slot currently present in the hot buffer or manifest.
func (t *Table[T]) LatestSlot() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()

	var latest uint64
	for slot := range t.hotBySlot {
		if slot > latest {
			latest = slot
		}
	}
	for _, f := range t.manifest.Files {
		if f.MaxSlot > latest {
			latest = f.MaxSlot
		}
	}
	return latest
}

// Record inserts or updates a row in the bounded in-memory hot buffer.
func (t *Table[T]) Record(row T) {
	uid := row.RowUID()
	if uid == 0 {
		return
	}
	slot := row.RowSlot()

	t.mu.Lock()
	defer t.mu.Unlock()

	t.nextSeq++
	if prev, exists := t.hotByUID[uid]; exists {
		if prev.RowSlot() != slot {
			t.removeUIDFromSlotLocked(prev.RowSlot(), uid)
			t.hotBySlot[slot] = append(t.hotBySlot[slot], uid)
		}
		t.hotByUID[uid] = row
		t.hotSeq[uid] = t.nextSeq
		return
	}

	t.hotByUID[uid] = row
	t.hotSeq[uid] = t.nextSeq
	t.hotBySlot[slot] = append(t.hotBySlot[slot], uid)

	if len(t.hotByUID) > t.maxHotBlocks {
		evicted := t.evictOldestHotLocked(len(t.hotByUID) - t.maxHotBlocks)
		if evicted > 0 {
			t.logger.WithFields(logrus.Fields{
				"evicted":      evicted,
				"maxHotBlocks": t.maxHotBlocks,
			}).Warn("analytics hot buffer exceeded maxHotBlocks; evicted oldest unflushed rows")
		}
	}
}

func (t *Table[T]) removeUIDFromSlotLocked(slot, uid uint64) {
	uids := t.hotBySlot[slot]
	for i, existing := range uids {
		if existing == uid {
			uids = append(uids[:i], uids[i+1:]...)
			break
		}
	}
	if len(uids) == 0 {
		delete(t.hotBySlot, slot)
	} else {
		t.hotBySlot[slot] = uids
	}
}

func (t *Table[T]) evictOldestHotLocked(excess int) int {
	if excess <= 0 || len(t.hotBySlot) == 0 {
		return 0
	}
	slots := make([]uint64, 0, len(t.hotBySlot))
	for slot := range t.hotBySlot {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })

	removed := 0
	for _, slot := range slots {
		if removed >= excess {
			break
		}
		for _, uid := range t.hotBySlot[slot] {
			delete(t.hotByUID, uid)
			delete(t.hotSeq, uid)
			removed++
		}
		delete(t.hotBySlot, slot)
	}
	return removed
}

type hotSnap[T Row] struct {
	row T
	seq uint64
}

func (t *Table[T]) evictHotSnaps(snaps []hotSnap[T]) {
	if len(snaps) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range snaps {
		uid := s.row.RowUID()
		if curSeq, ok := t.hotSeq[uid]; ok && curSeq == s.seq {
			delete(t.hotByUID, uid)
			delete(t.hotSeq, uid)
			t.removeUIDFromSlotLocked(s.row.RowSlot(), uid)
		}
	}
}

// FlushFinalized writes every complete finalized L0 window to a new immutable Parquet file
// and commits manifest.json via ETag compare-and-swap.
func (t *Table[T]) FlushFinalized(ctx context.Context) (int, error) {
	return t.flushFinalized(ctx, false)
}

// FlushFinalizedPartial writes all buffered rows whose RowSlot() <= finalizedSlot,
// including partial open L0 windows (used on graceful shutdown so restarts never lose data;
// later compaction merges partial L0 files seamlessly into a single L1 file).
func (t *Table[T]) FlushFinalizedPartial(ctx context.Context) (int, error) {
	return t.flushFinalized(ctx, true)
}

func (t *Table[T]) flushFinalized(ctx context.Context, includePartial bool) (int, error) {
	if t.finalizedSlotFn == nil {
		return 0, nil
	}
	finalizedSlot := t.finalizedSlotFn()
	if finalizedSlot == 0 {
		return 0, nil
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	type windowCandidate struct {
		windowID uint64
		snaps    []hotSnap[T]
	}

	t.mu.RLock()
	byWindow := make(map[uint64][]hotSnap[T])
	for uid, row := range t.hotByUID {
		slot := row.RowSlot()
		windowID := slot / t.flushChunkSize
		endSlot := (windowID+1)*t.flushChunkSize - 1
		if endSlot <= finalizedSlot || (includePartial && slot <= finalizedSlot) {
			byWindow[windowID] = append(byWindow[windowID], hotSnap[T]{
				row: row,
				seq: t.hotSeq[uid],
			})
		}
	}
	t.mu.RUnlock()

	if len(byWindow) == 0 {
		return 0, nil
	}

	candidates := make([]windowCandidate, 0, len(byWindow))
	for wid, snaps := range byWindow {
		candidates = append(candidates, windowCandidate{windowID: wid, snaps: snaps})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].windowID < candidates[j].windowID })

	flushedCount := 0
	for _, cand := range candidates {
		if ctx.Err() != nil {
			return flushedCount, ctx.Err()
		}
		flushed, err := t.flushOneWindowLocked(ctx, cand.windowID, cand.snaps)
		if err != nil {
			return flushedCount, err
		}
		if flushed {
			flushedCount++
		}
	}
	return flushedCount, nil
}

func (t *Table[T]) flushOneWindowLocked(ctx context.Context, windowID uint64, snaps []hotSnap[T]) (bool, error) {
	minHotSlot := snaps[0].row.RowSlot()
	maxHotSlot := minHotSlot
	for _, s := range snaps[1:] {
		sl := s.row.RowSlot()
		if sl < minHotSlot {
			minHotSlot = sl
		}
		if sl > maxHotSlot {
			maxHotSlot = sl
		}
	}

	rowsToWrite := make([]T, 0, len(snaps))
	resolvedSnaps := make([]hotSnap[T], 0, len(snaps))
	deferredCount := 0

	if t.slotFinalityFn != nil {
		finalityRows, err := t.slotFinalityFn(ctx, minHotSlot, maxHotSlot)
		if err != nil {
			return false, fmt.Errorf("lookup slot finality for window %d [%d..%d]: %w", windowID, minHotSlot, maxHotSlot, err)
		}
		// A nil slice with nil error disables finality filtering (e.g. ReaderDb unavailable).
		if finalityRows != nil {
			canonicalUIDBySlot := make(map[uint64]uint64, len(finalityRows))
			missingSlot := make(map[uint64]bool)
			orphanedSlot := make(map[uint64]bool)
			for _, fr := range finalityRows {
				switch fr.Status {
				case dbtypes.Canonical:
					if fr.BlockUid > 0 {
						canonicalUIDBySlot[fr.Slot] = fr.BlockUid
					}
				case dbtypes.Missing:
					missingSlot[fr.Slot] = true
				case dbtypes.Orphaned:
					orphanedSlot[fr.Slot] = true
				}
			}

			// Evaluate finality row by row so one lagging slot never blocks resolved rows.
			// Because finalizedSlotFn returns EpochToSlot(lastFinalizedEpoch)-1 and Dora sets
			// lastFinalizedEpoch only AFTER committing the entire epoch to SQL, a finalized
			// slot with only Status=Orphaned (and no Canonical row) is a missed canonical slot
			// whose orphan row prevented InsertMissingSlot from writing a Missing row; treat
			// it as provably orphaned rather than deferring forever.
			for _, s := range snaps {
				slot := s.row.RowSlot()
				uid := s.row.RowUID()
				if canonUID, hasCanon := canonicalUIDBySlot[slot]; hasCanon {
					if canonUID == uid {
						rowsToWrite = append(rowsToWrite, s.row)
					}
					resolvedSnaps = append(resolvedSnaps, s)
					continue
				}
				if missingSlot[slot] || orphanedSlot[slot] {
					resolvedSnaps = append(resolvedSnaps, s)
					continue
				}
				// No row persisted in SQL for this slot yet (e.g. read-replica lag) -> defer only this row.
				deferredCount++
			}
		} else {
			for _, s := range snaps {
				rowsToWrite = append(rowsToWrite, s.row)
				resolvedSnaps = append(resolvedSnaps, s)
			}
		}
	} else {
		for _, s := range snaps {
			rowsToWrite = append(rowsToWrite, s.row)
			resolvedSnaps = append(resolvedSnaps, s)
		}
	}

	if deferredCount > 0 {
		t.logger.WithFields(logrus.Fields{
			"window":   windowID,
			"minSlot":  minHotSlot,
			"maxSlot":  maxHotSlot,
			"deferred": deferredCount,
			"resolved": len(resolvedSnaps),
		}).Debug("deferred analytics rows awaiting SQL slot finality persistence")
	}

	// If no canonical rows are ready to write, still evict any provably orphaned resolved rows.
	if len(rowsToWrite) == 0 {
		t.evictHotSnaps(resolvedSnaps)
		return false, nil
	}

	sortRows(rowsToWrite)
	minSlot := rowsToWrite[0].RowSlot()
	maxSlot := rowsToWrite[len(rowsToWrite)-1].RowSlot()
	minBlockNum, maxBlockNum := blockNumberBounds(rowsToWrite)

	parquetBytes, rgCount, err := EncodeParquet(rowsToWrite, t.rowGroupSize)
	if err != nil {
		return false, fmt.Errorf("encode L0 parquet [%d..%d]: %w", minSlot, maxSlot, err)
	}

	fileID, objectKey := NewDataFileKey(t.tableName, 0, minSlot, maxSlot)
	if _, err := t.backend.Put(ctx, objectKey, parquetBytes, "application/vnd.apache.parquet"); err != nil {
		return false, fmt.Errorf("put L0 parquet %s: %w", objectKey, err)
	}

	meta := DataFileMeta{
		FileID:         fileID,
		Table:          t.tableName,
		Level:          0,
		MinSlot:        minSlot,
		MaxSlot:        maxSlot,
		ObjectKey:      objectKey,
		RowCount:       len(rowsToWrite),
		RowGroups:      rgCount,
		SizeBytes:      int64(len(parquetBytes)),
		MinBlockNumber: minBlockNum,
		MaxBlockNumber: maxBlockNum,
		CreatedAt:      t.nowFn(),
	}

	if err := t.commitManifestLocked(ctx, []DataFileMeta{meta}, nil, nil, nil); err != nil {
		t.cleanupUncommittedFileLocked(ctx, objectKey, err)
		return false, fmt.Errorf("commit manifest for L0 file %s: %w", objectKey, err)
	}

	t.evictHotSnaps(resolvedSnaps)
	return true, nil
}

// cleanupUncommittedFileLocked deletes a newly uploaded Parquet file ONLY if we can prove
// it is not referenced by the live manifest (preventing dangling pointers if an S3 commit
// actually landed before a network error or 5xx response).
func (t *Table[T]) cleanupUncommittedFileLocked(ctx context.Context, objectKey string, commitErr error) {
	if errors.Is(commitErr, ErrPreconditionFailed) {
		_ = t.backend.Delete(ctx, objectKey)
		return
	}
	if reloadErr := t.LoadManifest(ctx); reloadErr != nil {
		// Ambiguous commit state and cannot verify manifest: leave object intact rather
		// than risking deletion of an already-committed file.
		return
	}
	t.mu.RLock()
	referenced := false
	for _, f := range t.manifest.Files {
		if f.ObjectKey == objectKey {
			referenced = true
			break
		}
	}
	t.mu.RUnlock()
	if !referenced {
		_ = t.backend.Delete(ctx, objectKey)
	}
}

// Compact merges L0 Parquet files into larger, multi-row-group immutable L1 Parquet files
// per compactTargetSlots window. Never overwrites or deletes existing files if any input
// fails to read or decode; continues compacting later buckets if one bucket fails; and
// schedules superseded files for delayed GC after gcGracePeriod.
func (t *Table[T]) Compact(ctx context.Context) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	var finalizedSlot uint64
	if t.finalizedSlotFn != nil {
		finalizedSlot = t.finalizedSlotFn()
	}

	t.mu.RLock()
	filesCopy := make([]DataFileMeta, len(t.manifest.Files))
	copy(filesCopy, t.manifest.Files)
	t.mu.RUnlock()

	if len(filesCopy) == 0 {
		return 0, nil
	}

	type bucket struct {
		id      uint64
		files   []DataFileMeta
		l0Count int
		hasL1   bool
	}

	byBucket := make(map[uint64]*bucket)
	for _, f := range filesCopy {
		bid := f.MinSlot / t.compactTargetSlots
		b := byBucket[bid]
		if b == nil {
			b = &bucket{id: bid}
			byBucket[bid] = b
		}
		b.files = append(b.files, f)
		if f.Level == 0 {
			b.l0Count++
		} else {
			b.hasL1 = true
		}
	}

	eligible := make([]*bucket, 0)
	for _, b := range byBucket {
		if b.l0Count == 0 {
			continue
		}
		bucketEnd := (b.id+1)*t.compactTargetSlots - 1
		windowClosed := finalizedSlot > 0 && bucketEnd <= finalizedSlot
		// Compact a closed bucket in one shot when no L1 exists yet; once an L1 exists
		// (or while the bucket is still open), batch up to l0CompactBatchThreshold L0 files
		// before rewriting L1 so trickle backfills never cause quadratic L1 rewrites.
		if (!b.hasL1 && windowClosed && b.l0Count >= 2) || b.l0Count >= l0CompactBatchThreshold {
			eligible = append(eligible, b)
		}
	}

	if len(eligible) == 0 {
		return 0, nil
	}

	sort.Slice(eligible, func(i, j int) bool { return eligible[i].id < eligible[j].id })

	compacted := 0
	var errs []error
	for _, b := range eligible {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		didCompact, err := t.compactBucketLocked(ctx, b.files)
		if err != nil {
			t.logger.WithError(err).WithField("bucket", b.id).Warn("analytics compaction failed for bucket; continuing with remaining buckets")
			errs = append(errs, err)
			continue
		}
		if didCompact {
			compacted++
		}
	}
	return compacted, errors.Join(errs...)
}

func (t *Table[T]) compactBucketLocked(ctx context.Context, files []DataFileMeta) (bool, error) {
	// Read oldest -> newest so newer files deterministically win on duplicate RowUID().
	ordered := make([]DataFileMeta, len(files))
	copy(ordered, files)
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].CreatedAt.Equal(ordered[j].CreatedAt) {
			return ordered[i].CreatedAt.Before(ordered[j].CreatedAt)
		}
		if ordered[i].Level != ordered[j].Level {
			return ordered[i].Level < ordered[j].Level
		}
		return ordered[i].FileID < ordered[j].FileID
	})

	mergedByUID := make(map[uint64]T)
	for _, f := range ordered {
		raw, _, err := t.backend.Get(ctx, f.ObjectKey)
		if err != nil {
			return false, fmt.Errorf("compact read %s: %w", f.ObjectKey, err)
		}
		rows, err := DecodeParquet[T](raw)
		if err != nil {
			// Abort this bucket cleanly: NEVER overwrite or drop existing files on decode failure.
			return false, fmt.Errorf("compact decode %s: %w", f.ObjectKey, err)
		}
		for _, r := range rows {
			mergedByUID[r.RowUID()] = r
		}
	}

	if len(mergedByUID) == 0 {
		return false, nil
	}

	merged := make([]T, 0, len(mergedByUID))
	for _, r := range mergedByUID {
		merged = append(merged, r)
	}
	sortRows(merged)

	minSlot := merged[0].RowSlot()
	maxSlot := merged[len(merged)-1].RowSlot()
	minBlockNum, maxBlockNum := blockNumberBounds(merged)

	parquetBytes, rgCount, err := EncodeParquet(merged, t.rowGroupSize)
	if err != nil {
		return false, fmt.Errorf("encode compacted L1 parquet [%d..%d]: %w", minSlot, maxSlot, err)
	}

	fileID, objectKey := NewDataFileKey(t.tableName, 1, minSlot, maxSlot)
	if _, err := t.backend.Put(ctx, objectKey, parquetBytes, "application/vnd.apache.parquet"); err != nil {
		return false, fmt.Errorf("put compacted L1 parquet %s: %w", objectKey, err)
	}

	now := t.nowFn()
	l1Meta := DataFileMeta{
		FileID:         fileID,
		Table:          t.tableName,
		Level:          1,
		MinSlot:        minSlot,
		MaxSlot:        maxSlot,
		ObjectKey:      objectKey,
		RowCount:       len(merged),
		RowGroups:      rgCount,
		SizeBytes:      int64(len(parquetBytes)),
		MinBlockNumber: minBlockNum,
		MaxBlockNumber: maxBlockNum,
		CreatedAt:      now,
	}

	deleteAfter := now.Add(t.gcGracePeriod)
	pendingDeletes := make([]PendingDelete, len(ordered))
	for i, old := range ordered {
		pendingDeletes[i] = PendingDelete{
			FileID:      old.FileID,
			ObjectKey:   old.ObjectKey,
			SizeBytes:   old.SizeBytes,
			CreatedAt:   old.CreatedAt,
			DeleteAfter: deleteAfter,
		}
	}

	if err := t.commitManifestLocked(ctx, []DataFileMeta{l1Meta}, ordered, pendingDeletes, nil); err != nil {
		t.cleanupUncommittedFileLocked(ctx, objectKey, err)
		return false, fmt.Errorf("commit manifest for compacted L1 file %s: %w", objectKey, err)
	}

	return true, nil
}

// RunGC deletes superseded Parquet files whose GC grace period has elapsed and prunes
// them from manifest.json.
func (t *Table[T]) RunGC(ctx context.Context) (int, error) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	now := t.nowFn()
	t.mu.RLock()
	activeKeys := make(map[string]struct{}, len(t.manifest.Files))
	for _, f := range t.manifest.Files {
		activeKeys[f.ObjectKey] = struct{}{}
	}
	var due []PendingDelete
	for _, pd := range t.manifest.PendingDeletes {
		if !pd.DeleteAfter.After(now) {
			due = append(due, pd)
		}
	}
	t.mu.RUnlock()

	if len(due) == 0 {
		return 0, nil
	}

	deletedKeys := make([]string, 0, len(due))
	for _, pd := range due {
		if ctx.Err() != nil {
			break
		}
		if _, stillActive := activeKeys[pd.ObjectKey]; stillActive {
			deletedKeys = append(deletedKeys, pd.ObjectKey)
			continue
		}
		if err := t.backend.Delete(ctx, pd.ObjectKey); err != nil {
			t.logger.WithError(err).WithField("key", pd.ObjectKey).Warn("failed to delete superseded analytics parquet file during GC")
			continue
		}
		deletedKeys = append(deletedKeys, pd.ObjectKey)
	}

	if len(deletedKeys) == 0 {
		return 0, nil
	}

	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := t.commitManifestLocked(commitCtx, nil, nil, nil, deletedKeys); err != nil {
		return len(deletedKeys), fmt.Errorf("commit manifest after GC: %w", err)
	}
	return len(deletedKeys), nil
}

func (t *Table[T]) commitManifestLocked(
	ctx context.Context,
	addFiles []DataFileMeta,
	removeFiles []DataFileMeta,
	addDeletes []PendingDelete,
	removeDeleteKeys []string,
) error {
	removeFileSet := make(map[string]struct{}, len(removeFiles))
	for _, rf := range removeFiles {
		removeFileSet[rf.ObjectKey] = struct{}{}
	}
	removeDelSet := make(map[string]struct{}, len(removeDeleteKeys))
	for _, dk := range removeDeleteKeys {
		removeDelSet[dk] = struct{}{}
	}

	manifestKey := ManifestObjectKey(t.tableName)

	for attempt := 0; attempt < maxManifestCommitRetries; attempt++ {
		t.mu.RLock()
		next := cloneManifest(t.manifest)
		expectedETag := t.manifestETag
		pub := t.publisher
		t.mu.RUnlock()

		keptFiles := make([]DataFileMeta, 0, len(next.Files)+len(addFiles))
		existingKeys := make(map[string]struct{}, len(next.Files))
		for _, f := range next.Files {
			if _, rm := removeFileSet[f.ObjectKey]; rm {
				continue
			}
			keptFiles = append(keptFiles, f)
			existingKeys[f.ObjectKey] = struct{}{}
		}
		for _, af := range addFiles {
			if _, exists := existingKeys[af.ObjectKey]; !exists {
				keptFiles = append(keptFiles, af)
				existingKeys[af.ObjectKey] = struct{}{}
			}
		}
		sortDataFiles(keptFiles)
		next.Files = keptFiles

		keptDeletes := make([]PendingDelete, 0, len(next.PendingDeletes)+len(addDeletes))
		existingDelKeys := make(map[string]struct{}, len(next.PendingDeletes))
		for _, pd := range next.PendingDeletes {
			if _, rm := removeDelSet[pd.ObjectKey]; rm {
				continue
			}
			keptDeletes = append(keptDeletes, pd)
			existingDelKeys[pd.ObjectKey] = struct{}{}
		}
		for _, ad := range addDeletes {
			if _, exists := existingDelKeys[ad.ObjectKey]; !exists {
				keptDeletes = append(keptDeletes, ad)
				existingDelKeys[ad.ObjectKey] = struct{}{}
			}
		}
		next.PendingDeletes = keptDeletes

		next.FormatVersion = ManifestFormatVersion
		next.Table = t.tableName
		next.Generation++
		next.UpdatedAt = t.nowFn()

		payload, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("marshal analytics manifest: %w", err)
		}

		newETag, err := t.backend.PutIfMatch(ctx, manifestKey, payload, "application/json", expectedETag)
		if errors.Is(err, ErrPreconditionFailed) {
			if reloadErr := t.LoadManifest(ctx); reloadErr != nil {
				return fmt.Errorf("reload analytics manifest after ETag conflict: %w", reloadErr)
			}
			continue
		}
		if err != nil {
			return err
		}

		t.mu.Lock()
		t.manifest = next
		t.manifestETag = newETag
		t.fileIndex = buildFileIndex(next)
		t.mu.Unlock()

		if pub != nil && (len(addFiles) > 0 || len(removeFiles) > 0) {
			delta := SnapshotDelta{
				Table:       t.tableName,
				Generation:  next.Generation,
				AddFiles:    append([]DataFileMeta(nil), addFiles...),
				RemoveFiles: append([]DataFileMeta(nil), removeFiles...),
				UpdatedAt:   next.UpdatedAt,
			}
			if pubErr := pub.PublishSnapshot(ctx, delta); pubErr != nil {
				t.logger.WithError(pubErr).WithField("generation", next.Generation).Warn("catalog publisher failed for analytics snapshot")
			}
		}
		return nil
	}

	return fmt.Errorf("analytics manifest commit failed after %d ETag conflict retries: %w", maxManifestCommitRetries, ErrPreconditionFailed)
}

// Get returns the single row matching (slot, uid), checking the O(1) hot buffer first,
// then pruning cold Parquet files and row groups via HTTP Range reads. Returns (nil, nil) if absent.
func (t *Table[T]) Get(ctx context.Context, slot uint64, uid uint64) (*T, error) {
	return t.getWithRetry(ctx, slot, uid, true)
}

func (t *Table[T]) getWithRetry(ctx context.Context, slot uint64, uid uint64, allowRefresh bool) (*T, error) {
	// 1. Hot buffer lookup (O(1), zero I/O).
	t.mu.RLock()
	if uid > 0 {
		if row, ok := t.hotByUID[uid]; ok {
			t.mu.RUnlock()
			return &row, nil
		}
	} else if uids := t.hotBySlot[slot]; len(uids) > 0 {
		row := t.hotByUID[uids[0]]
		t.mu.RUnlock()
		return &row, nil
	}

	var candidates []DataFileMeta
	for _, f := range t.manifest.Files {
		if f.MinSlot <= slot && slot <= f.MaxSlot {
			candidates = append(candidates, f)
		}
	}
	t.mu.RUnlock()

	if len(candidates) == 0 {
		return nil, nil
	}

	// Prefer newest files first if multiple files overlap the requested slot.
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.After(candidates[j].CreatedAt)
		}
		if candidates[i].Level != candidates[j].Level {
			return candidates[i].Level > candidates[j].Level
		}
		return candidates[i].FileID > candidates[j].FileID
	})

	for _, file := range candidates {
		rows, err := t.readFileSlotRange(ctx, file, slot, slot)
		if err != nil {
			if errors.Is(err, ErrObjectNotFound) && allowRefresh {
				if changed, refErr := t.RefreshManifest(ctx); refErr == nil && changed {
					return t.getWithRetry(ctx, slot, uid, false)
				}
			}
			return nil, err
		}
		for i := range rows {
			if rows[i].RowSlot() == slot && (uid == 0 || rows[i].RowUID() == uid) {
				found := rows[i]
				return &found, nil
			}
		}
	}
	return nil, nil
}

// QueryRange returns rows in [minSlot, maxSlot] sorted by (RowSlot, RowUID), merging cold
// Parquet row groups (fetched via HTTP Range) and the live hot buffer, capped at limit.
func (t *Table[T]) QueryRange(ctx context.Context, minSlot, maxSlot uint64, limit int) ([]T, error) {
	return t.queryRangeWithRetry(ctx, minSlot, maxSlot, limit, true)
}

type stampedRow[T Row] struct {
	row       T
	createdAt time.Time
	fileID    string
}

func (t *Table[T]) queryRangeWithRetry(ctx context.Context, minSlot, maxSlot uint64, limit int, allowRefresh bool) ([]T, error) {
	if maxSlot < minSlot {
		return []T{}, nil
	}
	if limit <= 0 {
		limit = 1000
	}

	t.mu.RLock()
	var files []DataFileMeta
	for _, f := range t.manifest.Files {
		if f.MaxSlot >= minSlot && f.MinSlot <= maxSlot {
			files = append(files, f)
		}
	}
	hotMatches := make([]T, 0)
	for slot, uids := range t.hotBySlot {
		if slot < minSlot || slot > maxSlot {
			continue
		}
		for _, uid := range uids {
			if row, ok := t.hotByUID[uid]; ok {
				hotMatches = append(hotMatches, row)
			}
		}
	}
	t.mu.RUnlock()

	sortDataFiles(files)

	hotByUID := make(map[uint64]T, len(hotMatches))
	for _, r := range hotMatches {
		hotByUID[r.RowUID()] = r
	}

	byUID := make(map[uint64]stampedRow[T], min(limit, 1024))
	for _, file := range files {
		if hasLimitStrictlyBelowStamped(byUID, hotByUID, limit, file.MinSlot) {
			break
		}
		rows, err := t.readFileSlotRange(ctx, file, minSlot, maxSlot)
		if err != nil {
			if errors.Is(err, ErrObjectNotFound) && allowRefresh {
				if changed, refErr := t.RefreshManifest(ctx); refErr == nil && changed {
					return t.queryRangeWithRetry(ctx, minSlot, maxSlot, limit, false)
				}
			}
			return nil, err
		}
		for _, r := range rows {
			uid := r.RowUID()
			prev, exists := byUID[uid]
			if !exists || file.CreatedAt.After(prev.createdAt) ||
				(file.CreatedAt.Equal(prev.createdAt) && file.FileID > prev.fileID) {
				byUID[uid] = stampedRow[T]{row: r, createdAt: file.CreatedAt, fileID: file.FileID}
			}
		}
	}

	// Hot buffer overrides cold files if both contain the same RowUID.
	merged := make(map[uint64]T, len(byUID)+len(hotByUID))
	for uid, sr := range byUID {
		merged[uid] = sr.row
	}
	for uid, r := range hotByUID {
		merged[uid] = r
	}

	result := make([]T, 0, len(merged))
	for _, r := range merged {
		result = append(result, r)
	}
	sortRows(result)
	if len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

func hasLimitStrictlyBelowStamped[T Row](cold map[uint64]stampedRow[T], hot map[uint64]T, limit int, thresholdSlot uint64) bool {
	if len(cold)+len(hot) < limit {
		return false
	}
	count := 0
	for uid, sr := range cold {
		if _, inHot := hot[uid]; inHot {
			continue
		}
		if sr.row.RowSlot() < thresholdSlot {
			count++
			if count >= limit {
				return true
			}
		}
	}
	for _, r := range hot {
		if r.RowSlot() < thresholdSlot {
			count++
			if count >= limit {
				return true
			}
		}
	}
	return false
}

func (t *Table[T]) readFileSlotRange(ctx context.Context, file DataFileMeta, minSlot, maxSlot uint64) ([]T, error) {
	footer, err := t.loadFooter(ctx, file)
	if err != nil {
		return nil, err
	}

	var matched []T
	for _, span := range footer.RowGroups {
		if span.HasSlot && (span.MaxSlot < minSlot || span.MinSlot > maxSlot) {
			continue
		}
		rows, err := t.loadRowGroup(ctx, file, footer, span.Index)
		if err != nil {
			return nil, err
		}
		idx := sort.Search(len(rows), func(i int) bool { return rows[i].RowSlot() >= minSlot })
		for i := idx; i < len(rows) && rows[i].RowSlot() <= maxSlot; i++ {
			matched = append(matched, rows[i])
		}
	}
	return matched, nil
}

func (t *Table[T]) loadFooter(ctx context.Context, file DataFileMeta) (*ParquetFooter, error) {
	if cached, ok := t.footerCache.Get(file.ObjectKey); ok {
		return cached, nil
	}

	t.footerLoadMu.Lock()
	if cached, ok := t.footerCache.Get(file.ObjectKey); ok {
		t.footerLoadMu.Unlock()
		return cached, nil
	}
	if call, ok := t.footerInFlight[file.ObjectKey]; ok {
		t.footerLoadMu.Unlock()
		select {
		case <-call.done:
			return call.footer, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &footerLoadCall{done: make(chan struct{})}
	t.footerInFlight[file.ObjectKey] = call
	t.footerLoadMu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("panic loading parquet footer %s: %v", file.ObjectKey, r)
			}
			close(call.done)
			t.footerLoadMu.Lock()
			delete(t.footerInFlight, file.ObjectKey)
			t.footerLoadMu.Unlock()
		}()

		ioCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedLoadTimeout)
		defer cancel()

		footer, err := ReadParquetFooter(ioCtx, t.backend, file.ObjectKey, file.SizeBytes)
		if err == nil {
			t.footerCache.Add(file.ObjectKey, footer)
		}
		call.footer = footer
		call.err = err
	}()

	select {
	case <-call.done:
		return call.footer, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *Table[T]) loadRowGroup(ctx context.Context, file DataFileMeta, footer *ParquetFooter, rgIdx int) ([]T, error) {
	key := rgCacheKey{objectKey: file.ObjectKey, rgIdx: rgIdx}
	if cached, ok := t.rgCache.Get(key); ok {
		return cached, nil
	}

	t.rgLoadMu.Lock()
	if cached, ok := t.rgCache.Get(key); ok {
		t.rgLoadMu.Unlock()
		return cached, nil
	}
	if call, ok := t.rgInFlight[key]; ok {
		t.rgLoadMu.Unlock()
		select {
		case <-call.done:
			return call.rows, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &rgLoadCall[T]{done: make(chan struct{})}
	t.rgInFlight[key] = call
	t.rgLoadMu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("panic loading parquet row group %d in %s: %v", rgIdx, file.ObjectKey, r)
			}
			close(call.done)
			t.rgLoadMu.Lock()
			delete(t.rgInFlight, key)
			t.rgLoadMu.Unlock()
		}()

		ioCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedLoadTimeout)
		defer cancel()

		rows, err := ReadParquetRowGroup[T](ioCtx, t.backend, file.ObjectKey, footer, rgIdx)
		if err == nil {
			// Files are strictly immutable so caching by (objectKey, rgIdx) never stomps.
			t.rgCache.Add(key, rows)
		}
		call.rows = rows
		call.err = err
	}()

	select {
	case <-call.done:
		return call.rows, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ManifestPage returns a paginated slice of the table's published Parquet files
// alongside global totals and hot-buffer summary. Passing an optional cursor
// resumes strictly after that file's sort key with zero duplicates or loops.
func (t *Table[T]) ManifestPage(minSlot, maxSlot *uint64, cursor *ManifestCursor, limit int) ManifestPage {
	if limit <= 0 {
		limit = DefaultManifestPageLimit
	}
	if limit > MaxManifestPageLimit {
		limit = MaxManifestPageLimit
	}

	t.mu.RLock()
	defer t.mu.RUnlock()

	var totalRows, totalBytes int64
	var l1Files, l0Files int
	matching := make([]DataFileMeta, 0, min(len(t.manifest.Files), limit+1))
	hasMore := false
	for _, f := range t.manifest.Files {
		totalRows += int64(f.RowCount)
		totalBytes += f.SizeBytes
		if f.Level == 1 {
			l1Files++
		} else {
			l0Files++
		}
		if minSlot != nil && f.MaxSlot < *minSlot {
			continue
		}
		if maxSlot != nil && f.MinSlot > *maxSlot {
			continue
		}
		if cursor != nil && !isFileAfterCursor(f, *cursor) {
			continue
		}
		if len(matching) < limit {
			matching = append(matching, f)
		} else {
			hasMore = true
		}
	}

	var nextCursor string
	if hasMore && len(matching) > 0 {
		nextCursor = FormatManifestCursor(matching[len(matching)-1])
	}

	var hotMin, hotMax uint64
	first := true
	for slot := range t.hotBySlot {
		if first || slot < hotMin {
			hotMin = slot
		}
		if first || slot > hotMax {
			hotMax = slot
		}
		first = false
	}

	return ManifestPage{
		Engine:             t.backend.Engine(),
		Table:              t.tableName,
		Prefix:             t.backend.Prefix(),
		ManifestKey:        ManifestObjectKey(t.tableName),
		Generation:         t.manifest.Generation,
		FlushChunkSize:     t.flushChunkSize,
		CompactTargetSlots: t.compactTargetSlots,
		RowGroupSize:       t.rowGroupSize,
		HotBlocks:          len(t.hotByUID),
		HotMinSlot:         hotMin,
		HotMaxSlot:         hotMax,
		TotalFiles:         len(t.manifest.Files),
		L1Files:            l1Files,
		L0Files:            l0Files,
		TotalRows:          totalRows,
		TotalBytes:         totalBytes,
		ReturnedFiles:      len(matching),
		NextCursor:         nextCursor,
		Files:              matching,
	}
}

// PendingDeleteCount returns the number of superseded files currently awaiting GC deletion.
func (t *Table[T]) PendingDeleteCount() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.manifest.PendingDeletes)
}

func sortRows[T Row](rows []T) {
	sort.Slice(rows, func(i, j int) bool {
		si, sj := rows[i].RowSlot(), rows[j].RowSlot()
		if si != sj {
			return si < sj
		}
		return rows[i].RowUID() < rows[j].RowUID()
	})
}

func sortDataFiles(files []DataFileMeta) {
	sort.Slice(files, func(i, j int) bool {
		if files[i].MinSlot != files[j].MinSlot {
			return files[i].MinSlot < files[j].MinSlot
		}
		if files[i].MaxSlot != files[j].MaxSlot {
			return files[i].MaxSlot < files[j].MaxSlot
		}
		if files[i].Level != files[j].Level {
			return files[i].Level < files[j].Level
		}
		return files[i].FileID < files[j].FileID
	})
}

func blockNumberBounds[T Row](rows []T) (minBN, maxBN uint64) {
	for _, r := range rows {
		bnr, ok := any(r).(BlockNumberRow)
		if !ok {
			return 0, 0
		}
		bn := bnr.RowBlockNumber()
		if bn == 0 {
			continue
		}
		if minBN == 0 || bn < minBN {
			minBN = bn
		}
		if bn > maxBN {
			maxBN = bn
		}
	}
	return minBN, maxBN
}

func cloneManifest(m TableManifest) TableManifest {
	out := m
	out.Files = make([]DataFileMeta, len(m.Files))
	copy(out.Files, m.Files)
	if len(m.PendingDeletes) > 0 {
		out.PendingDeletes = make([]PendingDelete, len(m.PendingDeletes))
		copy(out.PendingDeletes, m.PendingDeletes)
	}
	return out
}
