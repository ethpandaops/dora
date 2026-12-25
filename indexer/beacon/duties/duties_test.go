package duties

import (
	"slices"
	"testing"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func testSpec() *consensus.ChainSpec {
	specs := &consensus.ChainSpec{}
	specs.SlotsPerEpoch = 8
	specs.TargetCommitteeSize = 4
	specs.MaxCommitteesPerSlot = 4
	specs.ShuffleRoundCount = 10
	specs.EpochsPerHistoricalVector = 64
	specs.MinSeedLookahead = 1
	specs.MaxEffectiveBalanceElectra = 2048_000_000_000

	return specs
}

func TestGetAttesterDutiesFromAttestingSet(t *testing.T) {
	specs := testSpec()
	mix := phase0.Hash32{0x42}
	activeCount := uint64(100)

	attestingIndices := make([]ActiveIndiceIndex, 0, 40)
	for position := ActiveIndiceIndex(0); position < ActiveIndiceIndex(activeCount); position += 3 {
		attestingIndices = append(attestingIndices, position)
	}

	state := &BeaconState{
		RandaoMix:      &mix,
		GetActiveCount: func() uint64 { return activeCount },
		GetEffectiveBalance: func(ActiveIndiceIndex) phase0.Gwei {
			return 32_000_000_000
		},
		AttestingIndices: attestingIndices,
	}

	committees, err := GetAttesterDuties(specs, state, 5)
	if err != nil {
		t.Fatalf("attester duties: %v", err)
	}

	reference := &BeaconState{
		RandaoMix:      &mix,
		GetActiveCount: func() uint64 { return uint64(len(attestingIndices)) },
	}

	referenceCommittees, err := GetAttesterDuties(specs, reference, 5)
	if err != nil {
		t.Fatalf("reference duties: %v", err)
	}

	members := make([]ActiveIndiceIndex, 0, len(attestingIndices))
	for slotIndex, slotCommittees := range committees {
		if len(slotCommittees) != len(referenceCommittees[slotIndex]) {
			t.Fatalf("slot %d has %d committees, want %d", slotIndex, len(slotCommittees), len(referenceCommittees[slotIndex]))
		}

		for committeeIndex, committee := range slotCommittees {
			for position, member := range committee {
				if want := attestingIndices[referenceCommittees[slotIndex][committeeIndex][position]]; member != want {
					t.Fatalf("slot %d committee %d position %d = %d, want %d", slotIndex, committeeIndex, position, member, want)
				}
			}

			members = append(members, committee...)
		}
	}

	slices.Sort(members)
	if !slices.Equal(members, attestingIndices) {
		t.Errorf("committees hold %v, want the attesting set %v", members, attestingIndices)
	}
}

func TestGetAttestingIndices(t *testing.T) {
	activeIndices := []phase0.ValidatorIndex{2, 3, 5, 8, 13, 21}
	attestingSet := &izar.AttestingSet{
		Epoch: 7,
		Core:  []phase0.ValidatorIndex{13, 2, 8},
		Orbit: []phase0.ValidatorIndex{3, 21},
	}

	positions, err := GetAttestingIndices(attestingSet, activeIndices)
	if err != nil {
		t.Fatalf("attesting indices: %v", err)
	}

	if want := []ActiveIndiceIndex{0, 1, 3, 4, 5}; !slices.Equal(positions, want) {
		t.Errorf("positions = %v, want %v", positions, want)
	}

	attestingSet.Orbit = append(attestingSet.Orbit, 4)
	if _, err := GetAttestingIndices(attestingSet, activeIndices); err == nil {
		t.Error("an inactive attesting set member was accepted")
	}
}
