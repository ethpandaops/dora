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
	toWrite := rows
	if !isBlockMetricsSorted(rows) {
		toWrite = make([]BlockMetricsRow, len(rows))
		copy(toWrite, rows)
		sort.Slice(toWrite, func(i, j int) bool {
			if toWrite[i].Slot != toWrite[j].Slot {
				return toWrite[i].Slot < toWrite[j].Slot
			}
			return toWrite[i].BlockUID < toWrite[j].BlockUID
		})
	}

	var buf bytes.Buffer
	writer := parquet.NewGenericWriter[BlockMetricsRow](&buf)
	if len(toWrite) > 0 {
		if _, err := writer.Write(toWrite); err != nil {
			return nil, fmt.Errorf("write parquet rows: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("close parquet writer: %w", err)
	}
	return buf.Bytes(), nil
}

func isBlockMetricsSorted(rows []BlockMetricsRow) bool {
	for i := 1; i < len(rows); i++ {
		if rows[i].Slot < rows[i-1].Slot ||
			(rows[i].Slot == rows[i-1].Slot && rows[i].BlockUID < rows[i-1].BlockUID) {
			return false
		}
	}
	return true
}

// DecodeBlockMetricsParquet reads all BlockMetricsRow records from an Apache Parquet payload.
// Opens via parquet.OpenFile and guards against panics on corrupt or schema-incompatible files.
func DecodeBlockMetricsParquet(data []byte) (rows []BlockMetricsRow, err error) {
	if len(data) == 0 {
		return nil, nil
	}

	defer func() {
		if r := recover(); r != nil {
			rows = nil
			err = fmt.Errorf("corrupt or incompatible parquet payload: %v", r)
		}
	}()

	pf, openErr := parquet.OpenFile(bytes.NewReader(data), int64(len(data)))
	if openErr != nil {
		return nil, fmt.Errorf("open parquet file: %w", openErr)
	}

	reader := parquet.NewGenericReader[BlockMetricsRow](pf)
	defer reader.Close()

	numRows := int(reader.NumRows())
	if numRows == 0 {
		return []BlockMetricsRow{}, nil
	}

	rows = make([]BlockMetricsRow, 0, numRows)
	batch := make([]BlockMetricsRow, min(numRows, 1024))
	for {
		n, readErr := reader.Read(batch)
		if n > 0 {
			rows = append(rows, batch[:n]...)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read parquet rows: %w", readErr)
		}
	}
	return rows, nil
}
