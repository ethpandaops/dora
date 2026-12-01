package analytics

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	// TableBlockMetrics is the columnar table name for per-block EL and PQ telemetry.
	TableBlockMetrics = "block_metrics"

	// DefaultChunkSize is the default number of slots per immutable Parquet chunk (32 epochs).
	DefaultChunkSize uint64 = 1024

	// DefaultFlushInterval is how often completed finalized chunks are flushed to object storage.
	DefaultFlushInterval = time.Minute

	// DefaultMaxHotBlocks bounds the in-memory hot buffer when finality stalls.
	DefaultMaxHotBlocks = 8192

	// DefaultChunkCacheSize is the number of decoded Parquet chunks cached in memory for reads.
	DefaultChunkCacheSize = 64
)

// BlockMetricsRow is one columnar analytics record for an EL-indexed block.
// It captures general execution metrics alongside EIP-7934 block sizing, EIP-7976
// calldata floor telemetry, EIP-8141 frame/witness metrics, and inner signature
// precompile counts. Schema evolution is native in Parquet/Iceberg (new fields can
// be appended without migrating historical files).
type BlockMetricsRow struct {
	Slot                 uint64 `parquet:"slot,zstd" json:"slot"`
	Epoch                uint64 `parquet:"epoch,zstd" json:"epoch"`
	BlockUID             uint64 `parquet:"block_uid,zstd" json:"block_uid"`
	BlockNumber          uint64 `parquet:"block_number,zstd" json:"block_number"`
	Timestamp            uint64 `parquet:"timestamp,zstd" json:"timestamp"`
	BlockRoot            string `parquet:"block_root,zstd" json:"block_root"`
	BlockHash            string `parquet:"block_hash,zstd" json:"block_hash"`
	GasUsed              uint64 `parquet:"gas_used,zstd" json:"gas_used"`
	GasLimit             uint64 `parquet:"gas_limit,zstd" json:"gas_limit"`
	BaseFeePerGas        uint64 `parquet:"base_fee_per_gas,zstd" json:"base_fee_per_gas"`
	TxCount              uint32 `parquet:"tx_count,zstd" json:"tx_count"`
	BlobCount            uint32 `parquet:"blob_count,zstd" json:"blob_count"`
	TotalTxReceiptGas    uint64 `parquet:"total_tx_receipt_gas,zstd" json:"total_tx_receipt_gas"`
	RLPBlockBytes        uint64 `parquet:"rlp_block_bytes,zstd" json:"rlp_block_bytes"`
	TxBytes              uint64 `parquet:"tx_bytes,zstd" json:"tx_bytes"`
	FrameTxCount         uint32 `parquet:"frame_tx_count,zstd" json:"frame_tx_count"`
	FrameDataBytes       uint64 `parquet:"frame_data_bytes,zstd" json:"frame_data_bytes"`
	WitnessBytes         uint64 `parquet:"witness_bytes,zstd" json:"witness_bytes"`
	FloorBoundTxCount    uint32 `parquet:"floor_bound_tx_count,zstd" json:"floor_bound_tx_count"`
	FloorBoundGas        uint64 `parquet:"floor_bound_gas,zstd" json:"floor_bound_gas"`
	FrameFloorWasteGas   uint64 `parquet:"frame_floor_waste_gas,zstd" json:"frame_floor_waste_gas"`
	FrameSigSecp256k1    uint32 `parquet:"frame_sig_secp256k1,zstd" json:"frame_sig_secp256k1"`
	FrameSigP256         uint32 `parquet:"frame_sig_p256,zstd" json:"frame_sig_p256"`
	FrameSigArbitrary    uint32 `parquet:"frame_sig_arbitrary,zstd" json:"frame_sig_arbitrary"`
	InnerEcRecoverCalls  uint32 `parquet:"inner_ecrecover_calls,zstd" json:"inner_ecrecover_calls"`
	InnerEcRecoverTxs    uint32 `parquet:"inner_ecrecover_txs,zstd" json:"inner_ecrecover_txs"`
	InnerP256VerifyCalls uint32 `parquet:"inner_p256verify_calls,zstd" json:"inner_p256verify_calls"`
	InnerP256VerifyTxs   uint32 `parquet:"inner_p256verify_txs,zstd" json:"inner_p256verify_txs"`
	TracesAvailable      bool   `parquet:"traces_available,zstd" json:"traces_available"`
}

// ChunkMeta describes one published Parquet data file for a finalized slot window.
type ChunkMeta struct {
	Table          string    `json:"table"`
	ChunkID        uint64    `json:"chunk_id"`
	StartSlot      uint64    `json:"start_slot"`
	EndSlot        uint64    `json:"end_slot"`
	ObjectKey      string    `json:"object_key"`
	RowCount       int       `json:"row_count"`
	SizeBytes      int64     `json:"size_bytes"`
	MinBlockNumber uint64    `json:"min_block_number,omitempty"`
	MaxBlockNumber uint64    `json:"max_block_number,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Manifest summarizes the published Parquet files and live hot buffer state.
type Manifest struct {
	Engine     string      `json:"engine"`
	Table      string      `json:"table"`
	Prefix     string      `json:"prefix,omitempty"`
	ChunkSize  uint64      `json:"chunk_size"`
	HotBlocks  int         `json:"hot_blocks"`
	HotMinSlot uint64      `json:"hot_min_slot,omitempty"`
	HotMaxSlot uint64      `json:"hot_max_slot,omitempty"`
	ChunkCount int         `json:"chunk_count"`
	TotalBytes int64       `json:"total_bytes"`
	Chunks     []ChunkMeta `json:"chunks"`
}

// CatalogPublisher is invoked whenever an immutable Parquet chunk is written to
// object storage. Implementations (such as an Apache Iceberg v2 static metadata
// writer or Iceberg REST Catalog committer) can register the Parquet file in a
// table snapshot without coupling the Parquet store to a specific catalog backend.
type CatalogPublisher interface {
	PublishChunk(ctx context.Context, meta ChunkMeta) error
	Close() error
}

// ChunkObjectKey returns the deterministic relative object key for a slot window Parquet chunk.
func ChunkObjectKey(table string, chunkID, chunkSize uint64) string {
	startSlot := chunkID * chunkSize
	endSlot := startSlot + chunkSize - 1
	return path.Join(table, "data", fmt.Sprintf("slot_%010d_%010d.parquet", startSlot, endSlot))
}

// ParseChunkObjectKey parses a relative Parquet chunk key produced by ChunkObjectKey.
func ParseChunkObjectKey(table, key string, chunkSize uint64) (chunkID, startSlot, endSlot uint64, ok bool) {
	if chunkSize == 0 {
		return 0, 0, 0, false
	}
	prefix := path.Join(table, "data") + "/"
	cleanKey := strings.TrimPrefix(key, "/")
	if !strings.HasPrefix(cleanKey, prefix) {
		return 0, 0, 0, false
	}
	base := strings.TrimPrefix(cleanKey, prefix)
	if !strings.HasPrefix(base, "slot_") || !strings.HasSuffix(base, ".parquet") {
		return 0, 0, 0, false
	}
	stem := strings.TrimSuffix(strings.TrimPrefix(base, "slot_"), ".parquet")
	parts := strings.Split(stem, "_")
	if len(parts) != 2 {
		return 0, 0, 0, false
	}
	start, err1 := strconv.ParseUint(parts[0], 10, 64)
	end, err2 := strconv.ParseUint(parts[1], 10, 64)
	if err1 != nil || err2 != nil || end < start {
		return 0, 0, 0, false
	}
	if start%chunkSize != 0 || end-start+1 != chunkSize {
		return 0, 0, 0, false
	}
	return start / chunkSize, start, end, true
}
