package statetransition

import (
	"slices"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestIzarCoreMeasurementSweep(t *testing.T) {
	s := newIzarTestState(1, 64)
	s.specs.CoreSize = 16
	if got := s.specs.CoreSizeAt(2); got != 16 {
		t.Fatalf("missing sweep config: core size %d, want 16", got)
	}
	s.specs.CoreSizeMax = 48
	s.specs.CoreSizeCycleEpochs = 3
	s.specs.CoreSizeHoldEpochs = 2
	s.specs.SlotsPerEpoch = 8
	s.specs.MinSeedLookahead = 1
	s.specs.EpochsPerHistoricalVector = 8
	s.specs.ShuffleRoundCount = 10
	s.RANDAOMixes = make([]phase0.Root, s.specs.EpochsPerHistoricalVector)
	s.Slot = 8
	for epoch, want := range []uint64{16, 16, 32, 32, 48, 48, 16, 16} {
		if got := s.specs.CoreSizeAt(phase0.Epoch(epoch)); got != want {
			t.Fatalf("epoch %d: size %d, want %d", epoch, got, want)
		}
	}
	initializeAttestingSets(s)
	if first, next := s.getAttestingSet(1), s.getAttestingSet(2); len(first.Core) != 16 || len(next.Core) != 32 || !slices.IsSorted(next.Core) {
		t.Fatalf("fork initializes at a phase boundary: lengths %d/%d, next sorted %t", len(first.Core), len(next.Core), slices.IsSorted(next.Core))
	}
	s.CoreEntryBalance = 123
	previous := s.getAttestingSet(2).Core
	processAttestingSetUpdate(s)
	if got := s.getAttestingSet(3).Core; !slices.Equal(got, previous) {
		t.Fatal("measurement phase did not hold core membership")
	}
	s.Slot += 8
	processAttestingSetUpdate(s)
	if got := s.getAttestingSet(4).Core; len(got) != 48 || !slices.IsSorted(got) || s.CoreEntryBalance != 123 {
		t.Fatalf("phase boundary: length %d, sorted %t, churn carry %d", len(got), slices.IsSorted(got), s.CoreEntryBalance)
	}
}
