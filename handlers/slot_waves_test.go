package handlers

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// The cbt cluster runs with force_primary_key, and which of slot or
// slot_start_date_time leads a table's primary key differs between tables and
// replicas. Every cbt query therefore has to filter on both; dropping one
// would only fail in production.
func TestCbtSlotQueryFiltersBothPrimaryKeys(t *testing.T) {
	slotTime := time.Unix(1606824143, 0)

	query, args := cbtSlotQuery("column_index", "some_table", "column_index", 123, slotTime, "", 0)
	if want := "SELECT column_index FROM some_table WHERE slot_start_date_time = toDateTime(?) AND slot = ? ORDER BY column_index LIMIT 10000 OFFSET 0"; query != want {
		t.Errorf("got %q, want %q", query, want)
	}

	if want := []any{int64(1606824143), uint32(123)}; !reflect.DeepEqual(args, want) {
		t.Errorf("got args %v, want %v", args, want)
	}

	query, args = cbtSlotQuery("column_index", "some_table", "column_index", 123, slotTime, "0xaa", 20000)
	if want := "SELECT column_index FROM some_table WHERE slot_start_date_time = toDateTime(?) AND slot = ? AND block_root = ? ORDER BY column_index LIMIT 10000 OFFSET 20000"; query != want {
		t.Errorf("got %q, want %q", query, want)
	}

	if want := []any{int64(1606824143), uint32(123), "0xaa"}; !reflect.DeepEqual(args, want) {
		t.Errorf("got args %v, want %v", args, want)
	}
}

// A slot under attack can carry votes for many roots; the response merges the
// tail so the payload stays bounded, and the viewed root keeps its own entry
// even when it is not the most voted one.
func TestAssembleWaveRootsMergesTheTail(t *testing.T) {
	roots := map[string]*waveRoot{}

	for i := uint64(0); i < maxWaveRoots+3; i++ {
		root := fmt.Sprintf("0x%064d", i)
		roots[root] = &waveRoot{
			root:    root,
			count:   100 - i,
			buckets: map[uint32]uint64{4000: 100 - i},
		}
	}

	total := uint64(0)
	for _, root := range roots {
		total += root.count
	}

	viewedRoot := fmt.Sprintf("0x%064d", 1)
	wave := assembleWaveRoots(roots, total, viewedRoot)

	if len(wave.Roots) != maxWaveRoots+1 {
		t.Fatalf("expected %d roots after merge, got %d", maxWaveRoots+1, len(wave.Roots))
	}

	last := wave.Roots[len(wave.Roots)-1]
	if last.Root != "" {
		t.Errorf("merged tail must have an empty root, got %q", last.Root)
	}

	if last.Count != (100-maxWaveRoots)+(100-maxWaveRoots-1)+(100-maxWaveRoots-2) {
		t.Errorf("merged tail count wrong: %d", last.Count)
	}

	if !wave.Roots[1].Viewed || wave.Roots[1].Root != viewedRoot {
		t.Errorf("viewed root not marked: %+v", wave.Roots[1])
	}

	sum := uint64(0)
	for _, root := range wave.Roots {
		sum += root.Count
	}

	if sum != total {
		t.Errorf("merge lost votes: %d != %d", sum, total)
	}
}
