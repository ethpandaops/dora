package handlers

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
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

const attestingSetsVizCandidateLimit = 16384

var attestingRoleNames = map[uint8]string{
	attestingRoleCore:       "core",
	attestingRoleOrbit:      "orbit",
	attestingRoleCandidate:  "candidate",
	attestingRoleIneligible: "not eligible",
	attestingRoleInactive:   "not active",
}

// ValidatorsAttestingSets will return the pq core and orbit page using a go template
func ValidatorsAttestingSets(w http.ResponseWriter, r *http.Request) {
	var templateFiles = append(layoutTemplateFiles,
		"validators_attesting_sets/validators_attesting_sets.html",
		"_svg/professor.html",
	)

	var pageTemplate = templates.GetTemplate(templateFiles...)
	data := InitPageData(w, r, "validators", "/validators/attesting_sets", "Core & Orbit", templateFiles)

	chainState := services.GlobalBeaconService.GetChainState()
	epoch := uint64(chainState.CurrentEpoch())
	hasEpoch := false
	if epochStr := r.URL.Query().Get("epoch"); epochStr != "" {
		parsed, err := strconv.ParseUint(epochStr, 10, 64)
		if err != nil {
			handlePageError(w, r, fmt.Errorf("invalid epoch: %v", epochStr))
			return
		}
		epoch = parsed
		hasEpoch = true
	}

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 2)
	if pageError == nil {
		data.Data, pageError = getAttestingSetsPageData(epoch, hasEpoch)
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

func getAttestingSetsPageData(epoch uint64, hasEpoch bool) (*models.AttestingSetsPageData, error) {
	pageData := &models.AttestingSetsPageData{}
	pageCacheKey := fmt.Sprintf("attesting_sets:%v:%v", epoch, hasEpoch)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildAttestingSetsPageData(pageCall.CallCtx, epoch, hasEpoch)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.AttestingSetsPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

type attestingSetView struct {
	values      *beacon.EpochStatsValues
	core        []phase0.ValidatorIndex
	orbit       []phase0.ValidatorIndex
	isPrecalc   bool
	roles       map[phase0.ValidatorIndex]uint8
	activeIndex map[phase0.ValidatorIndex]int
}

func loadAttestingSetView(ctx context.Context, epoch phase0.Epoch) *attestingSetView {
	beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
	epochStats := beaconIndexer.GetEpochStats(epoch, nil)
	if epochStats == nil {
		return nil
	}

	isPrecalc := false
	values := epochStats.GetValues(false)
	core, orbit, ok := values.GetCoreAndOrbit()
	if !ok {
		values = epochStats.GetOrLoadValues(ctx, beaconIndexer, false, false)
		core, orbit, ok = values.GetCoreAndOrbit()
	}
	if !ok {
		values = epochStats.GetValues(true)
		core, orbit, ok = values.GetCoreAndOrbit()
		isPrecalc = true
	}
	if !ok {
		return nil
	}

	return &attestingSetView{
		values:    values,
		core:      core,
		orbit:     orbit,
		isPrecalc: isPrecalc,
	}
}

func (v *attestingSetView) buildRoles() {
	v.roles = make(map[phase0.ValidatorIndex]uint8, len(v.values.ActiveIndices))
	v.activeIndex = make(map[phase0.ValidatorIndex]int, len(v.values.ActiveIndices))
	for position, index := range v.values.ActiveIndices {
		v.roles[index] = attestingRoleCandidate
		v.activeIndex[index] = position
	}
	for _, position := range v.values.SlashedIndices {
		if int(position) < len(v.values.ActiveIndices) {
			v.roles[v.values.ActiveIndices[position]] = attestingRoleIneligible
		}
	}
	for _, index := range v.orbit {
		v.roles[index] = attestingRoleOrbit
	}
	for _, index := range v.core {
		v.roles[index] = attestingRoleCore
	}
}

func (v *attestingSetView) role(index phase0.ValidatorIndex) uint8 {
	if role, ok := v.roles[index]; ok {
		return role
	}

	return attestingRoleInactive
}

func (v *attestingSetView) effectiveBalance(index phase0.ValidatorIndex) uint64 {
	if position, ok := v.activeIndex[index]; ok {
		return uint64(v.values.EffectiveBalances[position]) * beacon.EtherGweiFactor
	}

	return 0
}

func listAttestingSetEpochs(currentEpoch phase0.Epoch, pqForkEpoch phase0.Epoch) []uint64 {
	beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
	epochs := make([]uint64, 0, 8)
	for epoch := currentEpoch + 1; epoch >= pqForkEpoch && epoch+64 > currentEpoch; epoch-- {
		if epochStats := beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
			if _, _, ok := epochStats.GetValues(true).GetCoreAndOrbit(); ok {
				epochs = append(epochs, uint64(epoch))
			}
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

func buildAttestingSetsPageData(ctx context.Context, requestedEpoch uint64, hasEpoch bool) (*models.AttestingSetsPageData, time.Duration) {
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	currentEpoch := chainState.CurrentEpoch()

	pageData := &models.AttestingSetsPageData{
		Epoch:        requestedEpoch,
		CurrentEpoch: uint64(currentEpoch),
	}
	cacheTimeout := 12 * time.Second
	if specs.SlotDurationMs > 0 {
		cacheTimeout = time.Duration(specs.SlotDurationMs) * time.Millisecond
	}

	if specs.PqForkEpoch == nil || *specs.PqForkEpoch == math.MaxUint64 {
		pageData.UnavailableReason = "The PQ fork is not scheduled on this network, so there are no attesting sets."
		return pageData, cacheTimeout
	}

	pqForkEpoch := phase0.Epoch(*specs.PqForkEpoch)
	pageData.PqForkEpoch = uint64(pqForkEpoch)
	pageData.IsPqActive = specs.IsPqActive(currentEpoch)
	pageData.CoreSize = specs.CoreSize
	pageData.OrbitSize = specs.OrbitSize
	pageData.AvailableEpochs = listAttestingSetEpochs(currentEpoch, pqForkEpoch)

	if !hasEpoch && len(pageData.AvailableEpochs) > 0 {
		for _, epoch := range pageData.AvailableEpochs {
			if epoch <= uint64(currentEpoch) {
				pageData.Epoch = epoch
				break
			}
		}
	}

	epoch := phase0.Epoch(pageData.Epoch)
	if epoch > pqForkEpoch {
		pageData.HasPrevEpoch = true
		pageData.PrevEpoch = uint64(epoch - 1)
	}
	if epoch <= currentEpoch {
		pageData.HasNextEpoch = true
		pageData.NextEpoch = uint64(epoch + 1)
	}

	if epoch < pqForkEpoch {
		pageData.UnavailableReason = fmt.Sprintf("Epoch %v is before the PQ fork (epoch %v), so it has no attesting set.", epoch, pqForkEpoch)
		return pageData, cacheTimeout
	}

	view := loadAttestingSetView(ctx, epoch)
	if view == nil {
		pageData.UnavailableReason = fmt.Sprintf("Dora holds no attesting set for epoch %v. Only the attesting sets of recent epochs, taken from the beacon states the indexer loaded, are kept.", epoch)
		return pageData, cacheTimeout
	}

	pageData.IsAvailable = true
	view.buildRoles()

	pageData.CoreCount = uint64(len(view.core))
	pageData.OrbitCount = uint64(len(view.orbit))
	pageData.OrbitCandidateCount = view.values.OrbitCandidateCount
	pageData.ActiveCount = uint64(len(view.values.ActiveIndices))
	pageData.ActiveBalance = uint64(view.values.EffectiveBalance)
	if !view.isPrecalc {
		pageData.HasCoreEntryBalance = true
		pageData.CoreEntryBalance = uint64(view.values.CoreEntryBalance)
	}

	pageData.IsPendingEpoch = epoch+1 >= currentEpoch
	_, oldestActivityEpoch := services.GlobalBeaconService.GetBeaconIndexer().GetValidatorActivity(0)
	switch {
	case epoch > currentEpoch:
		pageData.ParticipationNote = "This epoch has not started yet."
	case epoch < oldestActivityEpoch:
		pageData.ParticipationNote = fmt.Sprintf("Dora only keeps attestation activity from epoch %v on, so participation is unknown for this epoch.", oldestActivityEpoch)
	default:
		pageData.HasParticipation = true
		if pageData.IsPendingEpoch {
			pageData.ParticipationNote = "Attestations for this epoch can still be included, so missing votes are shown as pending."
		}
	}

	var prevView *attestingSetView
	if epoch > pqForkEpoch {
		prevView = loadAttestingSetView(ctx, epoch-1)
		if prevView != nil {
			prevView.buildRoles()
			pageData.HasPreviousSet = true
		}
	}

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

	attestedOf := func(index phase0.ValidatorIndex) uint8 {
		if !pageData.HasParticipation {
			return attestedUnknown
		}
		return getAttestedStatus(epoch, currentEpoch, index)
	}

	vizRole := make(map[phase0.ValidatorIndex]uint8, len(view.core)+len(view.orbit))
	vizAttested := make(map[phase0.ValidatorIndex]uint8, len(view.core)+len(view.orbit))

	pageData.CoreMembers = make([]*models.AttestingSetsPageDataMember, len(view.core))
	pageData.VizCoreOrder = make([]uint64, len(view.core))
	for rank, index := range view.core {
		member := &models.AttestingSetsPageDataMember{
			Index:            uint64(index),
			Name:             services.GlobalBeaconService.GetValidatorName(uint64(index)),
			EffectiveBalance: view.effectiveBalance(index),
			Rank:             uint64(rank + 1),
			Attested:         attestedOf(index),
			Change:           changeOf(index, attestingRoleCore),
		}
		pageData.CoreMembers[rank] = member
		pageData.VizCoreOrder[rank] = uint64(index)
		pageData.CoreBalance += member.EffectiveBalance
		if member.Attested == attestedYes {
			pageData.CoreAttestedCount++
		}
		vizRole[index] = attestingRoleCore
		vizAttested[index] = member.Attested
	}

	pageData.OrbitMembers = make([]*models.AttestingSetsPageDataMember, len(view.orbit))
	for i, index := range view.orbit {
		member := &models.AttestingSetsPageDataMember{
			Index:            uint64(index),
			Name:             services.GlobalBeaconService.GetValidatorName(uint64(index)),
			EffectiveBalance: view.effectiveBalance(index),
			Attested:         attestedOf(index),
			Change:           changeOf(index, attestingRoleOrbit),
		}
		pageData.OrbitMembers[i] = member
		pageData.OrbitBalance += member.EffectiveBalance
		if member.Attested == attestedYes {
			pageData.OrbitAttestedCount++
		}
		vizRole[index] = attestingRoleOrbit
		vizAttested[index] = member.Attested
	}

	if pageData.ActiveBalance > 0 {
		pageData.CoreBalancePercent = float64(pageData.CoreBalance) * 100 / float64(pageData.ActiveBalance)
		pageData.OrbitBalancePercent = float64(pageData.OrbitBalance) * 100 / float64(pageData.ActiveBalance)
	}

	vizCount := len(view.values.ActiveIndices)
	pageData.VizIndices = make([]uint64, 0, vizCount)
	pageData.VizRoles = make([]uint8, 0, vizCount)
	pageData.VizBalances = make([]uint32, 0, vizCount)
	pageData.VizAttested = make([]uint8, 0, vizCount)
	pageData.VizNames = make([]string, 0, vizCount)
	if prevView != nil {
		pageData.VizPrevRoles = make([]uint8, 0, vizCount)
	}

	outsideCount := uint64(vizCount - len(vizRole))
	stride := uint64(1)
	if outsideCount > attestingSetsVizCandidateLimit {
		stride = (outsideCount + attestingSetsVizCandidateLimit - 1) / attestingSetsVizCandidateLimit
	}

	outsideSeen := uint64(0)
	for position, index := range view.values.ActiveIndices {
		role := view.role(index)
		switch role {
		case attestingRoleCandidate:
			pageData.UnselectedCount++
			pageData.UnselectedBalance += uint64(view.values.EffectiveBalances[position]) * beacon.EtherGweiFactor
		case attestingRoleIneligible:
			pageData.IneligibleCount++
		}

		if _, isMember := vizRole[index]; !isMember {
			outsideSeen++
			if (outsideSeen-1)%stride != 0 {
				pageData.VizHiddenCandidates++
				continue
			}
		}

		pageData.VizIndices = append(pageData.VizIndices, uint64(index))
		pageData.VizRoles = append(pageData.VizRoles, role)
		pageData.VizBalances = append(pageData.VizBalances, view.values.EffectiveBalances[position])
		pageData.VizAttested = append(pageData.VizAttested, vizAttested[index])
		pageData.VizNames = append(pageData.VizNames, services.GlobalBeaconService.GetValidatorName(uint64(index)))
		if prevView != nil {
			pageData.VizPrevRoles = append(pageData.VizPrevRoles, prevView.role(index))
		}
	}

	if prevView != nil {
		pageData.Changes = make([]*models.AttestingSetsPageDataChange, 0)
		addChange := func(index phase0.ValidatorIndex, fromRole uint8, toRole uint8) {
			switch {
			case toRole == attestingRoleCore:
				pageData.EnteredCoreCount++
			case toRole == attestingRoleOrbit:
				pageData.EnteredOrbitCount++
			}
			switch {
			case fromRole == attestingRoleCore:
				pageData.LeftCoreCount++
			case fromRole == attestingRoleOrbit:
				pageData.LeftOrbitCount++
			}

			balance := view.effectiveBalance(index)
			if balance == 0 {
				balance = prevView.effectiveBalance(index)
			}
			pageData.Changes = append(pageData.Changes, &models.AttestingSetsPageDataChange{
				Index:            uint64(index),
				Name:             services.GlobalBeaconService.GetValidatorName(uint64(index)),
				EffectiveBalance: balance,
				FromRole:         attestingRoleNames[fromRole],
				ToRole:           attestingRoleNames[toRole],
			})
		}

		memberCount := len(view.core) + len(view.orbit) + len(prevView.core) + len(prevView.orbit)
		seen := make(map[phase0.ValidatorIndex]struct{}, memberCount)
		members := make([]phase0.ValidatorIndex, 0, memberCount)
		members = append(members, view.core...)
		members = append(members, view.orbit...)
		members = append(members, prevView.core...)
		members = append(members, prevView.orbit...)
		for _, index := range members {
			if _, ok := seen[index]; ok {
				continue
			}
			seen[index] = struct{}{}

			fromRole := prevView.role(index)
			toRole := view.role(index)
			if fromRole != toRole {
				addChange(index, fromRole, toRole)
			}
		}
	}

	return pageData, cacheTimeout
}

// getValidatorAttestingRole returns the role of a validator in the attesting set of the epoch.
func getValidatorAttestingRole(epoch phase0.Epoch, index phase0.ValidatorIndex) (role string, rank uint64, ok bool) {
	chainState := services.GlobalBeaconService.GetChainState()
	if !chainState.GetSpecs().IsPqActive(epoch) {
		return "", 0, false
	}

	epochStats := services.GlobalBeaconService.GetBeaconIndexer().GetEpochStats(epoch, nil)
	if epochStats == nil {
		return "", 0, false
	}

	core, orbit, found := epochStats.GetValues(true).GetCoreAndOrbit()
	if !found {
		return "", 0, false
	}

	for i, member := range core {
		if member == index {
			return "core", uint64(i + 1), true
		}
	}
	for _, member := range orbit {
		if member == index {
			return "orbit", 0, true
		}
	}

	return "none", 0, true
}
