package handlers

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

type pqRegistrationsPageArgs struct {
	builder      bool
	pageIdx      uint64
	pageSize     uint64
	minRange     uint64
	maxRange     uint64
	minIndex     uint64
	maxIndex     uint64
	name         string
	pubkey       string
	sourceAddr   string
	target       string
	owner        *uint64
	status       string
	withOrphaned uint8
}

func parsePQRegistrationsPageArgs(r *http.Request, builder bool, minKey string, maxKey string) *pqRegistrationsPageArgs {
	urlArgs := r.URL.Query()
	args := &pqRegistrationsPageArgs{
		builder:      builder,
		pageIdx:      1,
		pageSize:     50,
		withOrphaned: 1,
	}

	if urlArgs.Has("c") {
		args.pageSize, _ = strconv.ParseUint(urlArgs.Get("c"), 10, 64)
	}
	if args.pageSize == 0 {
		args.pageSize = 50
	}
	if args.pageSize > 100 {
		args.pageSize = 100
	}
	if urlArgs.Has("p") {
		args.pageIdx, _ = strconv.ParseUint(urlArgs.Get("p"), 10, 64)
		if args.pageIdx < 1 {
			args.pageIdx = 1
		}
	}

	if urlArgs.Has("f") {
		args.minRange, _ = strconv.ParseUint(urlArgs.Get(minKey), 10, 64)
		args.maxRange, _ = strconv.ParseUint(urlArgs.Get(maxKey), 10, 64)
		args.minIndex, _ = strconv.ParseUint(urlArgs.Get("f.mini"), 10, 64)
		args.maxIndex, _ = strconv.ParseUint(urlArgs.Get("f.maxi"), 10, 64)
		if !builder {
			args.name = urlArgs.Get("f.name")
			args.target = urlArgs.Get("f.target")
		}
		if urlArgs.Has("f.owner") {
			if owner, err := strconv.ParseUint(urlArgs.Get("f.owner"), 10, 64); err == nil {
				args.owner = &owner
			}
		}
		args.pubkey = urlArgs.Get("f.pubkey")
		args.sourceAddr = urlArgs.Get("f.source")
		args.status = urlArgs.Get("f.status")
		if urlArgs.Has("f.orphaned") {
			withOrphaned, _ := strconv.ParseUint(urlArgs.Get("f.orphaned"), 10, 8)
			args.withOrphaned = uint8(withOrphaned)
		}
	}

	return args
}

func (args *pqRegistrationsPageArgs) filterValues(minKey string, maxKey string, withStatus bool) url.Values {
	filterArgs := url.Values{}
	if args.minRange != 0 {
		filterArgs.Add(minKey, fmt.Sprintf("%v", args.minRange))
	}
	if args.maxRange != 0 {
		filterArgs.Add(maxKey, fmt.Sprintf("%v", args.maxRange))
	}
	if args.minIndex != 0 {
		filterArgs.Add("f.mini", fmt.Sprintf("%v", args.minIndex))
	}
	if args.maxIndex != 0 {
		filterArgs.Add("f.maxi", fmt.Sprintf("%v", args.maxIndex))
	}
	if args.owner != nil {
		filterArgs.Add("f.owner", fmt.Sprintf("%v", *args.owner))
	}
	if args.name != "" {
		filterArgs.Add("f.name", args.name)
	}
	if args.pubkey != "" {
		filterArgs.Add("f.pubkey", args.pubkey)
	}
	if args.sourceAddr != "" {
		filterArgs.Add("f.source", args.sourceAddr)
	}
	if args.target != "" {
		filterArgs.Add("f.target", args.target)
	}
	if withStatus && args.status != "" {
		filterArgs.Add("f.status", args.status)
	}
	if args.withOrphaned != 1 {
		filterArgs.Add("f.orphaned", fmt.Sprintf("%v", args.withOrphaned))
	}
	return filterArgs
}

// ownerString returns the exact owner index filter as text, empty if unset.
func (args *pqRegistrationsPageArgs) ownerString() string {
	if args.owner == nil {
		return ""
	}

	return strconv.FormatUint(*args.owner, 10)
}

func (args *pqRegistrationsPageArgs) cacheKey(page string) string {
	return fmt.Sprintf("%v:%v:%v:%v:%v:%v:%v:%v:%v:%v:%v:%v:%v:%v:%v", page, args.builder, args.pageIdx, args.pageSize, args.minRange, args.maxRange, args.minIndex, args.maxIndex, args.name, args.pubkey, args.sourceAddr, args.target, args.status, args.withOrphaned, args.ownerString())
}

// targetFilter returns the consolidation target filter: a validator index, or the PQ data naming a public key.
func (args *pqRegistrationsPageArgs) targetFilter() (targetIndex *uint64, pqData []byte) {
	if args.target == "" {
		return nil, nil
	}

	if index, err := strconv.ParseUint(args.target, 10, 64); err == nil {
		return &index, nil
	}

	pqData = make([]byte, 80)
	if targetPubkey := utils.ParsePubKeyFilter(args.target); len(targetPubkey) == 48 {
		copy(pqData[32:], targetPubkey)
	} else {
		// not a public key: match nothing
		pqData[0] = 0xff
	}

	return nil, pqData
}

// pqConsolidationTarget returns the target of a validator consolidation registration.
func pqConsolidationTarget(builder bool, pqData []byte, storedIndex *uint64, slot phase0.Slot) (isConsolidation bool, targetPubkey []byte, hasTarget bool, targetIndex uint64, targetName string) {
	if builder || len(pqData) != 80 || [32]byte(pqData[:32]) != [32]byte{} {
		return false, nil, false, 0, ""
	}

	targetPubkey = pqData[32:]
	if storedIndex != nil {
		return true, targetPubkey, true, *storedIndex, services.GlobalBeaconService.GetValidatorNameAt(*storedIndex, slot)
	}

	if index, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(targetPubkey)); found {
		return true, targetPubkey, true, uint64(index), services.GlobalBeaconService.GetValidatorNameAt(uint64(index), slot)
	}

	return true, targetPubkey, false, 0, ""
}

func pqRegistrationsBasePath(builder bool) string {
	if builder {
		return "/builders"
	}
	return "/validators"
}

func pqRegistrationStatusResults(status string) []uint8 {
	switch status {
	case "applied":
		return []uint8{
			dbtypes.PQRegistrationResultRegistered,
			dbtypes.PQRegistrationResultUpdated,
			dbtypes.PQRegistrationResultUnchanged,
			dbtypes.PQRegistrationResultAccepted,
		}
	case "rejected":
		return []uint8{
			dbtypes.PQRegistrationResultNotFound,
			dbtypes.PQRegistrationResultExited,
			dbtypes.PQRegistrationResultInvalidCredentials,
			dbtypes.PQRegistrationResultInvalidSender,
			dbtypes.PQRegistrationResultDuplicateKey,
			dbtypes.PQRegistrationResultInvalidTarget,
			dbtypes.PQRegistrationResultInvalidSweepThreshold,
		}
	case "unknown":
		return []uint8{dbtypes.PQRegistrationResultUnknown}
	}
	return nil
}

func isPQRegistrationApplied(result uint8) bool {
	return result >= dbtypes.PQRegistrationResultRegistered && result <= dbtypes.PQRegistrationResultAccepted
}

func isPQRegistrationRejected(result uint8) bool {
	return result >= dbtypes.PQRegistrationResultNotFound
}

func getPQRegistrationResultMessage(result uint8, builder bool) string {
	owner := "Validator"
	address := "withdrawal address"
	if builder {
		owner = "Builder"
		address = "execution address"
	}

	switch result {
	case dbtypes.PQRegistrationResultUnknown:
		return "Unknown result"
	case dbtypes.PQRegistrationResultRegistered:
		return "Registered"
	case dbtypes.PQRegistrationResultUpdated:
		return "Updated the existing registration"
	case dbtypes.PQRegistrationResultUnchanged:
		return "Repeated the existing registration"
	case dbtypes.PQRegistrationResultAccepted:
		return fmt.Sprintf("Applied (%v checks passed, registration state not loaded to tell new from update)", owner)
	case dbtypes.PQRegistrationResultNotFound:
		return fmt.Sprintf("Error: %v not found", owner)
	case dbtypes.PQRegistrationResultExited:
		return fmt.Sprintf("Error: %v has initiated exit", owner)
	case dbtypes.PQRegistrationResultInvalidCredentials:
		return "Error: Validator has no 0x01/0x02 withdrawal credentials"
	case dbtypes.PQRegistrationResultInvalidSender:
		return fmt.Sprintf("Error: Source address does not match the %v %v", owner, address)
	case dbtypes.PQRegistrationResultDuplicateKey:
		if builder {
			return "Error: PQ data is already registered"
		}
		return "Error: PQ key is already registered by another validator"
	case dbtypes.PQRegistrationResultInvalidTarget:
		return "Error: Consolidation target is not another active validator registered for itself"
	case dbtypes.PQRegistrationResultInvalidSweepThreshold:
		return "Error: Consolidation registration with a sweep threshold"
	default:
		return fmt.Sprintf("Unknown error code: %d", result)
	}
}

func resolvePQRegistrationOwnerName(builder bool, ownerIndex uint64, slot phase0.Slot) string {
	if builder {
		return services.GlobalBeaconService.GetBuilderName(ownerIndex)
	}
	return services.GlobalBeaconService.GetValidatorNameAt(ownerIndex, slot)
}

func buildPQRegistrationTxDetails(tx *dbtypes.PQRegistrationTx) *models.PQRegistrationTxDetails {
	return &models.PQRegistrationTxDetails{
		BlockNumber: tx.BlockNumber,
		BlockHash:   fmt.Sprintf("%#x", tx.BlockRoot),
		BlockTime:   tx.BlockTime,
		TxOrigin:    common.Address(tx.TxSender).Hex(),
		TxTarget:    common.Address(tx.TxTarget).Hex(),
		TxHash:      fmt.Sprintf("%#x", tx.TxHash),
	}
}

func pqRegistrationPageLinks(basePath string, filterArgs url.Values, pageSize uint64, prev uint64, next uint64, last uint64) (string, string, string, string) {
	return fmt.Sprintf("%v?f&%v&c=%v", basePath, filterArgs.Encode(), pageSize),
		fmt.Sprintf("%v?f&%v&c=%v&p=%v", basePath, filterArgs.Encode(), pageSize, prev),
		fmt.Sprintf("%v?f&%v&c=%v&p=%v", basePath, filterArgs.Encode(), pageSize, next),
		fmt.Sprintf("%v?f&%v&c=%v&p=%v", basePath, filterArgs.Encode(), pageSize, last)
}

func pqRegistrationUrlParams(filterArgs url.Values, pageSize uint64) []models.UrlParam {
	urlParams := make([]models.UrlParam, 0, len(filterArgs)+1)
	for key, values := range filterArgs {
		if len(values) > 0 {
			urlParams = append(urlParams, models.UrlParam{Key: key, Value: values[0]})
		}
	}
	return append(urlParams, models.UrlParam{Key: "c", Value: fmt.Sprintf("%v", pageSize)})
}

// ValidatorPQRegistrations will return the filtered "pq_registrations" page for validators using a go template
func ValidatorPQRegistrations(w http.ResponseWriter, r *http.Request) {
	handlePQRegistrationsPage(w, r, false)
}

// BuilderPQRegistrations will return the filtered "pq_registrations" page for builders using a go template
func BuilderPQRegistrations(w http.ResponseWriter, r *http.Request) {
	handlePQRegistrationsPage(w, r, true)
}

func handlePQRegistrationsPage(w http.ResponseWriter, r *http.Request, builder bool) {
	var templateFiles = append(layoutTemplateFiles,
		"pq_registrations/pq_registrations.html",
		"_shared/txDetailsModal.html",
		"_svg/professor.html",
	)

	menu := "validators"
	title := "Validator PQ Registrations"
	if builder {
		menu = "builders"
		title = "Builder PQ Registrations"
	}

	var pageTemplate = templates.GetTemplate(templateFiles...)
	data := InitPageData(w, r, menu, pqRegistrationsBasePath(builder)+"/pq_registrations", title, templateFiles)

	args := parsePQRegistrationsPageArgs(r, builder, "f.mins", "f.maxs")

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 2)
	if pageError == nil {
		data.Data, pageError = getPQRegistrationsPageData(args)
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "pq_registrations.go", title, "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}

func getPQRegistrationsPageData(args *pqRegistrationsPageArgs) (*models.PQRegistrationsPageData, error) {
	pageData := &models.PQRegistrationsPageData{}
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(args.cacheKey("pq_registrations"), true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildPQRegistrationsPageData(pageCall.CallCtx, args)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.PQRegistrationsPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildPQRegistrationsPageData(ctx context.Context, args *pqRegistrationsPageArgs) (*models.PQRegistrationsPageData, time.Duration) {
	filterArgs := args.filterValues("f.mins", "f.maxs", true)

	pageData := &models.PQRegistrationsPageData{
		IsBuilder:        args.builder,
		FilterMinSlot:    args.minRange,
		FilterMaxSlot:    args.maxRange,
		FilterMinIndex:   args.minIndex,
		FilterMaxIndex:   args.maxIndex,
		FilterName:       args.name,
		FilterPubKey:     args.pubkey,
		FilterSourceAddr: args.sourceAddr,
		FilterTarget:     args.target,
		FilterOwner:      args.ownerString(),
		FilterStatus:     args.status,
		FilterOrphaned:   args.withOrphaned,
		PageSize:         args.pageSize,
		CurrentPageIndex: args.pageIdx,
		IsDefaultPage:    args.pageIdx == 1,
	}
	if args.pageIdx > 1 {
		pageData.PrevPageIndex = args.pageIdx - 1
	}

	validatorCount, builderCount := services.GlobalBeaconService.GetPQRegistrationCounts()
	pageData.RegisteredCount = validatorCount
	if args.builder {
		pageData.RegisteredCount = builderCount
	}

	targetIndex, targetPQData := args.targetFilter()
	filter := &dbtypes.PQRegistrationFilter{
		Builder:       args.builder,
		MinSlot:       args.minRange,
		MaxSlot:       args.maxRange,
		PublicKey:     utils.ParsePubKeyFilter(args.pubkey),
		SourceAddress: common.FromHex(args.sourceAddr),
		MinIndex:      args.minIndex,
		MaxIndex:      args.maxIndex,
		OwnerName:     args.name,
		OwnerIndex:    args.owner,
		TargetIndex:   targetIndex,
		PQData:        targetPQData,
		Results:       pqRegistrationStatusResults(args.status),
		WithOrphaned:  args.withOrphaned,
	}

	registrations, totalRows := services.GlobalBeaconService.GetPQRegistrationsByFilter(ctx, filter, (args.pageIdx-1)*args.pageSize, uint32(args.pageSize))
	chainState := services.GlobalBeaconService.GetChainState()

	validatorIndices := make([]phase0.ValidatorIndex, 0, len(registrations))
	for _, registration := range registrations {
		if !args.builder && registration.Request.OwnerIndex != nil {
			validatorIndices = append(validatorIndices, phase0.ValidatorIndex(*registration.Request.OwnerIndex))
		}
	}
	currentRegistrations := services.GlobalBeaconService.GetValidatorPQRegistrations(validatorIndices)

	for _, registration := range registrations {
		request := registration.Request
		registrationData := &models.PQRegistrationsPageDataRegistration{
			SlotNumber:     request.SlotNumber,
			SlotRoot:       request.SlotRoot,
			Time:           chainState.SlotToTime(phase0.Slot(request.SlotNumber)),
			Orphaned:       registration.RequestOrphaned,
			SourceAddress:  request.SourceAddress,
			PublicKey:      request.PublicKey,
			PQData:         request.PQData,
			Result:         request.Result,
			ResultMessage:  getPQRegistrationResultMessage(request.Result, args.builder),
			IsApplied:      isPQRegistrationApplied(request.Result),
			IsRejected:     isPQRegistrationRejected(request.Result),
			SweepThreshold: uint64(request.SweepThreshold),
		}
		registrationData.IsConsolidation, registrationData.TargetPublicKey, registrationData.HasTarget, registrationData.TargetIndex, registrationData.TargetName = pqConsolidationTarget(args.builder, request.PQData, request.TargetIndex, phase0.Slot(request.SlotNumber))

		if request.OwnerIndex != nil {
			registrationData.HasOwner = true
			registrationData.OwnerIndex = *request.OwnerIndex
			registrationData.OwnerName = resolvePQRegistrationOwnerName(args.builder, *request.OwnerIndex, phase0.Slot(request.SlotNumber))
		}

		if args.builder {
			if current, ok := services.GlobalBeaconService.GetBuilderPQRegistration(phase0.BLSPubKey(request.PublicKey)); ok {
				registrationData.IsCurrent = bytes.Equal(current.PQData[:], request.PQData)
			}
		} else if request.OwnerIndex != nil {
			if current, ok := currentRegistrations[phase0.ValidatorIndex(*request.OwnerIndex)]; ok {
				if len(request.PQData) == len(current.PQData) && [32]byte(request.PQData[:32]) == [32]byte{} {
					// consolidation registration: the state holds the target instead of the data
					registrationData.IsCurrent = registrationData.HasTarget && uint64(current.TargetIndex) == registrationData.TargetIndex && current.TargetIndex != current.ValidatorIndex
				} else {
					registrationData.IsCurrent = current.TargetIndex == current.ValidatorIndex && current.SweepThreshold == request.SweepThreshold && bytes.Equal(current.PQData[:], request.PQData)
				}
			}
		}

		if tx := registration.Transaction; tx != nil {
			registrationData.HasTransaction = true
			registrationData.TransactionHash = tx.TxHash
			registrationData.TransactionOrphaned = registration.TransactionOrphaned
			registrationData.TransactionDetails = buildPQRegistrationTxDetails(tx)
		}

		pageData.Registrations = append(pageData.Registrations, registrationData)
	}
	pageData.RegistrationCount = uint64(len(pageData.Registrations))

	ensAddrs := make([][]byte, 0, len(pageData.Registrations))
	for _, registration := range pageData.Registrations {
		ensAddrs = append(ensAddrs, registration.SourceAddress)
		if registration.TransactionDetails != nil {
			ensAddrs = appendEnsHexAddrs(ensAddrs, registration.TransactionDetails.TxOrigin, registration.TransactionDetails.TxTarget)
		}
	}
	pageData.SetEnsNames(resolveEnsNames(ctx, ensAddrs))

	if pageData.RegistrationCount > 0 {
		pageData.FirstIndex = pageData.Registrations[0].SlotNumber
		pageData.LastIndex = pageData.Registrations[pageData.RegistrationCount-1].SlotNumber
	}

	pageData.TotalPages = totalRows / args.pageSize
	if totalRows%args.pageSize > 0 {
		pageData.TotalPages++
	}
	pageData.LastPageIndex = pageData.TotalPages
	if args.pageIdx < pageData.TotalPages {
		pageData.NextPageIndex = args.pageIdx + 1
	}

	pageData.UrlParams = pqRegistrationUrlParams(filterArgs, args.pageSize)
	pageData.FirstPageLink, pageData.PrevPageLink, pageData.NextPageLink, pageData.LastPageLink = pqRegistrationPageLinks(
		pqRegistrationsBasePath(args.builder)+"/pq_registrations", filterArgs, args.pageSize, pageData.PrevPageIndex, pageData.NextPageIndex, pageData.LastPageIndex)

	cacheTimeout := 1 * time.Minute
	if args.pageIdx > 1 {
		cacheTimeout = 5 * time.Minute
	}

	return pageData, cacheTimeout
}

// ElValidatorPQRegistrations will return the filtered "el_pq_registrations" page for validators using a go template
func ElValidatorPQRegistrations(w http.ResponseWriter, r *http.Request) {
	handleElPQRegistrationsPage(w, r, false)
}

// ElBuilderPQRegistrations will return the filtered "el_pq_registrations" page for builders using a go template
func ElBuilderPQRegistrations(w http.ResponseWriter, r *http.Request) {
	handleElPQRegistrationsPage(w, r, true)
}

func handleElPQRegistrationsPage(w http.ResponseWriter, r *http.Request, builder bool) {
	var templateFiles = append(layoutTemplateFiles,
		"el_pq_registrations/el_pq_registrations.html",
		"_shared/txDetailsModal.html",
		"_svg/professor.html",
	)

	menu := "validators"
	title := "Validator PQ Registration Requests"
	if builder {
		menu = "builders"
		title = "Builder PQ Registration Requests"
	}

	var pageTemplate = templates.GetTemplate(templateFiles...)
	data := InitPageData(w, r, menu, pqRegistrationsBasePath(builder)+"/el_pq_registrations", title, templateFiles)

	args := parsePQRegistrationsPageArgs(r, builder, "f.minb", "f.maxb")

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 2)
	if pageError == nil {
		data.Data, pageError = getElPQRegistrationsPageData(args)
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "pq_registrations.go", title, "", pageTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return
	}
}

func getElPQRegistrationsPageData(args *pqRegistrationsPageArgs) (*models.ElPQRegistrationsPageData, error) {
	pageData := &models.ElPQRegistrationsPageData{}
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(args.cacheKey("el_pq_registrations"), true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildElPQRegistrationsPageData(pageCall.CallCtx, args)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.ElPQRegistrationsPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildElPQRegistrationsPageData(ctx context.Context, args *pqRegistrationsPageArgs) (*models.ElPQRegistrationsPageData, time.Duration) {
	filterArgs := args.filterValues("f.minb", "f.maxb", false)

	pageData := &models.ElPQRegistrationsPageData{
		IsBuilder:        args.builder,
		FilterMinBlock:   args.minRange,
		FilterMaxBlock:   args.maxRange,
		FilterMinIndex:   args.minIndex,
		FilterMaxIndex:   args.maxIndex,
		FilterName:       args.name,
		FilterPubKey:     args.pubkey,
		FilterSourceAddr: args.sourceAddr,
		FilterTarget:     args.target,
		FilterOwner:      args.ownerString(),
		FilterOrphaned:   args.withOrphaned,
		PageSize:         args.pageSize,
		CurrentPageIndex: args.pageIdx,
		IsDefaultPage:    args.pageIdx == 1,
	}
	if args.pageIdx > 1 {
		pageData.PrevPageIndex = args.pageIdx - 1
	}

	targetIndex, targetPQData := args.targetFilter()
	filter := &dbtypes.PQRegistrationTxFilter{
		Builder:       args.builder,
		MinBlock:      args.minRange,
		MaxBlock:      args.maxRange,
		PublicKey:     utils.ParsePubKeyFilter(args.pubkey),
		SourceAddress: common.FromHex(args.sourceAddr),
		MinIndex:      args.minIndex,
		MaxIndex:      args.maxIndex,
		OwnerName:     args.name,
		OwnerIndex:    args.owner,
		TargetIndex:   targetIndex,
		PQData:        targetPQData,
		WithOrphaned:  args.withOrphaned,
	}

	registrations, totalRows := services.GlobalBeaconService.GetPQRegistrationTxsByFilter(ctx, filter, (args.pageIdx-1)*args.pageSize, uint32(args.pageSize))
	highestBlock := services.GlobalBeaconService.GetHighestElBlockNumber(ctx, nil)

	for _, registration := range registrations {
		tx := registration.Transaction
		requestData := &models.ElPQRegistrationsPageDataRequest{
			BlockNumber:         tx.BlockNumber,
			BlockTime:           time.Unix(int64(tx.BlockTime), 0),
			TransactionHash:     tx.TxHash,
			TransactionOrphaned: registration.TransactionOrphaned,
			TransactionDetails:  buildPQRegistrationTxDetails(tx),
			TxSender:            tx.TxSender,
			SourceAddress:       tx.SourceAddress,
			PublicKey:           tx.PublicKey,
			PQData:              tx.PQData,
			SweepThreshold:      uint64(tx.SweepThreshold),
		}
		requestData.IsConsolidation, requestData.TargetPublicKey, requestData.HasTarget, requestData.TargetIndex, requestData.TargetName = pqConsolidationTarget(args.builder, tx.PQData, tx.TargetIndex, services.GlobalBeaconService.GetChainState().CurrentSlot())

		if tx.Fee != nil {
			requestData.HasFee = true
			requestData.Fee = *tx.Fee
		}

		if tx.OwnerIndex != nil {
			requestData.HasOwner = true
			requestData.OwnerIndex = *tx.OwnerIndex
			if args.builder {
				requestData.OwnerName = services.GlobalBeaconService.GetBuilderName(*tx.OwnerIndex)
			} else {
				requestData.OwnerName = services.GlobalBeaconService.GetValidatorNameAtTime(*tx.OwnerIndex, int64(tx.BlockTime))
			}
		}

		if request := registration.Request; request != nil {
			requestData.IsIncluded = true
			requestData.SlotNumber = request.SlotNumber
			requestData.SlotRoot = request.SlotRoot
			requestData.RequestOrphaned = registration.RequestOrphaned
			requestData.Result = request.Result
			requestData.ResultMessage = getPQRegistrationResultMessage(request.Result, args.builder)
			requestData.IsApplied = isPQRegistrationApplied(request.Result)
			requestData.IsRejected = isPQRegistrationRejected(request.Result)
			if !requestData.HasOwner && request.OwnerIndex != nil {
				requestData.HasOwner = true
				requestData.OwnerIndex = *request.OwnerIndex
				requestData.OwnerName = resolvePQRegistrationOwnerName(args.builder, *request.OwnerIndex, phase0.Slot(request.SlotNumber))
			}
		} else {
			requestData.IsQueued = tx.DequeueBlock == 0 || tx.DequeueBlock > highestBlock
		}

		pageData.Requests = append(pageData.Requests, requestData)
	}
	pageData.RequestCount = uint64(len(pageData.Requests))

	ensAddrs := make([][]byte, 0, len(pageData.Requests)*2)
	for _, request := range pageData.Requests {
		ensAddrs = append(ensAddrs, request.SourceAddress)
		if request.TransactionDetails != nil {
			ensAddrs = appendEnsHexAddrs(ensAddrs, request.TransactionDetails.TxOrigin, request.TransactionDetails.TxTarget)
		}
	}
	pageData.SetEnsNames(resolveEnsNames(ctx, ensAddrs))

	if pageData.RequestCount > 0 {
		pageData.FirstIndex = pageData.Requests[0].BlockNumber
		pageData.LastIndex = pageData.Requests[pageData.RequestCount-1].BlockNumber
	}

	pageData.TotalPages = totalRows / args.pageSize
	if totalRows%args.pageSize > 0 {
		pageData.TotalPages++
	}
	pageData.LastPageIndex = pageData.TotalPages
	if args.pageIdx < pageData.TotalPages {
		pageData.NextPageIndex = args.pageIdx + 1
	}

	pageData.UrlParams = pqRegistrationUrlParams(filterArgs, args.pageSize)
	pageData.FirstPageLink, pageData.PrevPageLink, pageData.NextPageLink, pageData.LastPageLink = pqRegistrationPageLinks(
		pqRegistrationsBasePath(args.builder)+"/el_pq_registrations", filterArgs, args.pageSize, pageData.PrevPageIndex, pageData.NextPageIndex, pageData.LastPageIndex)

	cacheTimeout := 1 * time.Minute
	if args.pageIdx > 1 {
		cacheTimeout = 5 * time.Minute
	}

	return pageData, cacheTimeout
}
