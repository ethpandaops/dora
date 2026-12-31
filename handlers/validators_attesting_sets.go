package handlers

import (
	"bytes"
	"compress/gzip"
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"
)

const (
	attestingRoleCore uint8 = iota
	attestingRoleOrbit
	attestingRoleCandidate
	attestingRoleIneligible
	attestingRoleInactive
)

const (
	attestedUnknown uint8 = iota
	attestedYes
	attestedMissed
	attestedPending
)

const (
	attestingSetsVizOutsideLimit = 16384
	attestingSetsVizTopBalance   = 2048
	attestingSetsVizSeed         = 0x6f72626974
	attestingSetsDefaultPageSize = 50
	attestingSetsMaxPageSize     = 100
	attestingSetsFinalCacheTime  = time.Hour
	attestingSetsRoleCacheEpochs = 4
)

var attestingRoleNames = map[uint8]string{
	attestingRoleCore:       "core",
	attestingRoleOrbit:      "orbit",
	attestingRoleCandidate:  "candidate",
	attestingRoleIneligible: "not eligible",
	attestingRoleInactive:   "not active",
}

type attestingSetsQuery struct {
	epoch    uint64
	hasEpoch bool
	tab      string
	filter   string
	pageSize uint64
	pageIdx  uint64
}

// ValidatorsAttestingSets will return the Izar core and orbit page using a go template
func ValidatorsAttestingSets(w http.ResponseWriter, r *http.Request) {
	var templateFiles = append(layoutTemplateFiles,
		"validators_attesting_sets/validators_attesting_sets.html",
		"_shared/pager.html",
		"_svg/professor.html",
	)

	var pageTemplate = templates.GetTemplate(templateFiles...)
	data := InitPageData(w, r, "validators", "/validators/attesting_sets", "Core & Orbit", templateFiles)

	query, err := parseAttestingSetsQuery(r.URL.Query())
	if err != nil {
		handlePageError(w, r, err)
		return
	}

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 2)
	if pageError == nil {
		data.Data, pageError = getAttestingSetsPageData(query)
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "validators_attesting_sets.go", "Core & Orbit", "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}

// ValidatorsAttestingSetsData returns the compact data of the orbital view of an epoch as json
func ValidatorsAttestingSetsData(w http.ResponseWriter, r *http.Request) {
	epoch, err := strconv.ParseUint(r.URL.Query().Get("epoch"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid epoch", http.StatusBadRequest)
		return
	}

	if err := services.GlobalCallRateLimiter.CheckCallLimit(r, 1); err != nil {
		http.Error(w, "Too many requests", http.StatusTooManyRequests)
		return
	}

	setData, err := getAttestingSetsEpochData(epoch)
	if err != nil {
		logrus.WithError(err).Error("error building attesting sets data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	if !setData.IsAvailable {
		http.Error(w, setData.UnavailableReason, http.StatusNotFound)
		return
	}

	cacheTimeout := attestingSetsCacheTimeout()
	if setData.IsFinal {
		cacheTimeout = attestingSetsFinalCacheTime
	}

	payload, err := getAttestingSetsVizPayload(setData, cacheTimeout)
	if err != nil {
		logrus.WithError(err).Error("error encoding attesting sets data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}

	serveAttestingSetsVizPayload(w, r, setData, payload, cacheTimeout)
}

func serveAttestingSetsVizPayload(w http.ResponseWriter, r *http.Request, setData *models.AttestingSetsEpochData, payload []byte, cacheTimeout time.Duration) {
	etagHash := fnv.New64a()
	etagHash.Write(payload)
	etag := fmt.Sprintf(`"as-%d-%x"`, setData.Epoch, etagHash.Sum64())

	header := w.Header()
	header.Set("Content-Type", "application/json")
	header.Set("Vary", "Accept-Encoding")
	header.Set("ETag", etag)
	if setData.IsFinal {
		header.Set("Cache-Control", "public, max-age=86400, immutable")
	} else {
		header.Set("Cache-Control", fmt.Sprintf("public, max-age=%d", max(1, int(cacheTimeout.Seconds()))))
	}

	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		header.Set("Content-Encoding", "gzip")
		header.Set("Content-Length", strconv.Itoa(len(payload)))
		w.Write(payload)
		return
	}

	reader, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	if _, err := io.Copy(w, reader); err != nil {
		logrus.WithError(err).Debug("error writing attesting sets data")
	}
}

func parseAttestingSetsQuery(urlArgs url.Values) (*attestingSetsQuery, error) {
	query := &attestingSetsQuery{
		tab:      "core",
		pageSize: attestingSetsDefaultPageSize,
		pageIdx:  1,
	}

	if epochStr := urlArgs.Get("epoch"); epochStr != "" {
		parsed, err := strconv.ParseUint(epochStr, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid epoch: %v", epochStr)
		}
		query.epoch = parsed
		query.hasEpoch = true
	}

	switch tab := urlArgs.Get("t"); tab {
	case "orbit", "changes":
		query.tab = tab
	}

	query.filter = strings.TrimSpace(urlArgs.Get("q"))
	if len(query.filter) > 100 {
		query.filter = query.filter[:100]
	}

	if c, err := strconv.ParseUint(urlArgs.Get("c"), 10, 64); err == nil && c > 0 {
		query.pageSize = min(c, attestingSetsMaxPageSize)
	}
	if p, err := strconv.ParseUint(urlArgs.Get("p"), 10, 64); err == nil && p > 0 {
		query.pageIdx = p
	}

	return query, nil
}

func attestingSetsCacheTimeout() time.Duration {
	specs := services.GlobalBeaconService.GetChainState().GetSpecs()
	if specs != nil && specs.SlotDurationMs > 0 {
		return time.Duration(specs.SlotDurationMs) * time.Millisecond
	}

	return 12 * time.Second
}

func getAttestingSetsPageData(query *attestingSetsQuery) (*models.AttestingSetsPageData, error) {
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	currentEpoch := chainState.CurrentEpoch()

	pageData := &models.AttestingSetsPageData{
		Epoch:        query.epoch,
		CurrentEpoch: uint64(currentEpoch),
		Tab:          query.tab,
		Filter:       query.filter,
		PageSize:     query.pageSize,
	}

	if specs.IzarForkEpoch == nil || *specs.IzarForkEpoch == math.MaxUint64 {
		pageData.UnavailableReason = "The Izar fork is not scheduled on this network, so there are no attesting sets."
		return pageData, nil
	}

	izarForkEpoch := phase0.Epoch(*specs.IzarForkEpoch)
	pageData.IzarForkEpoch = uint64(izarForkEpoch)
	pageData.IsIzarActive = specs.IsIzarActive(currentEpoch)
	pageData.AvailableEpochs = listAttestingSetEpochs(currentEpoch, izarForkEpoch)

	if !query.hasEpoch {
		pageData.Epoch = uint64(currentEpoch)
		for _, epoch := range pageData.AvailableEpochs {
			if epoch <= uint64(currentEpoch) {
				pageData.Epoch = epoch
				break
			}
		}
	}

	epoch := phase0.Epoch(pageData.Epoch)
	if epoch > izarForkEpoch {
		pageData.HasPrevEpoch = true
		pageData.PrevEpoch = uint64(epoch - 1)
	}
	if epoch <= currentEpoch {
		pageData.HasNextEpoch = true
		pageData.NextEpoch = uint64(epoch + 1)
	}

	setData, err := getAttestingSetsEpochData(pageData.Epoch)
	if err != nil {
		return nil, err
	}

	finishAttestingSetsPageData(pageData, query, setData)

	return pageData, nil
}

func finishAttestingSetsPageData(pageData *models.AttestingSetsPageData, query *attestingSetsQuery, setData *models.AttestingSetsEpochData) {
	viewArgs := url.Values{}
	if query.tab != "core" {
		viewArgs.Set("t", query.tab)
	}
	if query.filter != "" {
		viewArgs.Set("q", query.filter)
	}
	if query.pageSize != attestingSetsDefaultPageSize {
		viewArgs.Set("c", strconv.FormatUint(query.pageSize, 10))
	}
	pageData.ViewQuery = viewArgs.Encode()

	epochLink := func(epoch uint64) string {
		link := "/validators/attesting_sets?epoch=" + strconv.FormatUint(epoch, 10)
		if pageData.ViewQuery != "" {
			link += "&" + pageData.ViewQuery
		}
		return link
	}
	if pageData.HasPrevEpoch {
		pageData.PrevEpochLink = epochLink(pageData.PrevEpoch)
	}
	if pageData.HasNextEpoch {
		pageData.NextEpochLink = epochLink(pageData.NextEpoch)
	}

	if !setData.IsAvailable {
		pageData.UnavailableReason = setData.UnavailableReason
		return
	}

	pageData.IsAvailable = true
	pageData.Summary = &setData.Summary
	fillAttestingSetsRows(pageData, setData, query)
}

func fillAttestingSetsRows(pageData *models.AttestingSetsPageData, setData *models.AttestingSetsEpochData, query *attestingSetsQuery) {
	match := attestingSetsFilter(query.filter)

	offset := (query.pageIdx - 1) * query.pageSize
	var total uint64
	var count uint64
	window := func(matched bool) bool {
		if !matched {
			return false
		}
		total++
		return total > offset && count < query.pageSize
	}

	switch query.tab {
	case "orbit":
		pageData.OrbitRows = make([]*models.AttestingSetsPageDataMember, 0, query.pageSize)
		for _, member := range setData.OrbitMembers {
			if window(match(member.Index, member.Name)) {
				pageData.OrbitRows = append(pageData.OrbitRows, member)
				count++
			}
		}
	case "changes":
		pageData.ChangeRows = make([]*models.AttestingSetsPageDataChange, 0, query.pageSize)
		for _, change := range setData.Changes {
			if window(match(change.Index, change.Name)) {
				pageData.ChangeRows = append(pageData.ChangeRows, change)
				count++
			}
		}
	default:
		pageData.CoreRows = make([]*models.AttestingSetsPageDataMember, 0, query.pageSize)
		for _, member := range setData.CoreMembers {
			if window(match(member.Index, member.Name)) {
				pageData.CoreRows = append(pageData.CoreRows, member)
				count++
			}
		}
	}

	pageData.FilteredCount = total
	if count > 0 {
		pageData.FirstItem = offset + 1
		pageData.LastItem = offset + count
	}

	totalPages := (total + query.pageSize - 1) / query.pageSize
	if totalPages > 1 {
		params := []models.UrlParam{{Key: "epoch", Value: strconv.FormatUint(pageData.Epoch, 10)}}
		if query.tab != "core" {
			params = append(params, models.UrlParam{Key: "t", Value: query.tab})
		}
		if query.filter != "" {
			params = append(params, models.UrlParam{Key: "q", Value: query.filter})
		}
		params = append(params, models.UrlParam{Key: "c", Value: strconv.FormatUint(query.pageSize, 10)})
		pageData.Pager = buildOffsetPager("/validators/attesting_sets", params, min(query.pageIdx, totalPages), totalPages)
	}
}

func attestingSetsFilter(filter string) func(index uint64, name string) bool {
	if filter == "" {
		return func(uint64, string) bool { return true }
	}

	if index, err := strconv.ParseUint(filter, 10, 64); err == nil {
		return func(i uint64, _ string) bool { return i == index }
	}

	needle := strings.ToLower(filter)
	return func(_ uint64, name string) bool {
		return name != "" && strings.Contains(strings.ToLower(name), needle)
	}
}

func getAttestingSetsEpochData(epoch uint64) (*models.AttestingSetsEpochData, error) {
	setData := &models.AttestingSetsEpochData{}
	pageCacheKey := fmt.Sprintf("attesting_sets:%v", epoch)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, setData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		setData := buildAttestingSetsEpochData(pageCall.CallCtx, phase0.Epoch(epoch))
		pageCall.CacheTimeout = attestingSetsCacheTimeout()
		if setData.IsFinal {
			pageCall.CacheTimeout = attestingSetsFinalCacheTime
		}
		return setData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.AttestingSetsEpochData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		setData = resData
	}
	return setData, pageErr
}

func getAttestingSetsVizPayload(setData *models.AttestingSetsEpochData, cacheTimeout time.Duration) ([]byte, error) {
	payload := []byte{}
	pageCacheKey := fmt.Sprintf("attesting_sets_data:%v", setData.Epoch)
	var buildErr error
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, &payload, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		encoded, err := encodeAttestingSetsVizPayload(setData)
		if err != nil {
			buildErr = err
			pageCall.CacheTimeout = -1
			return &encoded
		}
		pageCall.CacheTimeout = cacheTimeout
		return &encoded
	})
	if pageErr != nil {
		return nil, pageErr
	}
	if buildErr != nil {
		return nil, buildErr
	}
	resData, resOk := pageRes.(*[]byte)
	if !resOk || len(*resData) == 0 {
		return nil, ErrInvalidPageModel
	}
	return *resData, nil
}

type attestingSetsVizJSON struct {
	Epoch        uint64   `json:"epoch"`
	CoreSize     uint64   `json:"coreSize"`
	OrbitSize    uint64   `json:"orbitSize"`
	HasPrev      bool     `json:"hasPrev"`
	OutsideCount uint64   `json:"outsideCount"`
	OutsideDrawn uint64   `json:"outsideDrawn"`
	IndexDeltas  []uint64 `json:"indexDeltas"`
	Roles        []byte   `json:"roles"`
	PrevRoles    []byte   `json:"prevRoles"`
	Attested     []byte   `json:"attested"`
	Balances     []uint32 `json:"balances"`
	NameRefs     []uint32 `json:"nameRefs"`
	Names        []string `json:"names"`
	CoreOrder    []uint32 `json:"coreOrder"`
}

func encodeAttestingSetsVizPayload(setData *models.AttestingSetsEpochData) ([]byte, error) {
	viz := &setData.Viz
	deltas := make([]uint64, len(viz.Indices))
	var last uint64
	for i, index := range viz.Indices {
		deltas[i] = index - last
		last = index
	}

	payload := &attestingSetsVizJSON{
		Epoch:        setData.Epoch,
		CoreSize:     setData.Summary.CoreSize,
		OrbitSize:    setData.Summary.OrbitSize,
		HasPrev:      setData.Summary.HasPreviousSet,
		OutsideCount: setData.Summary.VizOutsideCount,
		OutsideDrawn: setData.Summary.VizOutsideDrawn,
		IndexDeltas:  deltas,
		Roles:        viz.Roles,
		Attested:     viz.Attested,
		Balances:     viz.Balances,
		NameRefs:     viz.NameRefs,
		Names:        viz.Names,
		CoreOrder:    viz.CorePositions,
	}
	if setData.Summary.HasPreviousSet {
		payload.PrevRoles = viz.PrevRoles
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(encoded); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	return compressed.Bytes(), nil
}

type attestingSetView struct {
	values    *beacon.EpochStatsValues
	core      []phase0.ValidatorIndex
	orbit     []phase0.ValidatorIndex
	isPrecalc bool
	members   map[phase0.ValidatorIndex]uint32
	slashed   map[phase0.ValidatorIndex]struct{}
}

func newAttestingSetView(values *beacon.EpochStatsValues, isPrecalc bool) *attestingSetView {
	core, orbit, ok := values.GetCoreAndOrbit()
	if !ok {
		return nil
	}

	view := &attestingSetView{
		values:    values,
		core:      core,
		orbit:     orbit,
		isPrecalc: isPrecalc,
		members:   make(map[phase0.ValidatorIndex]uint32, len(core)+len(orbit)),
		slashed:   make(map[phase0.ValidatorIndex]struct{}, len(values.SlashedIndices)),
	}
	for _, index := range orbit {
		view.members[index] = 0
	}
	for rank, index := range core {
		view.members[index] = uint32(rank + 1)
	}
	for _, position := range values.SlashedIndices {
		if int(position) < len(values.ActiveIndices) {
			view.slashed[values.ActiveIndices[position]] = struct{}{}
		}
	}

	return view
}

func loadAttestingSetView(ctx context.Context, epoch phase0.Epoch) *attestingSetView {
	beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
	epochStats := beaconIndexer.GetEpochStats(epoch, nil)
	if epochStats == nil {
		return nil
	}

	values := epochStats.GetValues(false)
	if !values.HasCoreAndOrbit() {
		values = epochStats.GetOrLoadValues(ctx, beaconIndexer, false, false)
	}
	if values.HasCoreAndOrbit() {
		return newAttestingSetView(values, false)
	}

	values = epochStats.GetValues(true)
	if !values.HasCoreAndOrbit() {
		return nil
	}

	return newAttestingSetView(values, true)
}

func (v *attestingSetView) position(index phase0.ValidatorIndex) (int, bool) {
	return slices.BinarySearch(v.values.ActiveIndices, index)
}

func (v *attestingSetView) role(index phase0.ValidatorIndex) uint8 {
	if rank, ok := v.members[index]; ok {
		if rank > 0 {
			return attestingRoleCore
		}
		return attestingRoleOrbit
	}
	if _, ok := v.slashed[index]; ok {
		return attestingRoleIneligible
	}
	if _, ok := v.position(index); ok {
		return attestingRoleCandidate
	}

	return attestingRoleInactive
}

func (v *attestingSetView) effectiveBalanceEth(index phase0.ValidatorIndex) uint32 {
	if position, ok := v.position(index); ok {
		return v.values.EffectiveBalances[position]
	}

	return 0
}

func (v *attestingSetView) effectiveBalance(index phase0.ValidatorIndex) uint64 {
	return uint64(v.effectiveBalanceEth(index)) * beacon.EtherGweiFactor
}

func listAttestingSetEpochs(currentEpoch phase0.Epoch, izarForkEpoch phase0.Epoch) []uint64 {
	beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
	epochs := make([]uint64, 0, 8)
	for epoch := currentEpoch + 1; epoch >= izarForkEpoch && epoch+64 > currentEpoch; epoch-- {
		if epochStats := beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil && epochStats.GetValues(true).HasCoreAndOrbit() {
			epochs = append(epochs, uint64(epoch))
		}
		if epoch == 0 {
			break
		}
	}

	return epochs
}

func getAttestedStatus(epoch phase0.Epoch, currentEpoch phase0.Epoch, index phase0.ValidatorIndex) uint8 {
	chainState := services.GlobalBeaconService.GetChainState()
	activity, oldestEpoch := services.GlobalBeaconService.GetBeaconIndexer().GetValidatorActivity(index)
	for _, entry := range activity {
		if entry.VoteBlock == nil {
			continue
		}
		if chainState.EpochOfSlot(entry.VoteBlock.Slot-phase0.Slot(entry.VoteDelay)) == epoch {
			return attestedYes
		}
	}

	if epoch+1 >= currentEpoch {
		return attestedPending
	}
	if epoch < oldestEpoch {
		return attestedUnknown
	}

	return attestedMissed
}

func buildAttestingSetsEpochData(ctx context.Context, epoch phase0.Epoch) *models.AttestingSetsEpochData {
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	currentEpoch := chainState.CurrentEpoch()

	setData := &models.AttestingSetsEpochData{
		Epoch: uint64(epoch),
	}

	if specs.IzarForkEpoch == nil || *specs.IzarForkEpoch == math.MaxUint64 {
		setData.UnavailableReason = "The Izar fork is not scheduled on this network, so there are no attesting sets."
		return setData
	}

	izarForkEpoch := phase0.Epoch(*specs.IzarForkEpoch)
	if epoch < izarForkEpoch {
		setData.UnavailableReason = fmt.Sprintf("Epoch %v is before the Izar fork (epoch %v), so it has no attesting set.", epoch, izarForkEpoch)
		return setData
	}

	view := loadAttestingSetView(ctx, epoch)
	if view == nil {
		setData.UnavailableReason = fmt.Sprintf("Dora holds no attesting set for epoch %v. Only the attesting sets of recent epochs, taken from the beacon states the indexer loaded, are kept.", epoch)
		return setData
	}

	var prevView *attestingSetView
	if epoch > izarForkEpoch {
		prevView = loadAttestingSetView(ctx, epoch-1)
	}

	summary := models.AttestingSetsSummary{
		CoreSize:       specs.CoreSizeAt(epoch),
		OrbitSize:      specs.OrbitSize,
		IsPendingEpoch: epoch+1 >= currentEpoch,
	}

	_, oldestActivityEpoch := services.GlobalBeaconService.GetBeaconIndexer().GetValidatorActivity(0)
	switch {
	case epoch > currentEpoch:
		summary.ParticipationNote = "This epoch has not started yet."
	case epoch < oldestActivityEpoch:
		summary.ParticipationNote = fmt.Sprintf("Dora only keeps attestation activity from epoch %v on, so participation is unknown for this epoch.", oldestActivityEpoch)
	default:
		summary.HasParticipation = true
		if summary.IsPendingEpoch {
			summary.ParticipationNote = "Attestations for this epoch can still be included, so missing votes are shown as pending."
		}
	}

	attestedOf := func(index phase0.ValidatorIndex) uint8 {
		if !summary.HasParticipation {
			return attestedUnknown
		}
		return getAttestedStatus(epoch, currentEpoch, index)
	}

	buildAttestingSetsEpochModel(setData, summary, view, prevView, services.GlobalBeaconService.GetValidatorName, attestedOf)

	finalizedEpoch, _ := chainState.GetFinalizedCheckpoint()
	setData.IsFinal = epoch < finalizedEpoch && !summary.IsPendingEpoch && !view.isPrecalc && (prevView != nil || epoch == izarForkEpoch)

	return setData
}

func buildAttestingSetsEpochModel(setData *models.AttestingSetsEpochData, summary models.AttestingSetsSummary, view, prevView *attestingSetView, nameOf func(uint64) string, attestedOf func(phase0.ValidatorIndex) uint8) {
	setData.IsAvailable = true

	summary.CoreCount = uint64(len(view.core))
	summary.OrbitCount = uint64(len(view.orbit))
	summary.OrbitCandidateCount = view.values.OrbitCandidateCount
	summary.ActiveCount = uint64(len(view.values.ActiveIndices))
	summary.ActiveBalance = uint64(view.values.EffectiveBalance)
	if !view.isPrecalc {
		summary.HasCoreEntryBalance = true
		summary.CoreEntryBalance = uint64(view.values.CoreEntryBalance)
	}
	summary.HasPreviousSet = prevView != nil

	changeOf := func(index phase0.ValidatorIndex, role uint8) string {
		if prevView == nil {
			return ""
		}
		prevRole := prevView.role(index)
		if prevRole == role {
			return ""
		}
		return attestingRoleNames[prevRole]
	}

	attested := make(map[phase0.ValidatorIndex]uint8, len(view.core)+len(view.orbit))

	setData.CoreMembers = make([]*models.AttestingSetsPageDataMember, len(view.core))
	for rank, index := range view.core {
		member := &models.AttestingSetsPageDataMember{
			Index:            uint64(index),
			Name:             nameOf(uint64(index)),
			EffectiveBalance: view.effectiveBalance(index),
			Rank:             uint64(rank + 1),
			Attested:         attestedOf(index),
			Change:           changeOf(index, attestingRoleCore),
		}
		setData.CoreMembers[rank] = member
		summary.CoreBalance += member.EffectiveBalance
		if member.Attested == attestedYes {
			summary.CoreAttestedCount++
		}
		attested[index] = member.Attested
	}

	orbit := slices.Clone(view.orbit)
	slices.Sort(orbit)
	setData.OrbitMembers = make([]*models.AttestingSetsPageDataMember, len(orbit))
	for i, index := range orbit {
		member := &models.AttestingSetsPageDataMember{
			Index:            uint64(index),
			Name:             nameOf(uint64(index)),
			EffectiveBalance: view.effectiveBalance(index),
			Attested:         attestedOf(index),
			Change:           changeOf(index, attestingRoleOrbit),
		}
		setData.OrbitMembers[i] = member
		summary.OrbitBalance += member.EffectiveBalance
		if member.Attested == attestedYes {
			summary.OrbitAttestedCount++
		}
		attested[index] = member.Attested
	}

	if summary.ActiveBalance > 0 {
		summary.CoreBalancePercent = float64(summary.CoreBalance) * 100 / float64(summary.ActiveBalance)
		summary.OrbitBalancePercent = float64(summary.OrbitBalance) * 100 / float64(summary.ActiveBalance)
	}

	var leftActive []phase0.ValidatorIndex
	if prevView != nil {
		setData.Changes = make([]*models.AttestingSetsPageDataChange, 0)
		memberCount := len(view.core) + len(view.orbit) + len(prevView.core) + len(prevView.orbit)
		seen := make(map[phase0.ValidatorIndex]struct{}, memberCount)
		members := make([]phase0.ValidatorIndex, 0, memberCount)
		members = append(members, view.core...)
		members = append(members, orbit...)
		members = append(members, prevView.core...)
		members = append(members, prevView.orbit...)
		for _, index := range members {
			if _, ok := seen[index]; ok {
				continue
			}
			seen[index] = struct{}{}

			fromRole := prevView.role(index)
			toRole := view.role(index)
			if fromRole == toRole {
				continue
			}

			switch toRole {
			case attestingRoleCore:
				summary.EnteredCoreCount++
			case attestingRoleOrbit:
				summary.EnteredOrbitCount++
			case attestingRoleCandidate, attestingRoleIneligible:
				leftActive = append(leftActive, index)
			}
			switch fromRole {
			case attestingRoleCore:
				summary.LeftCoreCount++
			case attestingRoleOrbit:
				summary.LeftOrbitCount++
			}

			balance := view.effectiveBalance(index)
			if balance == 0 {
				balance = prevView.effectiveBalance(index)
			}
			setData.Changes = append(setData.Changes, &models.AttestingSetsPageDataChange{
				Index:            uint64(index),
				Name:             nameOf(uint64(index)),
				EffectiveBalance: balance,
				FromRole:         attestingRoleNames[fromRole],
				ToRole:           attestingRoleNames[toRole],
			})
		}
		summary.ChangeCount = uint64(len(setData.Changes))
	}

	outside := sampleAttestingSetsOutside(view, &summary, leftActive)
	setData.Viz = buildAttestingSetsViz(view, prevView, outside, attested, nameOf)
	setData.Summary = summary
}

type attestingSetsSampleItem struct {
	index phase0.ValidatorIndex
	key   uint64
}

type attestingSetsSampleHeap []attestingSetsSampleItem

func (h attestingSetsSampleHeap) Len() int           { return len(h) }
func (h attestingSetsSampleHeap) Less(i, j int) bool { return h[i].key < h[j].key }
func (h attestingSetsSampleHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *attestingSetsSampleHeap) Push(x any)        { *h = append(*h, x.(attestingSetsSampleItem)) }
func (h *attestingSetsSampleHeap) Pop() any {
	old := *h
	item := old[len(old)-1]
	*h = old[:len(old)-1]
	return item
}

func (h *attestingSetsSampleHeap) offer(item attestingSetsSampleItem, limit int) {
	if h.Len() < limit {
		heap.Push(h, item)
	} else if limit > 0 && item.key > (*h)[0].key {
		(*h)[0] = item
		heap.Fix(h, 0)
	}
}

func attestingSetsSampleHash(index phase0.ValidatorIndex) uint64 {
	z := uint64(index) + attestingSetsVizSeed + 0x9e3779b97f4a7c15
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// sampleAttestingSetsOutside counts the active validators outside the core and orbit and returns the ones drawn in the orbital view.
func sampleAttestingSetsOutside(view *attestingSetView, summary *models.AttestingSetsSummary, forced []phase0.ValidatorIndex) []phase0.ValidatorIndex {
	values := view.values
	count := len(values.ActiveIndices)
	inSet := make([]uint64, (count+63)/64)
	for _, position := range values.AttestingIndices {
		inSet[position/64] |= 1 << (position % 64)
	}
	slashed := make([]uint64, (count+63)/64)
	for _, position := range values.SlashedIndices {
		if int(position) < count {
			slashed[position/64] |= 1 << (position % 64)
		}
	}

	top := make(attestingSetsSampleHeap, 0, attestingSetsVizTopBalance)
	uniform := make(attestingSetsSampleHeap, 0, attestingSetsVizOutsideLimit)
	for position, index := range values.ActiveIndices {
		word, bit := position/64, uint64(1)<<(position%64)
		if inSet[word]&bit != 0 {
			continue
		}

		balance := values.EffectiveBalances[position]
		if slashed[word]&bit != 0 {
			summary.IneligibleCount++
		} else {
			summary.UnselectedCount++
			summary.UnselectedBalance += uint64(balance) * beacon.EtherGweiFactor
		}

		hash := attestingSetsSampleHash(index)
		top.offer(attestingSetsSampleItem{index: index, key: uint64(balance)<<52 | hash>>12}, attestingSetsVizTopBalance)
		uniform.offer(attestingSetsSampleItem{index: index, key: ^hash}, attestingSetsVizOutsideLimit)
	}
	summary.VizOutsideCount = summary.UnselectedCount + summary.IneligibleCount

	selected := make(map[phase0.ValidatorIndex]struct{}, attestingSetsVizOutsideLimit+len(forced))
	for _, item := range top {
		selected[item.index] = struct{}{}
	}
	slices.SortFunc(uniform, func(a, b attestingSetsSampleItem) int {
		switch {
		case a.key > b.key:
			return -1
		case a.key < b.key:
			return 1
		}
		return 0
	})
	for _, item := range uniform {
		if len(selected) >= attestingSetsVizOutsideLimit {
			break
		}
		selected[item.index] = struct{}{}
	}
	for _, index := range forced {
		selected[index] = struct{}{}
	}
	summary.VizOutsideDrawn = uint64(len(selected))

	result := make([]phase0.ValidatorIndex, 0, len(selected))
	for index := range selected {
		result = append(result, index)
	}

	return result
}

func buildAttestingSetsViz(view, prevView *attestingSetView, outside []phase0.ValidatorIndex, attested map[phase0.ValidatorIndex]uint8, nameOf func(uint64) string) models.AttestingSetsViz {
	points := make([]phase0.ValidatorIndex, 0, len(view.core)+len(view.orbit)+len(outside))
	points = append(points, view.core...)
	points = append(points, view.orbit...)
	points = append(points, outside...)
	slices.Sort(points)
	points = slices.Compact(points)

	count := len(points)
	viz := models.AttestingSetsViz{
		Indices:       make([]uint64, count),
		Roles:         make([]uint8, count),
		Balances:      make([]uint32, count),
		Attested:      make([]uint8, count),
		NameRefs:      make([]uint32, count),
		Names:         make([]string, 0, 64),
		CorePositions: make([]uint32, len(view.core)),
	}
	if prevView != nil {
		viz.PrevRoles = make([]uint8, count)
	}

	nameRefs := make(map[string]uint32, 64)
	for i, index := range points {
		viz.Indices[i] = uint64(index)
		viz.Roles[i] = view.role(index)
		viz.Balances[i] = view.effectiveBalanceEth(index)
		viz.Attested[i] = attested[index]
		if prevView != nil {
			viz.PrevRoles[i] = prevView.role(index)
		}
		if name := nameOf(uint64(index)); name != "" {
			ref, ok := nameRefs[name]
			if !ok {
				viz.Names = append(viz.Names, name)
				ref = uint32(len(viz.Names))
				nameRefs[name] = ref
			}
			viz.NameRefs[i] = ref
		}
	}

	for rank, index := range view.core {
		position, _ := slices.BinarySearch(points, index)
		viz.CorePositions[rank] = uint32(position)
	}

	return viz
}

var attestingRoleCache = struct {
	sync.Mutex
	views map[phase0.Epoch]*attestingSetView
}{views: make(map[phase0.Epoch]*attestingSetView, attestingSetsRoleCacheEpochs)}

func getCachedAttestingSetView(epoch phase0.Epoch, values *beacon.EpochStatsValues) *attestingSetView {
	attestingRoleCache.Lock()
	defer attestingRoleCache.Unlock()

	if view, ok := attestingRoleCache.views[epoch]; ok && view.values == values {
		return view
	}

	view := newAttestingSetView(values, false)
	if view == nil {
		return nil
	}

	if len(attestingRoleCache.views) >= attestingSetsRoleCacheEpochs {
		oldest := epoch
		for cachedEpoch := range attestingRoleCache.views {
			if cachedEpoch < oldest {
				oldest = cachedEpoch
			}
		}
		delete(attestingRoleCache.views, oldest)
	}
	attestingRoleCache.views[epoch] = view

	return view
}

// getValidatorAttestingRole returns the role of a validator in the attesting set of the epoch.
func getValidatorAttestingRole(epoch phase0.Epoch, index phase0.ValidatorIndex) (role string, rank uint64, ok bool) {
	chainState := services.GlobalBeaconService.GetChainState()
	if !chainState.GetSpecs().IsIzarActive(epoch) {
		return "", 0, false
	}

	epochStats := services.GlobalBeaconService.GetBeaconIndexer().GetEpochStats(epoch, nil)
	if epochStats == nil {
		return "", 0, false
	}

	values := epochStats.GetValues(true)
	if !values.HasCoreAndOrbit() {
		return "", 0, false
	}

	view := getCachedAttestingSetView(epoch, values)
	if view == nil {
		return "", 0, false
	}

	memberRank, found := view.members[index]
	switch {
	case !found:
		return "none", 0, true
	case memberRank > 0:
		return "core", uint64(memberRank), true
	default:
		return "orbit", 0, true
	}
}
