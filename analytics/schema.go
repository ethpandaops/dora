package analytics

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"time"
)

const (
	// TableBlockMetrics is the columnar table name for per-block EL and PQ telemetry.
	TableBlockMetrics = "block_metrics"

	// ManifestFormatVersion identifies the JSON schema of <table>/manifest.json.
	ManifestFormatVersion = 1

	// DefaultFlushChunkSize is the slot span per freshly flushed L0 Parquet file (~51 min on mainnet).
	DefaultFlushChunkSize uint64 = 256

	// DefaultCompactTargetSlots is the slot window for compacted L1 Parquet files (65,536 slots = ~9 days on mainnet).
	DefaultCompactTargetSlots uint64 = 65536

	// DefaultRowGroupSize is the number of rows per Parquet row group inside every file
	// so HTTP Range reads only fetch ~30 KiB even from multi-megabyte compacted files.
	DefaultRowGroupSize = 1024

	// DefaultFlushInterval controls how often finalized L0 flushes, compaction, and GC run.
	DefaultFlushInterval = time.Minute

	// DefaultGCGracePeriod keeps superseded files on object storage after compaction so
	// active external DuckDB/ClickHouse/Dora readers never observe a mid-query 404.
	DefaultGCGracePeriod = 10 * time.Minute

	// DefaultMaxHotBlocks bounds the in-memory hot buffer when finality stalls.
	DefaultMaxHotBlocks = 8192

	// DefaultFooterCacheSize is the number of parsed Parquet footers kept in memory.
	DefaultFooterCacheSize = 512

	// DefaultRowGroupCacheSize is the number of decoded Parquet row groups kept in memory.
	DefaultRowGroupCacheSize = 256
)

// Row is implemented by any record type stored in a generic columnar analytics Table[T].
type Row interface {
	RowSlot() uint64
	RowUID() uint64
}

// BlockNumberRow is an optional interface for Row types that also track an EL block number
// so the table manifest can record exact min/max block numbers per Parquet file.
type BlockNumberRow interface {
	RowBlockNumber() uint64
}

// BlockMetricsRow is one columnar analytics record for an EL-indexed block.
// Captures general execution metrics alongside EIP-7934 sizing, EIP-7976 calldata floor,
// EIP-8141 frame/witness metrics, and inner signature precompile counts.
// New fields can be appended in future forks without migrating historical Parquet files.
type BlockMetricsRow struct {
	Slot                 uint64    `parquet:"slot,zstd" json:"slot"`
	Epoch                uint64    `parquet:"epoch,zstd" json:"epoch"`
	BlockUID             uint64    `parquet:"block_uid,zstd" json:"block_uid"`
	BlockNumber          uint64    `parquet:"block_number,zstd" json:"block_number"`
	Timestamp            uint64    `parquet:"timestamp,zstd" json:"timestamp"`
	BlockRoot            string    `parquet:"block_root,zstd" json:"block_root"`
	BlockHash            string    `parquet:"block_hash,zstd" json:"block_hash"`
	GasUsed              uint64    `parquet:"gas_used,zstd" json:"gas_used"`
	GasLimit             uint64    `parquet:"gas_limit,zstd" json:"gas_limit"`
	BaseFeePerGas        uint64    `parquet:"base_fee_per_gas,zstd" json:"base_fee_per_gas"`
	TxCount              uint32    `parquet:"tx_count,zstd" json:"tx_count"`
	BlobCount            uint32    `parquet:"blob_count,zstd" json:"blob_count"`
	TotalTxReceiptGas    uint64    `parquet:"total_tx_receipt_gas,zstd" json:"total_tx_receipt_gas"`
	RLPBlockBytes        uint64    `parquet:"rlp_block_bytes,zstd" json:"rlp_block_bytes"`
	TxBytes              uint64    `parquet:"tx_bytes,zstd" json:"tx_bytes"`
	FrameTxCount         uint32    `parquet:"frame_tx_count,zstd" json:"frame_tx_count"`
	FrameDataBytes       uint64    `parquet:"frame_data_bytes,zstd" json:"frame_data_bytes"`
	WitnessBytes         uint64    `parquet:"witness_bytes,zstd" json:"witness_bytes"`
	FloorBoundTxCount    uint32    `parquet:"floor_bound_tx_count,zstd" json:"floor_bound_tx_count"`
	FloorBoundGas        uint64    `parquet:"floor_bound_gas,zstd" json:"floor_bound_gas"`
	FrameFloorWasteGas   uint64    `parquet:"frame_floor_waste_gas,zstd" json:"frame_floor_waste_gas"`
	FrameSigSecp256k1    uint32    `parquet:"frame_sig_secp256k1,zstd" json:"frame_sig_secp256k1"`
	FrameSigP256         uint32    `parquet:"frame_sig_p256,zstd" json:"frame_sig_p256"`
	FrameSigArbitrary    uint32    `parquet:"frame_sig_arbitrary,zstd" json:"frame_sig_arbitrary"`
	InnerEcRecoverCalls  uint32    `parquet:"inner_ecrecover_calls,zstd" json:"inner_ecrecover_calls"`
	InnerEcRecoverTxs    uint32    `parquet:"inner_ecrecover_txs,zstd" json:"inner_ecrecover_txs"`
	InnerP256VerifyCalls uint32    `parquet:"inner_p256verify_calls,zstd" json:"inner_p256verify_calls"`
	InnerP256VerifyTxs   uint32    `parquet:"inner_p256verify_txs,zstd" json:"inner_p256verify_txs"`
	TracesAvailable      bool      `parquet:"traces_available,zstd" json:"traces_available"`
	MetaNetworkName      string    `parquet:"meta_network_name,optional,zstd" json:"meta_network_name,omitempty"`
	SlotStartDateTime    time.Time `parquet:"slot_start_date_time,timestamp(millisecond),optional,zstd" json:"slot_start_date_time,omitempty"`
}

func (r BlockMetricsRow) RowSlot() uint64        { return r.Slot }
func (r BlockMetricsRow) RowUID() uint64         { return r.BlockUID }
func (r BlockMetricsRow) RowBlockNumber() uint64 { return r.BlockNumber }

// DataFileMeta describes one strictly immutable Parquet data file tracked in manifest.json.
type DataFileMeta struct {
	FileID         string    `json:"file_id"`
	Table          string    `json:"table"`
	Level          int       `json:"level"` // 0 = flushed L0 file, 1 = compacted L1 file
	MinSlot        uint64    `json:"min_slot"`
	MaxSlot        uint64    `json:"max_slot"`
	ObjectKey      string    `json:"object_key"`
	RowCount       int       `json:"row_count"`
	RowGroups      int       `json:"row_groups"`
	SizeBytes      int64     `json:"size_bytes"`
	MinBlockNumber uint64    `json:"min_block_number,omitempty"`
	MaxBlockNumber uint64    `json:"max_block_number,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// BlockMetricsReader abstracts per-block execution analytics reads so API handlers
// stay decoupled from the concrete storage backend (Parquet Store or Xatu ClickHouse).
type BlockMetricsReader interface {
	GetBlockMetrics(ctx context.Context, slot uint64, blockUID uint64) (*BlockMetricsRow, error)
}

// PendingDelete tracks a superseded immutable Parquet file waiting for its GC grace window.
type PendingDelete struct {
	FileID      string    `json:"file_id,omitempty"`
	ObjectKey   string    `json:"object_key"`
	SizeBytes   int64     `json:"size_bytes,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	DeleteAfter time.Time `json:"delete_after"`
}

// TableManifest is the authoritative JSON manifest stored at <table>/manifest.json.
type TableManifest struct {
	FormatVersion  int             `json:"format_version"`
	Table          string          `json:"table"`
	Generation     uint64          `json:"generation"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Files          []DataFileMeta  `json:"files"`
	PendingDeletes []PendingDelete `json:"pending_deletes,omitempty"`
}

// ManifestPage is the paginated API view of a table's manifest and hot buffer state.
type ManifestPage struct {
	Engine             string         `json:"engine"`
	Table              string         `json:"table"`
	Prefix             string         `json:"prefix,omitempty"`
	ManifestKey        string         `json:"manifest_key"`
	Generation         uint64         `json:"generation"`
	FlushChunkSize     uint64         `json:"flush_chunk_size"`
	CompactTargetSlots uint64         `json:"compact_target_slots"`
	RowGroupSize       int            `json:"row_group_size"`
	HotBlocks          int            `json:"hot_blocks"`
	HotMinSlot         uint64         `json:"hot_min_slot,omitempty"`
	HotMaxSlot         uint64         `json:"hot_max_slot,omitempty"`
	TotalFiles         int            `json:"total_files"`
	L1Files            int            `json:"l1_files"`
	L0Files            int            `json:"l0_files"`
	TotalRows          int64          `json:"total_rows"`
	TotalBytes         int64          `json:"total_bytes"`
	ReturnedFiles      int            `json:"returned_files"`
	NextCursor         string         `json:"next_cursor,omitempty"`
	Files              []DataFileMeta `json:"files"`
}

// SnapshotDelta represents one atomic manifest commit in Iceberg-compatible form
// (strictly immutable added files and superseded removed files).
type SnapshotDelta struct {
	Table       string         `json:"table"`
	Generation  uint64         `json:"generation"`
	AddFiles    []DataFileMeta `json:"add_files,omitempty"`
	RemoveFiles []DataFileMeta `json:"remove_files,omitempty"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// CatalogPublisher is notified after every atomic manifest commit (flush or compaction).
// Implementations (such as an Apache Iceberg v2 static metadata writer or Iceberg REST /
// Cloudflare R2 Data Catalog committer) map SnapshotDelta directly to an Iceberg snapshot.
type CatalogPublisher interface {
	PublishSnapshot(ctx context.Context, delta SnapshotDelta) error
	Close() error
}

// ManifestObjectKey returns the object key for a table's persisted manifest.
func ManifestObjectKey(table string) string {
	return path.Join(table, "manifest.json")
}

// HotBufferObjectKey returns the object key for the shutdown hot-buffer checkpoint.
func HotBufferObjectKey(table string) string {
	return path.Join(table, "hot_buffer.parquet")
}

// NewDataFileKey generates a unique, strictly immutable object key for a Parquet file.
func NewDataFileKey(table string, level int, minSlot, maxSlot uint64) (fileID, objectKey string) {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	fileID = fmt.Sprintf("l%d_%010d_%010d_%s", level, minSlot, maxSlot, hex.EncodeToString(rnd[:]))
	objectKey = path.Join(table, "data", fileID+".parquet")
	return fileID, objectKey
}
