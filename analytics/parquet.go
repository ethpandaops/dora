package analytics

import (
	"bytes"
	"fmt"
	"io"
	"sort"

	"github.com/parquet-go/parquet-go"
)

// EncodeBlockMetricsParquet encodes rows into a deterministic, Zstd-compressed
// Apache Parquet file sorted by (Slot, BlockUID).
func EncodeBlockMetricsParquet(rows []BlockMetricsRow) ([]byte, error) {
	sorted := make([]BlockMetricsRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Slot != sorted[j].Slot {
			return sorted[i].Slot < sorted[j].Slot
		}
		return sorted[i].BlockUID < sorted[j].BlockUID
	})

	var buf bytes.Buffer
	writer := parquet.NewGenericWriter[BlockMetricsRow](&buf)
	if len(sorted) > 0 {
		if _, err := writer.Write(sorted); err != nil {
			return nil, fmt.Errorf("write parquet rows: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close parquet writer: %w", err)
	}
	return buf.Bytes(), nil
}

// DecodeBlockMetricsParquet reads all BlockMetricsRow records from an Apache Parquet payload.
func DecodeBlockMetricsParquet(data []byte) ([]BlockMetricsRow, error) {
	if len(data) == 0 {
		return nil, nil
	}

	reader := parquet.NewGenericReader[BlockMetricsRow](bytes.NewReader(data))
	defer reader.Close()

	numRows := int(reader.NumRows())
	if numRows == 0 {
		return []BlockMetricsRow{}, nil
	}

	rows := make([]BlockMetricsRow, 0, numRows)
	batch := make([]BlockMetricsRow, min(numRows, 1024))
	for {
		n, err := reader.Read(batch)
		if n > 0 {
			rows = append(rows, batch[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read parquet rows: %w", err)
		}
	}
	return rows, nil
}
