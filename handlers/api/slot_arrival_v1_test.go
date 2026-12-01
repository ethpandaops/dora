package api

import (
	"encoding/json"
	"testing"

	"github.com/ethpandaops/dora/types/models"
)

func TestAPISlotArrivalDataMirrorsPageModel(t *testing.T) {
	ms := uint32(1234)
	page := &models.SlotArrivalResponse{
		Slot:             42,
		Settled:          true,
		Observations:     5,
		P2PObservations:  4,
		HeadObservations: 3,
		NPObservations:   2,
		PLObservations:   1,
		Stats:            &models.SlotArrivalStats{UniqueNodes: 2, MinMs: 100, P50Ms: 200, P90Ms: 300, MaxMs: 400, LateNodes: 1},
		Nodes: []*models.SlotArrivalNode{
			{Name: "a", FullName: "full/a", Group: "community", Operator: "op", Implementation: "lighthouse", Continent: "EU", Country: "Hungary", CountryCode: "HU", MinMs: 100, APIMs: &ms, P2PMs: &ms, HeadMs: &ms, NPMs: &ms, PLMs: &ms, NPDurMs: &ms, NPStatus: "VALID", Late: true, Observations: 3},
			{Name: "b", FullName: "full/b", Group: "other", MinMs: 400, Observations: 2},
		},
		Continents: []*models.SlotArrivalContinent{
			{Code: "EU", Nodes: 2, HeadMinMs: &ms, HeadP50Ms: &ms, HeadP90Ms: &ms, PlMinMs: &ms, PlP50Ms: &ms, PlP90Ms: &ms},
			{Code: "NA", Nodes: 1},
		},
		Groups: []*models.SlotArrivalGroup{{Name: "community", Nodes: 1, P50Ms: 100}},
	}

	want, err := json.Marshal(struct {
		BlockRoot string `json:"block_root"`
		*models.SlotArrivalResponse
	}{"0x01", page})
	if err != nil {
		t.Fatal(err)
	}

	got, err := json.Marshal(newAPISlotArrivalData("0x01", page))
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != string(want) {
		t.Errorf("api response differs from the page model\n got: %s\nwant: %s", got, want)
	}
}
