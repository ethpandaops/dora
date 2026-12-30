package services

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/ethpandaops/dora/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// newTestValidatorNames builds a ValidatorNames with the given index-based and resolved
// names published, mirroring what the loaders and the resolver produce.
func newTestValidatorNames(names map[uint64]string, resolved map[uint64]string) *ValidatorNames {
	vn := &ValidatorNames{
		namesByPubkey:        make(map[types.PubKey]*validatorNameEntry),
		namesByWithdrawal:    make(map[common.Address]*validatorNameEntry),
		namesByDepositOrigin: make(map[common.Address]*validatorNameEntry),
		namesByDepositTarget: make(map[common.Address]*validatorNameEntry),
	}
	ranges := make([]validatorNameRange, 0, len(names))
	for index, name := range names {
		ranges = append(ranges, validatorNameRange{startIndex: index, endIndex: index, name: name})
	}
	vn.nameRanges = normalizeNameRanges(ranges)
	if resolved != nil {
		vn.resolvedNamesByIndex = make(map[uint64]*validatorNameEntry, len(resolved))
		for index, name := range resolved {
			vn.resolvedNamesByIndex[index] = &validatorNameEntry{name: name}
		}
	}
	vn.publishNameIndex()
	return vn
}

func TestGetValidatorName(t *testing.T) {

	tests := []struct {
		name                string
		index               uint64
		setupValidatorNames func() *ValidatorNames
		expectedResult      string
	}{
		{
			name:  "returns empty when nothing is published",
			index: 123,
			setupValidatorNames: func() *ValidatorNames {
				return &ValidatorNames{}
			},
			expectedResult: "",
		},
		{
			name:  "returns name from ranges when found",
			index: 123,
			setupValidatorNames: func() *ValidatorNames {
				return newTestValidatorNames(map[uint64]string{123: "test-validator"}, nil)
			},
			expectedResult: "test-validator",
		},
		{
			name:  "returns empty when index is not covered",
			index: 123,
			setupValidatorNames: func() *ValidatorNames {
				return newTestValidatorNames(map[uint64]string{124: "other"}, nil)
			},
			expectedResult: "",
		},
		{
			name:  "returns name from resolved names when found",
			index: 123,
			setupValidatorNames: func() *ValidatorNames {
				return newTestValidatorNames(map[uint64]string{}, map[uint64]string{123: "test-validator"})
			},
			expectedResult: "test-validator",
		},
		{
			name:  "range name wins over resolved name",
			index: 123,
			setupValidatorNames: func() *ValidatorNames {
				return newTestValidatorNames(map[uint64]string{123: "test-validator"}, map[uint64]string{123: "resolved"})
			},
			expectedResult: "test-validator",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vn := tt.setupValidatorNames()

			result := vn.GetValidatorName(tt.index)

			if result != tt.expectedResult {
				t.Errorf("GetValidatorName() = %q, want %q", result, tt.expectedResult)
			}
		})
	}
}

func TestGetValidatorNameAt(t *testing.T) {
	currentEntry := &validatorNameEntry{name: "current-node"}
	history := []validatorNameSnapshot{
		{
			startSlot: 100,
			endSlot:   500,
			ranges: []validatorNameRange{
				{startIndex: 0, endIndex: 99, name: "old-node-1"},
				{startIndex: 100, endIndex: 199, name: "old-node-2"},
			},
		},
		{
			startSlot: 500,
			endSlot:   phase0.Slot(math.MaxInt64),
			ranges: []validatorNameRange{
				{startIndex: 0, endIndex: 199, name: "new-node"},
			},
		},
	}

	vn := newTestValidatorNames(map[uint64]string{50: currentEntry.name, 5000: currentEntry.name}, nil)
	vn.nameHistory.Store(&history)

	tests := []struct {
		name     string
		index    uint64
		slot     phase0.Slot
		expected string
	}{
		{"first snapshot, first range", 50, 200, "old-node-1"},
		{"first snapshot, second range", 150, 200, "old-node-2"},
		{"exactly at snapshot start", 50, 100, "old-node-1"},
		{"exactly at transition boundary", 50, 500, "new-node"},
		{"open snapshot", 150, 99999, "new-node"},
		{"slot before first snapshot falls back to current", 50, 99, "current-node"},
		{"uncovered index falls back to current", 5000, 200, "current-node"},
		{"uncovered index without current name", 6000, 200, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if result := vn.GetValidatorNameAt(tt.index, tt.slot); result != tt.expected {
				t.Errorf("GetValidatorNameAt(%v, %v) = %q, want %q", tt.index, tt.slot, result, tt.expected)
			}
		})
	}
}

func TestGetValidatorNameAtTime(t *testing.T) {
	history := []validatorNameSnapshot{
		{
			startSlot: 100, endSlot: 500,
			startTime: 2200, endTime: 7000,
			ranges: []validatorNameRange{{startIndex: 0, endIndex: 99, name: "old-node"}},
		},
		{
			startSlot: 500, endSlot: phase0.Slot(math.MaxInt64),
			startTime: 7000, endTime: math.MaxInt64,
			ranges: []validatorNameRange{{startIndex: 0, endIndex: 99, name: "new-node"}},
		},
	}

	vn := newTestValidatorNames(map[uint64]string{50: "current-node"}, nil)
	vn.nameHistory.Store(&history)

	tests := []struct {
		name     string
		ts       int64
		expected string
	}{
		{"within first snapshot", 3000, "old-node"},
		{"exactly at transition", 7000, "new-node"},
		{"open snapshot", 999999, "new-node"},
		{"before first snapshot falls back to current", 100, "current-node"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if result := vn.GetValidatorNameAtTime(50, tt.ts); result != tt.expected {
				t.Errorf("GetValidatorNameAtTime(50, %v) = %q, want %q", tt.ts, result, tt.expected)
			}
		})
	}
}

func TestGetValidatorNameAt_NoHistory(t *testing.T) {
	vn := newTestValidatorNames(map[uint64]string{123: "test-validator"}, nil)

	if result := vn.GetValidatorNameAt(123, 42); result != "test-validator" {
		t.Errorf("GetValidatorNameAt() without history = %q, want %q", result, "test-validator")
	}
	if result := vn.GetValidatorNameAt(456, 42); result != "" {
		t.Errorf("GetValidatorNameAt() for unknown index = %q, want empty", result)
	}
}

func TestNormalizeNameRanges(t *testing.T) {
	tests := []struct {
		name     string
		input    []validatorNameRange
		expected []validatorNameRange
	}{
		{
			name:     "empty",
			input:    nil,
			expected: nil,
		},
		{
			name: "sorts disjoint ranges",
			input: []validatorNameRange{
				{startIndex: 100, endIndex: 199, name: "b"},
				{startIndex: 0, endIndex: 99, name: "a"},
			},
			expected: []validatorNameRange{
				{startIndex: 0, endIndex: 99, name: "a"},
				{startIndex: 100, endIndex: 199, name: "b"},
			},
		},
		{
			name: "later range wins inside an earlier one",
			input: []validatorNameRange{
				{startIndex: 0, endIndex: 100, name: "a"},
				{startIndex: 50, endIndex: 60, name: "b"},
			},
			expected: []validatorNameRange{
				{startIndex: 0, endIndex: 49, name: "a"},
				{startIndex: 50, endIndex: 60, name: "b"},
				{startIndex: 61, endIndex: 100, name: "a"},
			},
		},
		{
			name: "later range wins on partial overlap",
			input: []validatorNameRange{
				{startIndex: 0, endIndex: 100, name: "a"},
				{startIndex: 80, endIndex: 120, name: "b"},
			},
			expected: []validatorNameRange{
				{startIndex: 0, endIndex: 79, name: "a"},
				{startIndex: 80, endIndex: 120, name: "b"},
			},
		},
		{
			name: "later identical range replaces the earlier one",
			input: []validatorNameRange{
				{startIndex: 0, endIndex: 9, name: "a"},
				{startIndex: 0, endIndex: 9, name: "b"},
			},
			expected: []validatorNameRange{
				{startIndex: 0, endIndex: 9, name: "b"},
			},
		},
		{
			name: "merges adjacent ranges with the same name",
			input: []validatorNameRange{
				{startIndex: 0, endIndex: 9, name: "a"},
				{startIndex: 10, endIndex: 19, name: "a"},
				{startIndex: 5, endIndex: 5, name: "a"},
			},
			expected: []validatorNameRange{
				{startIndex: 0, endIndex: 19, name: "a"},
			},
		},
		{
			name: "single index entries",
			input: []validatorNameRange{
				{startIndex: 7, endIndex: 7, name: "x"},
				{startIndex: 3, endIndex: 3, name: "y"},
			},
			expected: []validatorNameRange{
				{startIndex: 3, endIndex: 3, name: "y"},
				{startIndex: 7, endIndex: 7, name: "x"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeNameRanges(tt.input)
			if len(got) != len(tt.expected) {
				t.Fatalf("normalizeNameRanges() = %v, want %v", got, tt.expected)
			}
			for i := range got {
				if got[i] != tt.expected[i] {
					t.Errorf("normalizeNameRanges()[%d] = %v, want %v", i, got[i], tt.expected[i])
				}
			}
			for index := uint64(0); index < 130; index++ {
				want := ""
				for _, nameRange := range tt.input {
					if index >= nameRange.startIndex && index <= nameRange.endIndex {
						want = nameRange.name
					}
				}
				if name, _ := lookupRangeName(got, index); name != want {
					t.Errorf("lookup(%d) = %q, want %q", index, name, want)
				}
			}
		})
	}
}

func TestBuildNameSnapshots(t *testing.T) {
	// 12s slots starting at genesis time 1000
	timeToSlot := func(ts int64) phase0.Slot {
		if ts <= 1000 {
			return 0
		}
		return phase0.Slot((ts - 1000) / 12)
	}

	// unsorted input with an entry fully shadowed by an equal effective_from slot
	entries := []validatorNamesHistoryEntry{
		{EffectiveFrom: 1000 + 1200, Ranges: map[string]string{"0-99": "node-b"}},
		{EffectiveFrom: 0, Ranges: map[string]string{"0-99": "node-a"}},
		{EffectiveFrom: 1000 + 1205, Ranges: map[string]string{"0-99": "node-c"}},
	}

	snapshots := buildNameSnapshots(entries, timeToSlot)

	if len(snapshots) != 2 {
		t.Fatalf("expected 2 snapshots (shadowed entry dropped), got %v", len(snapshots))
	}
	if snapshots[0].startSlot != 0 || snapshots[0].endSlot != 100 {
		t.Errorf("snapshot 0 interval = [%v, %v), want [0, 100)", snapshots[0].startSlot, snapshots[0].endSlot)
	}
	if snapshots[0].ranges[0].name != "node-a" {
		t.Errorf("snapshot 0 name = %q, want node-a", snapshots[0].ranges[0].name)
	}
	if snapshots[1].startSlot != 100 || snapshots[1].endSlot != phase0.Slot(math.MaxInt64) {
		t.Errorf("snapshot 1 interval = [%v, %v), want [100, max)", snapshots[1].startSlot, snapshots[1].endSlot)
	}
	if snapshots[1].ranges[0].name != "node-c" {
		t.Errorf("snapshot 1 name = %q, want node-c", snapshots[1].ranges[0].name)
	}
	if snapshots[0].startTime != 0 || snapshots[0].endTime != 1000+1205 {
		t.Errorf("snapshot 0 time bounds = [%v, %v), want [0, 2205)", snapshots[0].startTime, snapshots[0].endTime)
	}
	if snapshots[1].startTime != 1000+1205 || snapshots[1].endTime != math.MaxInt64 {
		t.Errorf("snapshot 1 time bounds = [%v, %v), want [2205, max)", snapshots[1].startTime, snapshots[1].endTime)
	}
	if snapshots[0].rangesHash == "" || snapshots[0].rangesHash == snapshots[1].rangesHash {
		t.Errorf("expected distinct non-empty range hashes, got %q and %q", snapshots[0].rangesHash, snapshots[1].rangesHash)
	}
}

func TestParseValidatorNameRanges(t *testing.T) {
	ranges := parseValidatorNameRanges(map[string]string{
		"0-99":                "node-1",
		"100":                 "node-2",
		"50-150":              "overlapping",
		"invalid":             "bad-key",
		"withdrawal:0x123abc": "address-key",
		"200-100":             "inverted-bounds",
	})

	if len(ranges) != 2 {
		t.Fatalf("expected 2 valid ranges, got %v: %+v", len(ranges), ranges)
	}
	if ranges[0].startIndex != 0 || ranges[0].endIndex != 99 || ranges[0].name != "node-1" {
		t.Errorf("unexpected range 0: %+v", ranges[0])
	}
	if ranges[1].startIndex != 100 || ranges[1].endIndex != 100 || ranges[1].name != "node-2" {
		t.Errorf("unexpected range 1: %+v", ranges[1])
	}
}

func TestGetValidatorName_Concurrency(t *testing.T) {
	vn := newTestValidatorNames(map[uint64]string{}, map[uint64]string{})

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Goroutine 1: Continuous Reads
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = vn.GetValidatorName(123)
			}
		}
	})

	// Goroutine 2: Continuous Loader-like Map Reset/Updates
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				vn.namesMutex.Lock()
				vn.nameRanges = nil
				vn.namesMutex.Unlock()
				vn.parseNamesMap(map[string]string{"123": "test"})
			}
		}
	})

	// Goroutine 3: Continuous Resolver-like Map Writes
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				newResolved := make(map[uint64]*validatorNameEntry)
				newResolved[123] = &validatorNameEntry{name: "resolved"}
				vn.namesMutex.Lock()
				vn.resolvedNamesByIndex = newResolved
				vn.publishNameIndex()
				vn.namesMutex.Unlock()
			}
		}
	})

	// Run for a short duration
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}
