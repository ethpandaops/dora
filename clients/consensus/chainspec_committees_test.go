package consensus

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestCommitteeCountPerSlot(t *testing.T) {
	pqEpoch := uint64(0)

	newSpec := func() *ChainSpec {
		specs := &ChainSpec{}
		specs.SlotsPerEpoch = 32
		specs.TargetCommitteeSize = 128
		specs.MaxCommitteesPerSlot = 64
		specs.MaxCommitteesPerSlotPq = 16

		return specs
	}

	tests := []struct {
		name     string
		prepare  func(specs *ChainSpec)
		active   uint64
		expected map[phase0.Epoch]uint64
	}{
		{"pre pq", func(_ *ChainSpec) {}, 1_000_000, map[phase0.Epoch]uint64{0: 64}},
		{"pq static", func(s *ChainSpec) { s.PqForkEpoch = &pqEpoch }, 65536, map[phase0.Epoch]uint64{0: 16, 9: 16}},
		{"pq small set", func(s *ChainSpec) { s.PqForkEpoch = &pqEpoch }, 96, map[phase0.Epoch]uint64{0: 1}},
		{
			"pq cap", func(s *ChainSpec) {
				s.PqForkEpoch = &pqEpoch
				s.XMaxCommitteeCountPerSlot = 4
			}, 65536, map[phase0.Epoch]uint64{0: 4},
		},
		{
			"pq rotation", func(s *ChainSpec) {
				s.PqForkEpoch = &pqEpoch
				s.XMaxCommitteeCountPerSlot = 16
				s.XCommitteeCounts = []uint64{16, 8, 4, 2, 1}
			}, 65536, map[phase0.Epoch]uint64{0: 16, 7: 16, 8: 8, 16: 4, 24: 2, 32: 1, 39: 1, 40: 16},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			specs := newSpec()
			test.prepare(specs)

			for epoch, expected := range test.expected {
				if count := specs.CommitteeCountPerSlot(epoch, test.active); count != expected {
					t.Errorf("epoch %d: expected %d committees, got %d", epoch, expected, count)
				}
			}
		})
	}
}

func TestParseCommitteeCounts(t *testing.T) {
	specs := &ChainSpec{}

	err := specs.ParseAdditive(map[string]interface{}{
		"X_MAX_COMMITTEE_COUNT_PER_SLOT": uint64(16),
		"X_COMMITTEE_COUNTS":             []interface{}{uint64(16), uint64(8), uint64(4), uint64(2), uint64(1)},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if specs.XMaxCommitteeCountPerSlot != 16 || len(specs.XCommitteeCounts) != 5 || specs.XCommitteeCounts[1] != 8 {
		t.Fatalf("unexpected committee counts: %d %v", specs.XMaxCommitteeCountPerSlot, specs.XCommitteeCounts)
	}

	other := &ChainSpec{}
	if err := other.ParseAdditive(map[string]interface{}{"X_COMMITTEE_COUNTS": []interface{}{}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(other.XCommitteeCounts) != 0 {
		t.Fatalf("expected no committee counts, got %v", other.XCommitteeCounts)
	}
}
