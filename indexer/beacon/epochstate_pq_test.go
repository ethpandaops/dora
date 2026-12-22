package beacon

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestEpochStateProcessStatePreservesPQRegistrations(t *testing.T) {
	valPQ := [80]byte{0x11, 0x22}
	valPQ[71] = 0x33
	bldPubkey := phase0.BLSPubKey{0xb1}
	bldPQ := [40]byte{0x44, 0x55}
	bldPQ[35] = 0x66

	hezeState := &all.BeaconState{
		Version:                   spec.DataVersionHeze,
		Slot:                      64,
		LatestExecutionPayloadBid: &all.ExecutionPayloadBid{Version: spec.DataVersionHeze},
		ValidatorPQRegistrations: []*heze.ValidatorPQRegistration{
			nil,
			{ValidatorIndex: 7, PQData: valPQ},
		},
		BuilderPQRegistrations: []*heze.BuilderPQRegistration{
			nil,
			{BuilderPubkey: bldPubkey, PQData: bldPQ},
		},
	}

	es := newEpochState(phase0.Root{0x01}, 2)
	if err := es.processState(hezeState, nil); err != nil {
		t.Fatalf("processState(Heze): %v", err)
	}

	gotVal, ok := es.validatorPQRegistrations[7]
	if !ok || gotVal.PQData != valPQ {
		t.Fatalf("validator PQ registration = (%x, %v), want (%x, true)", gotVal.PQData, ok, valPQ)
	}
	if _, ok := es.validatorPQRegistrations[8]; ok {
		t.Fatalf("unexpected PQ registration for validator 8")
	}

	gotBld, ok := es.builderPQRegistrations[bldPubkey]
	if !ok || gotBld.PQData != bldPQ {
		t.Fatalf("builder PQ registration = (%x, %v), want (%x, true)", gotBld.PQData, ok, bldPQ)
	}

	// Pre-Heze state must not populate PQ registration maps.
	gloasState := &all.BeaconState{
		Version:                   spec.DataVersionGloas,
		Slot:                      32,
		LatestExecutionPayloadBid: &all.ExecutionPayloadBid{Version: spec.DataVersionGloas},
		ValidatorPQRegistrations:  []*heze.ValidatorPQRegistration{{ValidatorIndex: 7, PQData: valPQ}},
		BuilderPQRegistrations:    []*heze.BuilderPQRegistration{{BuilderPubkey: bldPubkey, PQData: bldPQ}},
	}
	esPre := newEpochState(phase0.Root{0x02}, 1)
	if err := esPre.processState(gloasState, nil); err != nil {
		t.Fatalf("processState(Gloas): %v", err)
	}
	if esPre.validatorPQRegistrations != nil || esPre.builderPQRegistrations != nil {
		t.Fatalf("pre-Heze state should leave PQ registration maps nil")
	}
}
