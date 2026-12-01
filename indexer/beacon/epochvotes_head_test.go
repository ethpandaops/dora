package beacon

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestHeadRootLookup(t *testing.T) {
	parent := phase0.Root{0xaa}
	b33 := &Block{Slot: 33, Root: phase0.Root{33}, parentRoot: &parent}
	b35 := &Block{Slot: 35, Root: phase0.Root{35}}
	b36 := &Block{Slot: 36, Root: phase0.Root{36}}
	headRootAt := newHeadRootLookup([]*Block{b36, b33, b35})

	cases := []struct {
		slot phase0.Slot
		want phase0.Root
	}{
		{32, parent},
		{33, b33.Root},
		{34, b33.Root},
		{35, b35.Root},
		{40, b36.Root},
	}

	for _, tc := range cases {
		got, ok := headRootAt(tc.slot)
		if !ok || got != tc.want {
			t.Fatalf("head at slot %d = %x (%v), want %x", tc.slot, got[:1], ok, tc.want[:1])
		}
	}

	if _, ok := newHeadRootLookup(nil)(10); ok {
		t.Fatalf("an empty chain has no head")
	}
}
