package handlers

import (
	"context"
	"fmt"
	"github.com/ethpandaops/dora/types"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"
)

// ValidatorsActivity will return the filtered "slots" page using a go template
func ValidatorsActivity(w http.ResponseWriter, r *http.Request) {
	var pageTemplateFiles = append(layoutTemplateFiles,
		"validators_activity/validators_activity.html",
		"_svg/professor.html",
	)

	var pageTemplate = templates.GetTemplate(pageTemplateFiles...)
	data := InitPageData(w, r, "validators", "/validators/activity", "Validators Activity", pageTemplateFiles)

	urlArgs := r.URL.Query()
	var pageSize uint64 = 50
	if urlArgs.Has("c") {
		pageSize, _ = strconv.ParseUint(urlArgs.Get("c"), 10, 64)
	}
	var pageIdx uint64 = 0
	if urlArgs.Has("s") {
		pageIdx, _ = strconv.ParseUint(urlArgs.Get("s"), 10, 64)
	}

	var sortOrder string
	if urlArgs.Has("o") {
		sortOrder = urlArgs.Get("o")
	}
	if sortOrder == "" {
		sortOrder = "group"
	}

	var groupBy uint64
	if urlArgs.Has("group") {
		groupBy, _ = strconv.ParseUint(urlArgs.Get("group"), 10, 64)
	}
	if groupBy == 0 {
		if services.GlobalBeaconService.GetValidatorNamesCount() > 0 {
			groupBy = 3
		} else {
			groupBy = 1
		}
	}
	if groupBy < 1 || groupBy > 4 {
		groupBy = 1
	}

	// Parse filter parameters
	var searchTerm string
	if urlArgs.Has("search") {
		searchTerm = strings.TrimSpace(urlArgs.Get("search"))
	}

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 2)
	if pageError == nil {
		data.Data, pageError = getValidatorsActivityPageData(pageIdx, pageSize, sortOrder, groupBy, searchTerm)
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "slots_filtered.go", "SlotsFiltered", "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return // an error has occurred and was processed
	}
}

func getValidatorsActivityPageData(pageIdx uint64, pageSize uint64, sortOrder string, groupBy uint64, searchTerm string) (*models.ValidatorsActivityPageData, error) {
	pageData := &models.ValidatorsActivityPageData{}
	pageCacheKey := fmt.Sprintf("validators_activiy:%v:%v:%v:%v:%v", pageIdx, pageSize, sortOrder, groupBy, searchTerm)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, pageData, func(processingPage *services.FrontendCacheProcessingPage) interface{} {
		processingPage.CacheTimeout = 10 * time.Second
		return buildValidatorsActivityPageData(pageIdx, pageSize, sortOrder, groupBy, searchTerm)
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.ValidatorsActivityPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildValidatorsActivityPageData(pageIdx uint64, pageSize uint64, sortOrder string, groupBy uint64, searchTerm string) *models.ValidatorsActivityPageData {
	filterArgs := url.Values{}
	filterArgs.Add("group", fmt.Sprintf("%v", groupBy))
	if searchTerm != "" {
		filterArgs.Add("search", searchTerm)
	}

	pageData := &models.ValidatorsActivityPageData{
		ViewOptionGroupBy: groupBy,
		Sorting:           sortOrder,
		SearchTerm:        searchTerm,
	}
	logrus.Debugf("validators_activity page called: %v:%v [%v]", pageIdx, pageSize, groupBy)
	if pageIdx == 0 {
		pageData.IsDefaultPage = true
	}

	if pageSize > 100 {
		pageSize = 100
	}
	pageData.PageSize = pageSize
	pageData.CurrentPageIndex = pageIdx + 1
	if pageIdx >= 1 {
		pageData.PrevPageIndex = pageIdx
	}
	pageData.LastPageIndex = 0

	// group validators
	validatorGroupMap := map[string]*models.ValidatorsActiviyPageDataGroup{}
	currentEpoch := services.GlobalBeaconService.GetChainState().CurrentEpoch()
	livenessCounts := services.GlobalBeaconService.GetValidatorLivenessCounts(3)

	// group labels repeat for every validator of a group, so they are formatted once
	indexGroupLabels := map[uint64][2]string{}
	lowerNames := map[string]string{}
	var withdrawalAddressFilter []byte
	var withdrawalCredsFilter []byte
	exactWithdrawalSearch := false
	if groupBy == 4 && searchTerm != "" {
		withdrawalAddressFilter, withdrawalCredsFilter, _ = utils.ParseWithdrawalAddressOrCredentials(searchTerm)
		exactWithdrawalSearch = len(withdrawalAddressFilter) > 0 || len(withdrawalCredsFilter) > 0
	}

	addGroupValidator := func(index phase0.ValidatorIndex, validatorFlags uint16, activeData *beacon.ValidatorData, validator *all.Validator) {
		var groupKey string
		var groupName string

		switch groupBy {
		case 1, 2:
			groupSize := phase0.ValidatorIndex(100000)
			if groupBy == 2 {
				groupSize = 10000
			}
			groupIdx := uint64(index / groupSize)
			labels, ok := indexGroupLabels[groupIdx]
			if !ok {
				labels = [2]string{
					fmt.Sprintf("%06d", groupIdx),
					fmt.Sprintf("%v - %v", groupIdx*uint64(groupSize), (groupIdx+1)*uint64(groupSize)),
				}
				indexGroupLabels[groupIdx] = labels
			}
			groupKey, groupName = labels[0], labels[1]
		case 3:
			groupName = services.GlobalBeaconService.GetValidatorName(uint64(index))
			lower, ok := lowerNames[groupName]
			if !ok {
				lower = strings.ToLower(groupName)
				lowerNames[groupName] = lower
			}
			groupKey = lower
		case 4:
			if validator != nil {
				groupKey, groupName = utils.WithdrawalCredentialsGroup(types.ValidatorCredentials(validator))
			}
		}

		if groupKey == "" {
			groupKey = "unknown"
		}
		validatorGroup := validatorGroupMap[groupKey]
		if validatorGroup == nil {
			validatorGroup = &models.ValidatorsActiviyPageDataGroup{
				Group:      groupName,
				GroupLower: groupKey,
				Validators: 0,
				Activated:  0,
				Online:     0,
				Offline:    0,
				Exited:     0,
				Slashed:    0,
			}
			validatorGroupMap[groupKey] = validatorGroup
		}

		validatorGroup.Validators++

		if validatorFlags&beacon.ValidatorStatusSlashed != 0 {
			validatorGroup.Slashed++
		}

		isExited := false
		if activeData != nil && activeData.ActivationEpoch <= currentEpoch {
			if activeData.ExitEpoch > currentEpoch {
				votingActivity := services.ValidatorLivenessAt(livenessCounts, index)

				validatorGroup.Activated++
				if votingActivity > 0 {
					validatorGroup.Online++
				} else {
					validatorGroup.Offline++
				}
			} else {
				isExited = true
			}
		} else if validatorFlags&beacon.ValidatorStatusExited != 0 {
			isExited = true
		}

		if isExited {
			validatorGroup.Exited++
		}
	}

	if groupBy == 4 && exactWithdrawalSearch {
		filteredValidators, _ := services.GlobalBeaconService.GetFilteredValidatorSet(context.Background(), &dbtypes.ValidatorFilter{
			WithdrawalAddress: withdrawalAddressFilter,
			WithdrawalCreds:   withdrawalCredsFilter,
			OrderBy:           dbtypes.ValidatorOrderIndexAsc,
		}, false)
		for _, validator := range filteredValidators {
			if validator.Validator == nil {
				continue
			}

			flags := uint16(0)
			if validator.Validator.Slashed {
				flags |= beacon.ValidatorStatusSlashed
			}
			activeData := (*beacon.ValidatorData)(nil)
			if validator.Status == v1.ValidatorStateActiveOngoing || validator.Status == v1.ValidatorStateActiveExiting || validator.Status == v1.ValidatorStateActiveSlashed {
				activeData = &beacon.ValidatorData{
					ActivationEpoch: validator.Validator.ActivationEpoch,
					ExitEpoch:       validator.Validator.ExitEpoch,
				}
			} else if validator.Status == v1.ValidatorStateExitedUnslashed || validator.Status == v1.ValidatorStateExitedSlashed {
				flags |= beacon.ValidatorStatusExited
			}

			addGroupValidator(validator.Index, flags, activeData, validator.Validator)
		}
	} else {
		services.GlobalBeaconService.StreamActiveValidatorData(false, func(index phase0.ValidatorIndex, validatorFlags uint16, activeData *beacon.ValidatorData, validator *all.Validator) error {
			addGroupValidator(index, validatorFlags, activeData, validator)
			return nil
		})
	}

	// filter groups based on search term
	validatorGroups := []*models.ValidatorsActiviyPageDataGroup{}

	// Check if search term is a valid regex pattern
	var searchRegex *regexp.Regexp
	if searchTerm != "" && !exactWithdrawalSearch {
		// Try to compile as regex
		var err error
		searchRegex, err = regexp.Compile("(?i)" + searchTerm) // Case-insensitive regex
		if err != nil {
			// If not valid regex, fall back to literal string matching
			searchRegex = nil
		}
	}

	for _, group := range validatorGroupMap {
		// Apply search filter
		if searchTerm != "" && !exactWithdrawalSearch {
			matched := false

			if searchRegex != nil {
				// Use regex matching
				matched = searchRegex.MatchString(group.Group)
			} else {
				// Fall back to substring matching for invalid regex
				groupNameLower := strings.ToLower(group.Group)
				searchTermLower := strings.ToLower(searchTerm)
				matched = strings.Contains(groupNameLower, searchTermLower)
			}

			if !matched {
				continue
			}
		}

		validatorGroups = append(validatorGroups, group)
	}

	// sort filtered groups
	switch sortOrder {
	case "group":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return strings.Compare(validatorGroups[a].GroupLower, validatorGroups[b].GroupLower) < 0
		})
		pageData.IsDefaultSorting = true
	case "group-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return strings.Compare(validatorGroups[a].GroupLower, validatorGroups[b].GroupLower) > 0
		})
	case "count":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Validators < validatorGroups[b].Validators
		})
	case "count-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Validators > validatorGroups[b].Validators
		})
	case "active":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Activated < validatorGroups[b].Activated
		})
	case "active-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Activated > validatorGroups[b].Activated
		})
	case "online":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Online < validatorGroups[b].Online
		})
	case "online-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Online > validatorGroups[b].Online
		})
	case "offline":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Offline < validatorGroups[b].Offline
		})
	case "offline-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Offline > validatorGroups[b].Offline
		})
	case "exited":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Exited < validatorGroups[b].Exited
		})
	case "exited-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Exited > validatorGroups[b].Exited
		})
	case "slashed":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Slashed < validatorGroups[b].Slashed
		})
	case "slashed-d":
		sort.Slice(validatorGroups, func(a, b int) bool {
			return validatorGroups[a].Slashed > validatorGroups[b].Slashed
		})
	}

	groupCount := uint64(len(validatorGroups))

	startIdx := pageIdx * pageSize
	endIdx := startIdx + pageSize
	if startIdx >= groupCount {
		validatorGroups = []*models.ValidatorsActiviyPageDataGroup{}
	} else if endIdx > groupCount {
		validatorGroups = validatorGroups[startIdx:]
	} else {
		validatorGroups = validatorGroups[startIdx:endIdx]
	}
	pageData.Groups = validatorGroups
	pageData.GroupCount = uint64(len(validatorGroups))

	pageData.TotalPages = groupCount / pageSize
	if groupCount%pageSize != 0 {
		pageData.TotalPages++
	}
	if pageData.TotalPages > 0 {
		pageData.LastPageIndex = pageData.TotalPages - 1
	}
	pageData.FirstGroup = startIdx
	pageData.LastGroup = endIdx

	if endIdx < groupCount {
		pageData.NextPageIndex = pageIdx + 1
	}

	// PrevPageIndex is the 1-based number of the previous page (0 = none), while the
	// page links use the 0-based page index
	var prevPageIdx uint64
	if pageIdx > 0 {
		prevPageIdx = pageIdx - 1
	}

	sortingArg := ""
	if sortOrder != "group" {
		sortingArg = fmt.Sprintf("&o=%v", sortOrder)
	}

	pageData.ViewPageLink = fmt.Sprintf("/validators/activity?%v&c=%v", filterArgs.Encode(), pageData.PageSize)
	pageData.FirstPageLink = fmt.Sprintf("/validators/activity?%v%v&c=%v", filterArgs.Encode(), sortingArg, pageData.PageSize)
	pageData.PrevPageLink = fmt.Sprintf("/validators/activity?%v%v&c=%v&s=%v", filterArgs.Encode(), sortingArg, pageData.PageSize, prevPageIdx)
	pageData.NextPageLink = fmt.Sprintf("/validators/activity?%v%v&c=%v&s=%v", filterArgs.Encode(), sortingArg, pageData.PageSize, pageData.NextPageIndex)
	pageData.LastPageLink = fmt.Sprintf("/validators/activity?%v%v&c=%v&s=%v", filterArgs.Encode(), sortingArg, pageData.PageSize, pageData.LastPageIndex)

	return pageData
}
