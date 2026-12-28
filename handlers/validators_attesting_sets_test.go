package handlers

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/indexer/beacon/duties"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

type syntheticAttestingSets struct {
	view     *attestingSetView
	prevView *attestingSetView
	names    func(uint64) string
	attested func(phase0.ValidatorIndex) uint8
}

func syntheticAttestingSetValues(rng *rand.Rand, active []phase0.ValidatorIndex, balances []uint32, slashed []duties.ActiveIndiceIndex, core []int, orbit []int) *beacon.EpochStatsValues {
	values := &beacon.EpochStatsValues{
		ActiveIndices:       active,
		EffectiveBalances:   balances,
		SlashedIndices:      slashed,
		ActiveValidators:    uint64(len(active)),
		OrbitCandidateCount: uint64(len(active) - len(core) - len(slashed)),
		CoreEntryBalance:    phase0.Gwei(rng.Intn(2048)) * beacon.EtherGweiFactor,
	}
	for _, balance := range balances {
		values.EffectiveBalance += phase0.Gwei(balance) * beacon.EtherGweiFactor
	}

	values.AttestingCore = make([]duties.ActiveIndiceIndex, len(core))
	attesting := make([]duties.ActiveIndiceIndex, 0, len(core)+len(orbit))
	for i, position := range core {
		values.AttestingCore[i] = duties.ActiveIndiceIndex(position)
		attesting = append(attesting, duties.ActiveIndiceIndex(position))
	}
	for _, position := range orbit {
		attesting = append(attesting, duties.ActiveIndiceIndex(position))
	}
	slices.Sort(attesting)
	values.AttestingIndices = attesting

	return values
}

func buildSyntheticAttestingSetChain(validators int, coreSize int, orbitSize int, epochs int, seed int64) []*attestingSetView {
	rng := rand.New(rand.NewSource(seed))

	active := make([]phase0.ValidatorIndex, 0, validators)
	balances := make([]uint32, 0, validators)
	for index := 0; len(active) < validators; index++ {
		if index%97 == 13 {
			continue
		}
		active = append(active, phase0.ValidatorIndex(index))
		balance := uint32(32)
		switch roll := rng.Intn(100); {
		case roll < 3:
			balance = uint32(64 + rng.Intn(1985))
		case roll < 5:
			balance = uint32(16 + rng.Intn(16))
		}
		balances = append(balances, balance)
	}

	order := rng.Perm(len(active))
	slashedCount := len(active) / 500
	slashed := make([]duties.ActiveIndiceIndex, 0, slashedCount)
	for _, position := range order[len(order)-slashedCount:] {
		slashed = append(slashed, duties.ActiveIndiceIndex(position))
	}
	slices.Sort(slashed)
	eligible := order[:len(order)-slashedCount]

	core := slices.Clone(eligible[:coreSize])
	candidates := slices.Clone(eligible[coreSize:])
	coreChurn := max(1, coreSize/200)

	views := make([]*attestingSetView, epochs)
	for epoch := 0; epoch < epochs; epoch++ {
		if epoch > 0 {
			for i := 0; i < coreChurn; i++ {
				out := rng.Intn(len(core))
				in := rng.Intn(len(candidates))
				core[out], candidates[in] = candidates[in], core[out]
				core = append(core[:out], append(core[out+1:], core[out])...)
			}
		}
		orbit := make([]int, 0, orbitSize)
		for _, i := range rng.Perm(len(candidates))[:orbitSize] {
			orbit = append(orbit, candidates[i])
		}
		views[epoch] = newAttestingSetView(syntheticAttestingSetValues(rng, active, balances, slashed, slices.Clone(core), orbit), false)
	}

	return views
}

func syntheticValidatorName(index uint64) string {
	if index%11 == 0 {
		return ""
	}
	clients := []string{"lighthouse", "prysm", "teku", "nimbus", "lodestar", "grandine"}
	group := index / 1000
	return clients[group%uint64(len(clients))] + "-geth-" + strconv.FormatUint(group, 10)
}

func syntheticAttested(index phase0.ValidatorIndex) uint8 {
	if uint64(index)%37 == 5 {
		return attestedMissed
	}
	return attestedYes
}

func buildSyntheticAttestingSets(validators int, coreSize int, orbitSize int, seed int64) *syntheticAttestingSets {
	views := buildSyntheticAttestingSetChain(validators, coreSize, orbitSize, 2, seed)
	return &syntheticAttestingSets{
		view:     views[1],
		prevView: views[0],
		names:    syntheticValidatorName,
		attested: syntheticAttested,
	}
}

func (s *syntheticAttestingSets) build(epoch uint64) *models.AttestingSetsEpochData {
	setData := &models.AttestingSetsEpochData{Epoch: epoch}
	summary := models.AttestingSetsSummary{CoreSize: 7168, OrbitSize: 1024, HasParticipation: true}
	buildAttestingSetsEpochModel(setData, summary, s.view, s.prevView, s.names, s.attested)
	return setData
}

func decodeAttestingSetsVizPayload(t *testing.T, payload []byte) (*attestingSetsVizJSON, []byte) {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	decoded := &attestingSetsVizJSON{}
	require.NoError(t, json.Unmarshal(raw, decoded))
	return decoded, raw
}

func TestAttestingSetsEpochModel(t *testing.T) {
	synthetic := buildSyntheticAttestingSets(25000, 7168, 1024, 1)
	setData := synthetic.build(10)
	summary := setData.Summary

	require.True(t, setData.IsAvailable)
	require.EqualValues(t, 7168, summary.CoreCount)
	require.EqualValues(t, 1024, summary.OrbitCount)
	require.Len(t, setData.CoreMembers, 7168)
	require.Len(t, setData.OrbitMembers, 1024)
	require.EqualValues(t, 25000/500, summary.IneligibleCount)
	require.EqualValues(t, 25000-7168-1024-50, summary.UnselectedCount)
	require.EqualValues(t, summary.UnselectedCount+summary.IneligibleCount, summary.VizOutsideCount)

	for rank, member := range setData.CoreMembers {
		require.EqualValues(t, rank+1, member.Rank)
		require.EqualValues(t, synthetic.view.core[rank], member.Index)
	}
	require.True(t, slices.IsSortedFunc(setData.OrbitMembers, func(a, b *models.AttestingSetsPageDataMember) int {
		return int(a.Index) - int(b.Index)
	}))

	expect := map[string]uint64{}
	for _, index := range synthetic.view.core {
		if synthetic.prevView.role(index) != attestingRoleCore {
			expect["entered core"]++
		}
	}
	for _, index := range synthetic.view.orbit {
		if synthetic.prevView.role(index) != attestingRoleOrbit {
			expect["entered orbit"]++
		}
	}
	for _, index := range synthetic.prevView.core {
		if synthetic.view.role(index) != attestingRoleCore {
			expect["left core"]++
		}
	}
	for _, index := range synthetic.prevView.orbit {
		if synthetic.view.role(index) != attestingRoleOrbit {
			expect["left orbit"]++
		}
	}
	require.NotZero(t, expect["entered core"])
	require.Greater(t, expect["entered orbit"], uint64(900))
	require.Equal(t, expect["entered core"], summary.EnteredCoreCount)
	require.Equal(t, expect["left core"], summary.LeftCoreCount)
	require.Equal(t, expect["entered orbit"], summary.EnteredOrbitCount)
	require.Equal(t, expect["left orbit"], summary.LeftOrbitCount)
	require.EqualValues(t, len(setData.Changes), summary.ChangeCount)

	viz := setData.Viz
	count := len(viz.Indices)
	require.True(t, slices.IsSorted(viz.Indices))
	require.Len(t, viz.Roles, count)
	require.Len(t, viz.PrevRoles, count)
	require.Len(t, viz.Balances, count)
	require.Len(t, viz.Attested, count)
	require.Len(t, viz.NameRefs, count)
	require.Len(t, viz.CorePositions, 7168)
	for rank, position := range viz.CorePositions {
		require.Equal(t, uint64(synthetic.view.core[rank]), viz.Indices[position])
		require.Equal(t, attestingRoleCore, viz.Roles[position])
	}

	roleCounts := make(map[uint8]int)
	for _, role := range viz.Roles {
		roleCounts[role]++
	}
	require.Equal(t, 7168, roleCounts[attestingRoleCore])
	require.Equal(t, 1024, roleCounts[attestingRoleOrbit])
	require.EqualValues(t, summary.VizOutsideDrawn, roleCounts[attestingRoleCandidate]+roleCounts[attestingRoleIneligible])
	require.LessOrEqual(t, summary.VizOutsideDrawn, uint64(attestingSetsVizOutsideLimit)+summary.LeftCoreCount+summary.LeftOrbitCount)

	drawn := make(map[uint64]struct{}, count)
	for _, index := range viz.Indices {
		drawn[index] = struct{}{}
	}
	for _, change := range setData.Changes {
		if change.ToRole == "candidate" || change.ToRole == "not eligible" {
			require.Contains(t, drawn, change.Index, "a validator that left the set is drawn")
		}
	}

	for i, ref := range viz.NameRefs {
		want := syntheticValidatorName(viz.Indices[i])
		if want == "" {
			require.Zero(t, ref)
		} else {
			require.Equal(t, want, viz.Names[ref-1])
		}
	}

	again := synthetic.build(10)
	require.Equal(t, viz.Indices, again.Viz.Indices, "the sample is deterministic")
}

func TestAttestingSetsSampleStableAcrossEpochs(t *testing.T) {
	synthetic := buildSyntheticAttestingSets(60000, 7168, 1024, 2)
	current := synthetic.build(11)
	shifted := &syntheticAttestingSets{view: synthetic.prevView, prevView: synthetic.view, names: synthetic.names, attested: synthetic.attested}
	previous := shifted.build(10)

	currentSet := make(map[uint64]struct{}, len(current.Viz.Indices))
	for _, index := range current.Viz.Indices {
		currentSet[index] = struct{}{}
	}
	shared := 0
	for _, index := range previous.Viz.Indices {
		if _, ok := currentSet[index]; ok {
			shared++
		}
	}
	require.Greater(t, shared, len(previous.Viz.Indices)*9/10, "consecutive epochs draw mostly the same validators")
}

func TestAttestingSetsVizPayloadBounded(t *testing.T) {
	for _, validators := range []int{25000, 1000000} {
		t.Run(strconv.Itoa(validators), func(t *testing.T) {
			if validators > 100000 && testing.Short() {
				t.Skip("large registry")
			}
			setData := buildSyntheticAttestingSets(validators, 7168, 1024, 3).build(12)
			payload, err := encodeAttestingSetsVizPayload(setData)
			require.NoError(t, err)

			decoded, raw := decodeAttestingSetsVizPayload(t, payload)
			require.Less(t, len(raw), 1<<20, "raw json under 1 MB")
			require.Less(t, len(payload), 256<<10, "gzipped json under 256 KB")
			t.Logf("validators=%d points=%d raw=%d gzip=%d", validators, len(decoded.IndexDeltas), len(raw), len(payload))

			require.EqualValues(t, 12, decoded.Epoch)
			require.True(t, decoded.HasPrev)
			require.Len(t, decoded.Roles, len(decoded.IndexDeltas))
			require.Len(t, decoded.PrevRoles, len(decoded.IndexDeltas))
			require.Len(t, decoded.Attested, len(decoded.IndexDeltas))
			require.Len(t, decoded.Balances, len(decoded.IndexDeltas))
			require.Len(t, decoded.NameRefs, len(decoded.IndexDeltas))
			require.Equal(t, setData.Viz.CorePositions, decoded.CoreOrder)
			require.Equal(t, setData.Summary.VizOutsideCount, decoded.OutsideCount)

			var index uint64
			for i, delta := range decoded.IndexDeltas {
				index += delta
				require.Equal(t, setData.Viz.Indices[i], index)
			}
		})
	}
}

func TestAttestingSetsVizPayloadServing(t *testing.T) {
	setData := buildSyntheticAttestingSets(5000, 512, 128, 4).build(7)
	payload, err := encodeAttestingSetsVizPayload(setData)
	require.NoError(t, err)
	_, raw := decodeAttestingSetsVizPayload(t, payload)

	serve := func(header http.Header) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/validators/attesting_sets/data?epoch=7", nil)
		for key, values := range header {
			req.Header[key] = values
		}
		rec := httptest.NewRecorder()
		serveAttestingSetsVizPayload(rec, req, setData, payload, 12*time.Second)
		return rec
	}

	gz := serve(http.Header{"Accept-Encoding": {"gzip, deflate"}})
	require.Equal(t, http.StatusOK, gz.Code)
	require.Equal(t, "gzip", gz.Header().Get("Content-Encoding"))
	require.Equal(t, "public, max-age=12", gz.Header().Get("Cache-Control"))
	require.Equal(t, payload, gz.Body.Bytes())
	etag := gz.Header().Get("ETag")
	require.NotEmpty(t, etag)

	plain := serve(http.Header{})
	require.Equal(t, http.StatusOK, plain.Code)
	require.Empty(t, plain.Header().Get("Content-Encoding"))
	require.Equal(t, raw, plain.Body.Bytes())

	notModified := serve(http.Header{"If-None-Match": {etag}})
	require.Equal(t, http.StatusNotModified, notModified.Code)
	require.Zero(t, notModified.Body.Len())

	setData.IsFinal = true
	final := serve(http.Header{"Accept-Encoding": {"gzip"}})
	require.Equal(t, "public, max-age=86400, immutable", final.Header().Get("Cache-Control"))
}

func TestAttestingSetsVizPayloadCached(t *testing.T) {
	utils.Config = &types.Config{}
	if services.GlobalFrontendCache == nil {
		require.NoError(t, services.StartFrontendCache(logrus.New()))
	}

	setData := buildSyntheticAttestingSets(5000, 512, 128, 5).build(900001)
	first, err := getAttestingSetsVizPayload(setData, time.Minute)
	require.NoError(t, err)

	setData.Viz.Indices = nil
	cached, err := getAttestingSetsVizPayload(setData, time.Minute)
	require.NoError(t, err)
	require.Equal(t, first, cached, "the encoded payload of an epoch is served from the page cache")
}

func TestAttestingSetsPagination(t *testing.T) {
	setData := buildSyntheticAttestingSets(25000, 7168, 1024, 6).build(20)

	page := func(args string) *models.AttestingSetsPageData {
		values, err := url.ParseQuery(args)
		require.NoError(t, err)
		query, err := parseAttestingSetsQuery(values)
		require.NoError(t, err)
		pageData := &models.AttestingSetsPageData{Epoch: 20}
		fillAttestingSetsRows(pageData, setData, query)
		return pageData
	}

	first := page("epoch=20")
	require.Len(t, first.CoreRows, 50)
	require.EqualValues(t, 7168, first.FilteredCount)
	require.EqualValues(t, 1, first.FirstItem)
	require.EqualValues(t, 50, first.LastItem)
	require.EqualValues(t, 1, first.CoreRows[0].Rank)
	require.NotNil(t, first.Pager)
	require.EqualValues(t, 144, first.Pager.TotalPages)
	require.Contains(t, first.Pager.NextLink, "epoch=20")
	require.Contains(t, first.Pager.NextLink, "p=2")

	third := page("epoch=20&c=25&p=3")
	require.Len(t, third.CoreRows, 25)
	require.EqualValues(t, 51, third.CoreRows[0].Rank)
	require.EqualValues(t, 51, third.FirstItem)

	capped := page("c=5000")
	require.Len(t, capped.CoreRows, attestingSetsMaxPageSize)

	last := page("t=orbit&c=100&p=11")
	require.Len(t, last.OrbitRows, 24)
	require.EqualValues(t, 1001, last.FirstItem)
	require.Contains(t, last.Pager.PrevLink, "t=orbit")

	beyond := page("t=orbit&p=99")
	require.Empty(t, beyond.OrbitRows)
	require.Zero(t, beyond.LastItem)

	target := setData.OrbitMembers[17]
	byIndex := page("t=orbit&q=" + strconv.FormatUint(target.Index, 10))
	require.Len(t, byIndex.OrbitRows, 1)
	require.Equal(t, target.Index, byIndex.OrbitRows[0].Index)
	require.Nil(t, byIndex.Pager)

	byName := page("q=TEKU-geth&c=100")
	require.NotEmpty(t, byName.CoreRows)
	for _, row := range byName.CoreRows {
		require.Contains(t, row.Name, "teku-geth")
	}
	if byName.Pager != nil {
		require.Contains(t, byName.Pager.NextLink, "q=TEKU-geth")
	}

	changes := page("t=changes&c=10")
	require.Len(t, changes.ChangeRows, 10)
	require.EqualValues(t, len(setData.Changes), changes.FilteredCount)

	none := page("q=nobody-here")
	require.Empty(t, none.CoreRows)
	require.Zero(t, none.FilteredCount)
}

func TestAttestingSetViewRoles(t *testing.T) {
	synthetic := buildSyntheticAttestingSets(5000, 512, 128, 7)
	view := synthetic.view

	for rank, index := range view.core {
		require.Equal(t, attestingRoleCore, view.role(index))
		require.EqualValues(t, rank+1, view.members[index])
	}
	for _, index := range view.orbit {
		require.Equal(t, attestingRoleOrbit, view.role(index))
	}
	for _, position := range view.values.SlashedIndices {
		require.Equal(t, attestingRoleIneligible, view.role(view.values.ActiveIndices[position]))
	}
	require.Equal(t, attestingRoleInactive, view.role(13))
	require.Equal(t, attestingRoleInactive, view.role(1<<40))
	require.Zero(t, view.effectiveBalance(13))
}

func BenchmarkAttestingSetsEpochModel(b *testing.B) {
	for _, validators := range []int{25000, 1000000} {
		synthetic := buildSyntheticAttestingSets(validators, 7168, 1024, 8)
		b.Run(strconv.Itoa(validators), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				synthetic.build(30)
			}
		})
	}
}
