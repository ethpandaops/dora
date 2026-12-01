package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ethpandaops/dora/clients/xatu"
	"github.com/ethpandaops/dora/handlers"
	"github.com/ethpandaops/dora/types/models"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"
)

// APISlotArrivalResponse represents the response for the slot arrival endpoint.
type APISlotArrivalResponse struct {
	Status string              `json:"status"`
	Data   *APISlotArrivalData `json:"data"`
}

// APISlotArrivalData is the propagation data of a single block.
type APISlotArrivalData struct {
	BlockRoot        string                     `json:"block_root"`
	Slot             uint64                     `json:"slot"`
	Settled          bool                       `json:"settled"`
	Observations     uint64                     `json:"observations"`
	P2PObservations  uint64                     `json:"p2p_observations"`
	HeadObservations uint64                     `json:"head_observations"`
	NPObservations   uint64                     `json:"np_observations"`
	PLObservations   uint64                     `json:"pl_observations"`
	Stats            *APISlotArrivalStats       `json:"stats,omitempty"`
	Nodes            []*APISlotArrivalNode      `json:"nodes,omitempty"`
	Continents       []*APISlotArrivalContinent `json:"continents,omitempty"`
	Groups           []*APISlotArrivalGroup     `json:"groups,omitempty"`
}

// APISlotArrivalStats summarizes block propagation across observing nodes.
type APISlotArrivalStats struct {
	UniqueNodes uint64 `json:"unique_nodes"`
	MinMs       uint32 `json:"min_ms"`
	P50Ms       uint32 `json:"p50_ms"`
	P90Ms       uint32 `json:"p90_ms"`
	MaxMs       uint32 `json:"max_ms"`
	LateNodes   uint64 `json:"late_nodes"`
}

// APISlotArrivalNode is one observing node with its earliest observation per series.
type APISlotArrivalNode struct {
	Name           string  `json:"name"`
	FullName       string  `json:"full_name"`
	Group          string  `json:"group"`
	Operator       string  `json:"operator,omitempty"`
	Implementation string  `json:"implementation,omitempty"`
	Continent      string  `json:"continent,omitempty"`
	Country        string  `json:"country,omitempty"`
	CountryCode    string  `json:"country_code,omitempty"`
	MinMs          uint32  `json:"min_ms"`
	APIMs          *uint32 `json:"api_ms,omitempty"`
	P2PMs          *uint32 `json:"p2p_ms,omitempty"`
	HeadMs         *uint32 `json:"head_ms,omitempty"`
	NPMs           *uint32 `json:"np_ms,omitempty"`
	PLMs           *uint32 `json:"pl_ms,omitempty"`
	NPDurMs        *uint32 `json:"np_dur_ms,omitempty"`
	NPStatus       string  `json:"np_status,omitempty"`
	Late           bool    `json:"late,omitempty"`
	Observations   uint64  `json:"observations"`
}

// APISlotArrivalContinent aggregates head and payload arrival stats per continent.
type APISlotArrivalContinent struct {
	Code      string  `json:"code"`
	Nodes     uint64  `json:"nodes"`
	HeadMinMs *uint32 `json:"head_min_ms,omitempty"`
	HeadP50Ms *uint32 `json:"head_p50_ms,omitempty"`
	HeadP90Ms *uint32 `json:"head_p90_ms,omitempty"`
	PlMinMs   *uint32 `json:"pl_min_ms,omitempty"`
	PlP50Ms   *uint32 `json:"pl_p50_ms,omitempty"`
	PlP90Ms   *uint32 `json:"pl_p90_ms,omitempty"`
}

// APISlotArrivalGroup aggregates earliest observations per node group.
type APISlotArrivalGroup struct {
	Name  string `json:"name"`
	Nodes uint64 `json:"nodes"`
	P50Ms uint32 `json:"p50_ms"`
}

func newAPISlotArrivalData(blockRoot string, data *models.SlotArrivalResponse) *APISlotArrivalData {
	result := &APISlotArrivalData{
		BlockRoot:        blockRoot,
		Slot:             data.Slot,
		Settled:          data.Settled,
		Observations:     data.Observations,
		P2PObservations:  data.P2PObservations,
		HeadObservations: data.HeadObservations,
		NPObservations:   data.NPObservations,
		PLObservations:   data.PLObservations,
	}

	if data.Stats != nil {
		result.Stats = &APISlotArrivalStats{
			UniqueNodes: data.Stats.UniqueNodes,
			MinMs:       data.Stats.MinMs,
			P50Ms:       data.Stats.P50Ms,
			P90Ms:       data.Stats.P90Ms,
			MaxMs:       data.Stats.MaxMs,
			LateNodes:   data.Stats.LateNodes,
		}
	}

	for _, node := range data.Nodes {
		result.Nodes = append(result.Nodes, &APISlotArrivalNode{
			Name:           node.Name,
			FullName:       node.FullName,
			Group:          node.Group,
			Operator:       node.Operator,
			Implementation: node.Implementation,
			Continent:      node.Continent,
			Country:        node.Country,
			CountryCode:    node.CountryCode,
			MinMs:          node.MinMs,
			APIMs:          node.APIMs,
			P2PMs:          node.P2PMs,
			HeadMs:         node.HeadMs,
			NPMs:           node.NPMs,
			PLMs:           node.PLMs,
			NPDurMs:        node.NPDurMs,
			NPStatus:       node.NPStatus,
			Late:           node.Late,
			Observations:   node.Observations,
		})
	}

	for _, continent := range data.Continents {
		result.Continents = append(result.Continents, &APISlotArrivalContinent{
			Code:      continent.Code,
			Nodes:     continent.Nodes,
			HeadMinMs: continent.HeadMinMs,
			HeadP50Ms: continent.HeadP50Ms,
			HeadP90Ms: continent.HeadP90Ms,
			PlMinMs:   continent.PlMinMs,
			PlP50Ms:   continent.PlP50Ms,
			PlP90Ms:   continent.PlP90Ms,
		})
	}

	for _, group := range data.Groups {
		result.Groups = append(result.Groups, &APISlotArrivalGroup{
			Name:  group.Name,
			Nodes: group.Nodes,
			P50Ms: group.P50Ms,
		})
	}

	return result
}

// APISlotArrivalV1 returns the block propagation observations for a slot.
// @Summary Get block propagation for a slot
// @Description Returns when each observing node first saw the block of a slot, as milliseconds after slot start, from Xatu. A slot number resolves to the canonical block when there is one; block_root identifies the block reported on.
// @Description Covers beacon API block and head events, libp2p block gossip and engine API newPayload calls, with per-continent and per-group summaries, mirroring the propagation tab on the slot page.
// @Tags Slot
// @Produce json
// @Param slotOrHash path string true "Slot number or block root (0x-prefixed hex)"
// @Success 200 {object} APISlotArrivalResponse
// @Failure 400 {object} map[string]string "Invalid slot number or root format"
// @Failure 404 {object} map[string]string "Slot not found or Xatu not configured"
// @Failure 503 {object} map[string]string "Propagation data unavailable"
// @Router /v1/slot/{slotOrHash}/arrival [get]
// @ID getSlotArrival
func APISlotArrivalV1(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if xatu.GlobalClient == nil {
		http.Error(w, `{"status": "ERROR: xatu is not configured"}`, http.StatusNotFound)
		return
	}

	dbSlot := resolveSlotOrHash(r.Context(), w, mux.Vars(r)["slotOrHash"])
	if dbSlot == nil {
		return
	}

	execHash := ""
	if len(dbSlot.EthBlockHash) > 0 {
		execHash = fmt.Sprintf("0x%x", dbSlot.EthBlockHash)
	}

	execNumber := uint64(0)
	if dbSlot.EthBlockNumber != nil {
		execNumber = *dbSlot.EthBlockNumber
	}

	blockRoot := fmt.Sprintf("0x%x", dbSlot.Root)

	data, err := handlers.GetSlotArrivalData(r.Context(), dbSlot.Slot, blockRoot, execHash, execNumber)
	if err != nil {
		logrus.WithError(err).Error("failed to load slot arrival data")
		http.Error(w, `{"status": "ERROR: propagation data unavailable"}`, http.StatusServiceUnavailable)
		return
	}

	resp := APISlotArrivalResponse{Status: "OK", Data: newAPISlotArrivalData(blockRoot, data)}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		logrus.WithError(err).Error("failed to encode slot arrival response")
		http.Error(w, `{"status": "ERROR: failed to encode response"}`, http.StatusInternalServerError)
	}
}
