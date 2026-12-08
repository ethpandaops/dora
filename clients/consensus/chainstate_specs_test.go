package consensus

import (
	"math"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestComputeMajoritySpecsPrefersScheduledFork(t *testing.T) {
	const farFuture = uint64(math.MaxUint64)

	unscheduled := func(ptcSize uint64) map[string]any {
		return map[string]any{
			"SLOTS_PER_EPOCH":    uint64(32),
			"FULU_FORK_EPOCH":    uint64(50688),
			"GLOAS_FORK_EPOCH":   farFuture,
			"GLOAS_FORK_VERSION": phase0.Version{0xff, 0xff, 0xff, 0xff},
			"PTC_SIZE":           ptcSize,
		}
	}
	scheduled := func(gloasEpoch uint64) map[string]any {
		return map[string]any{
			"SLOTS_PER_EPOCH":    uint64(32),
			"FULU_FORK_EPOCH":    uint64(50688),
			"GLOAS_FORK_EPOCH":   gloasEpoch,
			"GLOAS_FORK_VERSION": phase0.Version{0x80, 0x00, 0x09, 0x10},
			"PTC_SIZE":           uint64(512),
		}
	}

	tests := []struct {
		name          string
		clientSpecs   []map[string]any
		wantGloas     *uint64
		wantVersion   phase0.Version
		wantPtcSize   uint64
		wantSlotsPerE uint64
	}{
		{
			name:          "scheduled minority wins over unscheduled majority",
			clientSpecs:   []map[string]any{unscheduled(64), scheduled(132352), unscheduled(64)},
			wantGloas:     new(uint64(132352)),
			wantVersion:   phase0.Version{0x80, 0x00, 0x09, 0x10},
			wantPtcSize:   512,
			wantSlotsPerE: 32,
		},
		{
			name:          "majority among scheduled clients",
			clientSpecs:   []map[string]any{scheduled(100), scheduled(200), scheduled(200), unscheduled(64)},
			wantGloas:     new(uint64(200)),
			wantVersion:   phase0.Version{0x80, 0x00, 0x09, 0x10},
			wantPtcSize:   512,
			wantSlotsPerE: 32,
		},
		{
			name:          "fork unscheduled on all clients",
			clientSpecs:   []map[string]any{unscheduled(64), unscheduled(64)},
			wantGloas:     new(farFuture),
			wantVersion:   phase0.Version{0xff, 0xff, 0xff, 0xff},
			wantPtcSize:   64,
			wantSlotsPerE: 32,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cs := &ChainState{clientSpecs: make(map[*Client]map[string]any, len(test.clientSpecs))}
			for _, specValues := range test.clientSpecs {
				cs.clientSpecs[&Client{}] = specValues
			}

			specs, err := cs.computeMajoritySpecs()
			if err != nil {
				t.Fatalf("computeMajoritySpecs failed: %v", err)
			}

			if specs.GloasForkEpoch == nil || *specs.GloasForkEpoch != *test.wantGloas {
				t.Errorf("GloasForkEpoch = %v, want %d", specs.GloasForkEpoch, *test.wantGloas)
			}
			if specs.GloasForkVersion != test.wantVersion {
				t.Errorf("GloasForkVersion = %x, want %x", specs.GloasForkVersion, test.wantVersion)
			}
			if specs.PtcSize != test.wantPtcSize {
				t.Errorf("PtcSize = %d, want %d", specs.PtcSize, test.wantPtcSize)
			}
			if specs.SlotsPerEpoch != test.wantSlotsPerE {
				t.Errorf("SlotsPerEpoch = %d, want %d", specs.SlotsPerEpoch, test.wantSlotsPerE)
			}
		})
	}
}

func TestIsEip7805Enabled(t *testing.T) {
	hezeEpoch := uint64(10)
	eip7805Epoch := uint64(20)
	for _, tc := range []struct {
		name          string
		hezeEpoch     *uint64
		eip7805Epoch  *uint64
		committeeSize uint64
		epoch         phase0.Epoch
		want          bool
	}{
		{name: "Heze without EIP-7805", hezeEpoch: &hezeEpoch, epoch: 10},
		{name: "Heze with committee size but no EIP-7805 fork", hezeEpoch: &hezeEpoch, committeeSize: 16, epoch: 10},
		{name: "EIP-7805 without committee size", eip7805Epoch: &eip7805Epoch, epoch: 20},
		{name: "before EIP-7805", eip7805Epoch: &eip7805Epoch, committeeSize: 16, epoch: 19},
		{name: "at EIP-7805", eip7805Epoch: &eip7805Epoch, committeeSize: 16, epoch: 20, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specs := &ChainSpec{}
			specs.HezeForkEpoch = tc.hezeEpoch
			specs.Eip7805ForkEpoch = tc.eip7805Epoch
			specs.InclusionListCommitteeSize = tc.committeeSize
			cs := &ChainState{specs: specs}
			if got := cs.IsEip7805Enabled(tc.epoch); got != tc.want {
				t.Fatalf("IsEip7805Enabled(%d) = %t, want %t", tc.epoch, got, tc.want)
			}
		})
	}
}
