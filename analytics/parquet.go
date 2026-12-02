package analytics

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/parquet-go/parquet-go"
)

const (
	parquetMagic      = "PAR1"
	initialFooterRead = int64(64 * 1024)
)

// RowGroupSpan holds the byte range and slot min/max statistics for one Parquet row group,
// extracted directly from the Parquet footer so Dora can prune and Range-read a single row group.
type RowGroupSpan struct {
	Index      int
	NumRows    int64
	HasSlot    bool
	MinSlot    uint64
	MaxSlot    uint64
	ByteOffset int64
	ByteLength int64
}

// ParquetFooter caches the raw footer tail bytes and parsed row-group spans for one immutable file.
type ParquetFooter struct {
	FileSize   int64
	TailOffset int64
	TailBytes  []byte
	RowGroups  []RowGroupSpan
}

// EncodeParquet encodes rows into a Zstd-compressed Apache Parquet file sorted by
// (RowSlot, RowUID), split into explicit row groups of rowGroupSize rows.
func EncodeParquet[T Row](rows []T, rowGroupSize int) ([]byte, int, error) {
	if rowGroupSize <= 0 {
		rowGroupSize = DefaultRowGroupSize
	}

	toWrite := rows
	if !isRowsSorted(rows) {
		toWrite = make([]T, len(rows))
		copy(toWrite, rows)
		sort.Slice(toWrite, func(i, j int) bool {
			si, sj := toWrite[i].RowSlot(), toWrite[j].RowSlot()
			if si != sj {
				return si < sj
			}
			return toWrite[i].RowUID() < toWrite[j].RowUID()
		})
	}

	var buf bytes.Buffer
	writer := parquet.NewGenericWriter[T](&buf)
	rgCount := 0
	for start := 0; start < len(toWrite); start += rowGroupSize {
		end := start + rowGroupSize
		if end > len(toWrite) {
			end = len(toWrite)
		}
		if _, err := writer.Write(toWrite[start:end]); err != nil {
			return nil, 0, fmt.Errorf("write parquet row group: %w", err)
		}
		if err := writer.Flush(); err != nil {
			return nil, 0, fmt.Errorf("flush parquet row group: %w", err)
		}
		rgCount++
	}
	if err := writer.Close(); err != nil {
		return nil, 0, fmt.Errorf("close parquet writer: %w", err)
	}
	return buf.Bytes(), rgCount, nil
}

func isRowsSorted[T Row](rows []T) bool {
	for i := 1; i < len(rows); i++ {
		prevSlot, curSlot := rows[i-1].RowSlot(), rows[i].RowSlot()
		if curSlot < prevSlot || (curSlot == prevSlot && rows[i].RowUID() < rows[i-1].RowUID()) {
			return false
		}
	}
	return true
}

// convertRowGroup adapts a Parquet row group from an older schema (missing newly appended
// optional columns) to T's current schema via parquet.Convert. Zero overhead when schemas match.
func convertRowGroup[T Row](rg parquet.RowGroup, sourceSchema *parquet.Schema) (parquet.RowGroup, error) {
	targetSchema := parquet.SchemaOf(new(T))
	if parquet.EqualNodes(targetSchema, sourceSchema) {
		return rg, nil
	}
	conv, err := parquet.Convert(targetSchema, sourceSchema)
	if err != nil {
		return nil, fmt.Errorf("convert parquet schema: %w", err)
	}
	return parquet.ConvertRowGroup(rg, conv), nil
}

// DecodeParquet decodes all rows from a complete Parquet byte slice, converting older
// compatible schemas (e.g. missing newly appended optional columns) automatically.
// Uses parquet.OpenFile and guards against panics on corrupt or schema-incompatible payloads.
func DecodeParquet[T Row](data []byte) (rows []T, err error) {
	if len(data) == 0 {
		return nil, nil
	}

	defer func() {
		if r := recover(); r != nil {
			rows = nil
			err = fmt.Errorf("corrupt or incompatible parquet payload: %v", r)
		}
	}()

	pf, openErr := parquet.OpenFile(bytes.NewReader(data), int64(len(data)), parquet.SkipPageIndex(true))
	if openErr != nil {
		return nil, fmt.Errorf("open parquet file: %w", openErr)
	}

	numRows := int(pf.NumRows())
	if numRows == 0 {
		return []T{}, nil
	}

	rows = make([]T, 0, numRows)
	batch := make([]T, min(numRows, 1024))
	for _, rg := range pf.RowGroups() {
		convRG, convErr := convertRowGroup[T](rg, pf.Schema())
		if convErr != nil {
			return nil, convErr
		}
		reader := parquet.NewGenericRowGroupReader[T](convRG)
		for {
			n, readErr := reader.Read(batch)
			if n > 0 {
				rows = append(rows, batch[:n]...)
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				_ = reader.Close()
				return nil, fmt.Errorf("read parquet rows: %w", readErr)
			}
		}
		_ = reader.Close()
	}
	return rows, nil
}

// sparseReaderAt serves up to three known byte regions of an immutable Parquet file
// from RAM (the 4-byte PAR1 header, one fetched row-group slice, and the cached footer tail)
// so parquet-go never triggers per-column S3 round trips.
type sparseReaderAt struct {
	fileSize   int64
	rgOffset   int64
	rgBytes    []byte
	tailOffset int64
	tailBytes  []byte
}

func (r *sparseReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.fileSize {
		return 0, io.EOF
	}
	end := off + int64(len(p))
	if end > r.fileSize {
		end = r.fileSize
	}
	want := int(end - off)

	// 1. Served from cached footer tail.
	if off >= r.tailOffset && end <= r.tailOffset+int64(len(r.tailBytes)) {
		n := copy(p[:want], r.tailBytes[off-r.tailOffset:])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	// 2. Served from fetched row-group buffer.
	if len(r.rgBytes) > 0 && off >= r.rgOffset && end <= r.rgOffset+int64(len(r.rgBytes)) {
		n := copy(p[:want], r.rgBytes[off-r.rgOffset:])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	// 3. 4-byte header magic (PAR1) validated at open time.
	if off >= 0 && end <= 4 {
		n := copy(p[:want], parquetMagic[off:end])
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	return 0, fmt.Errorf("parquet range [%d,%d) outside cached footer/row-group buffers", off, end)
}

// ReadParquetFooter fetches ONLY the tail footer of an immutable Parquet file via HTTP Range
// (1 Range GET in the common case) and parses per-row-group byte spans and slot min/max bounds.
func ReadParquetFooter(ctx context.Context, backend ObjectStore, key string, fileSize int64) (footer *ParquetFooter, err error) {
	if fileSize < 12 {
		return nil, fmt.Errorf("parquet file %s too small (%d bytes)", key, fileSize)
	}

	readLen := min(fileSize, initialFooterRead)
	tailOffset := fileSize - readLen
	tail, err := backend.GetRange(ctx, key, tailOffset, readLen)
	if err != nil {
		return nil, err
	}
	if len(tail) < 8 || string(tail[len(tail)-4:]) != parquetMagic {
		return nil, fmt.Errorf("parquet file %s missing trailing PAR1 magic", key)
	}

	footerLen := int64(binary.LittleEndian.Uint32(tail[len(tail)-8 : len(tail)-4]))
	totalFooterBytes := footerLen + 8
	if totalFooterBytes < 8 || totalFooterBytes > fileSize-4 {
		return nil, fmt.Errorf("parquet file %s has invalid footer length %d (size=%d)", key, footerLen, fileSize)
	}

	// If the footer exceeded our initial 64 KiB read, fetch the exact footer bytes.
	if totalFooterBytes > int64(len(tail)) {
		tailOffset = fileSize - totalFooterBytes
		tail, err = backend.GetRange(ctx, key, tailOffset, totalFooterBytes)
		if err != nil {
			return nil, err
		}
		if int64(len(tail)) < totalFooterBytes {
			return nil, fmt.Errorf("parquet file %s short footer read (%d < %d)", key, len(tail), totalFooterBytes)
		}
	}

	defer func() {
		if r := recover(); r != nil {
			footer = nil
			err = fmt.Errorf("corrupt parquet footer in %s: %v", key, r)
		}
	}()

	ra := &sparseReaderAt{
		fileSize:   fileSize,
		tailOffset: tailOffset,
		tailBytes:  tail,
	}
	pf, openErr := parquet.OpenFile(ra, fileSize, parquet.SkipPageIndex(true))
	if openErr != nil {
		return nil, fmt.Errorf("parse parquet footer %s: %w", key, openErr)
	}

	md := pf.Metadata()
	spans := make([]RowGroupSpan, len(md.RowGroups))
	for i, rg := range md.RowGroups {
		span := RowGroupSpan{
			Index:   i,
			NumRows: rg.NumRows,
		}
		var minOff int64 = -1
		var maxEnd int64
		for _, col := range rg.Columns {
			colStart := col.MetaData.DataPageOffset
			if col.MetaData.DictionaryPageOffset > 0 && col.MetaData.DictionaryPageOffset < colStart {
				colStart = col.MetaData.DictionaryPageOffset
			}
			colEnd := colStart + col.MetaData.TotalCompressedSize
			if minOff < 0 || colStart < minOff {
				minOff = colStart
			}
			if colEnd > maxEnd {
				maxEnd = colEnd
			}

			if len(col.MetaData.PathInSchema) == 1 && col.MetaData.PathInSchema[0] == "slot" {
				st := col.MetaData.Statistics
				minBytes, maxBytes := st.MinValue, st.MaxValue
				if len(minBytes) == 0 {
					minBytes = st.Min
				}
				if len(maxBytes) == 0 {
					maxBytes = st.Max
				}
				if len(minBytes) == 8 && len(maxBytes) == 8 {
					span.HasSlot = true
					span.MinSlot = binary.LittleEndian.Uint64(minBytes)
					span.MaxSlot = binary.LittleEndian.Uint64(maxBytes)
				}
			}
		}
		if minOff >= 0 && maxEnd >= minOff {
			span.ByteOffset = minOff
			span.ByteLength = maxEnd - minOff
		}
		spans[i] = span
	}

	return &ParquetFooter{
		FileSize:   fileSize,
		TailOffset: tailOffset,
		TailBytes:  tail,
		RowGroups:  spans,
	}, nil
}

// ReadParquetRowGroup fetches ONLY the contiguous byte range of row group rgIdx
// (1 single HTTP Range GET) and decodes its rows without touching the rest of the file.
func ReadParquetRowGroup[T Row](
	ctx context.Context,
	backend ObjectStore,
	key string,
	footer *ParquetFooter,
	rgIdx int,
) (rows []T, err error) {
	if footer == nil || rgIdx < 0 || rgIdx >= len(footer.RowGroups) {
		return nil, errors.New("invalid parquet footer or row group index")
	}
	span := footer.RowGroups[rgIdx]
	if span.NumRows == 0 || span.ByteLength == 0 {
		return []T{}, nil
	}

	var rgBytes []byte
	// If the row group already lies inside the cached tail buffer (common for tiny L0 files!),
	// skip the S3 Range GET completely!
	if span.ByteOffset >= footer.TailOffset && span.ByteOffset+span.ByteLength <= footer.TailOffset+int64(len(footer.TailBytes)) {
		start := span.ByteOffset - footer.TailOffset
		rgBytes = footer.TailBytes[start : start+span.ByteLength]
	} else {
		rgBytes, err = backend.GetRange(ctx, key, span.ByteOffset, span.ByteLength)
		if err != nil {
			return nil, err
		}
		if int64(len(rgBytes)) < span.ByteLength {
			return nil, fmt.Errorf("short row-group range read on %s rg %d (%d < %d)", key, rgIdx, len(rgBytes), span.ByteLength)
		}
	}

	defer func() {
		if r := recover(); r != nil {
			rows = nil
			err = fmt.Errorf("corrupt parquet row group %d in %s: %v", rgIdx, key, r)
		}
	}()

	ra := &sparseReaderAt{
		fileSize:   footer.FileSize,
		rgOffset:   span.ByteOffset,
		rgBytes:    rgBytes,
		tailOffset: footer.TailOffset,
		tailBytes:  footer.TailBytes,
	}
	pf, openErr := parquet.OpenFile(ra, footer.FileSize, parquet.SkipPageIndex(true))
	if openErr != nil {
		return nil, fmt.Errorf("reopen parquet footer %s: %w", key, openErr)
	}

	rg, convErr := convertRowGroup[T](pf.RowGroups()[rgIdx], pf.Schema())
	if convErr != nil {
		return nil, fmt.Errorf("convert parquet row group %d in %s: %w", rgIdx, key, convErr)
	}
	reader := parquet.NewGenericRowGroupReader[T](rg)
	defer reader.Close()

	rows = make([]T, 0, int(span.NumRows))
	batch := make([]T, min(int(span.NumRows), 1024))
	for {
		n, readErr := reader.Read(batch)
		if n > 0 {
			rows = append(rows, batch[:n]...)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read parquet row group %d in %s: %w", rgIdx, key, readErr)
		}
	}
	return rows, nil
}
