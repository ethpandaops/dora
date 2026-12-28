package beacon

import (
	"slices"
	"testing"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestEpochStatsValues_CoreAndOrbitRoundTrip(t *testing.T) {
	forkEpoch := uint64(0)
	specs := &consensus.ChainSpec{}
	specs.IzarForkEpoch = &forkEpoch

	values := &EpochStatsValues{
		ActiveValidators:  6,
		ActiveIndices:     []phase0.ValidatorIndex{2, 4, 6, 8, 10, 12},
		EffectiveBalances: []uint32{32, 32, 64, 32, 2048, 32},
	}
	state := &epochState{
		attestingSets: []*izar.AttestingSet{
			{Epoch: 6, Core: []phase0.ValidatorIndex{4}, Orbit: []phase0.ValidatorIndex{2}, OrbitCandidateCount: 5},
			{Epoch: 7, Core: []phase0.ValidatorIndex{10, 6, 2}, Orbit: []phase0.ValidatorIndex{8, 12}, OrbitCandidateCount: 3},
		},
		coreEntryBalance: 96000000000,
	}

	if err := values.loadAttestingSet(specs, 7, state); err != nil {
		t.Fatalf("loadAttestingSet: %v", err)
	}
	values.CoreEntryBalance = state.coreEntryBalance

	check := func(name string, v *EpochStatsValues) {
		core, orbit, ok := v.GetCoreAndOrbit()
		if !ok {
			t.Fatalf("%s: no core and orbit", name)
		}
		if !slices.Equal(core, []phase0.ValidatorIndex{10, 6, 2}) {
			t.Errorf("%s: core = %v, want rank order [10 6 2]", name, core)
		}
		if !slices.Equal(orbit, []phase0.ValidatorIndex{8, 12}) {
			t.Errorf("%s: orbit = %v, want [8 12]", name, orbit)
		}
		if v.OrbitCandidateCount != 3 || v.CoreEntryBalance != 96000000000 {
			t.Errorf("%s: candidates %v, core entry balance %v", name, v.OrbitCandidateCount, v.CoreEntryBalance)
		}
		if v.AttestingBalance != (2048+64+32+32+32)*EtherGweiFactor {
			t.Errorf("%s: attesting balance %v", name, v.AttestingBalance)
		}
	}
	check("loaded", values)

	packed, err := (&EpochStats{epoch: 7, values: values}).buildPackedSSZ()
	if err != nil {
		t.Fatalf("buildPackedSSZ: %v", err)
	}
	restored, err := (&EpochStats{epoch: 7}).parsePackedSSZ(nil, packed, false)
	if err != nil {
		t.Fatalf("parsePackedSSZ: %v", err)
	}
	check("restored", restored)

	if _, _, ok := (&EpochStatsValues{ActiveIndices: values.ActiveIndices}).GetCoreAndOrbit(); ok {
		t.Errorf("values without attesting set report a core and orbit")
	}
}
