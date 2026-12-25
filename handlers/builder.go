package handlers

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/dora/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
)

// BuilderDetail will return the main "builder" page using a go template
func BuilderDetail(w http.ResponseWriter, r *http.Request) {
	var builderTemplateFiles = append(layoutTemplateFiles,
		"builder/builder.html",
		"builder/recentBlocks.html",
		"builder/recentBids.html",
		"builder/recentDeposits.html",
		"builder/withdrawals.html",
		"builder/pqRegistrations.html",
		"_shared/txDetailsModal.html",
		"_svg/timeline.html",
	)
	var notfoundTemplateFiles = append(layoutTemplateFiles,
		"builder/notfound.html",
	)

	var pageTemplate = templates.GetTemplate(builderTemplateFiles...)
	data := InitPageData(w, r, "builders", "/builder", "Builder", builderTemplateFiles)

	var builder *all.Builder
	var builderIndex uint64
	var superseded bool

	vars := mux.Vars(r)
	idxOrPubKey := strings.Replace(vars["idxOrPubKey"], "0x", "", -1)
	pubkey, isPubKey := types.PubKey{}, false
	if keyBytes, err := hex.DecodeString(idxOrPubKey); err == nil {
		pubkey, isPubKey = types.PubKeyFromBytes(keyBytes)
	}

	if !isPubKey {
		// search by index
		idx, err := strconv.ParseUint(vars["idxOrPubKey"], 10, 64)
		if err == nil {
			builderIndex = idx
			builder = services.GlobalBeaconService.GetBuilderByIndex(gloas.BuilderIndex(idx))
			if builder == nil {
				// Try from DB
				dbBuilder := db.GetActiveBuilderByIndex(r.Context(), idx)
				if dbBuilder != nil {
					builder = beacon.UnwrapDbBuilder(dbBuilder)
					superseded = dbBuilder.Superseded
				}
			}
		}
	} else {
		// search by pubkey - check cache first (more accurate), then fall back to DB
		if builderIdx, found := services.GlobalBeaconService.GetBuilderIndexByPubkey(pubkey); found {
			// builder indexes can be reused (EIP-8282): only accept the cache hit if this pubkey
			// still owns the index, otherwise fall through to the DB lookup by pubkey below.
			if b := services.GlobalBeaconService.GetBuilderByIndex(builderIdx); b != nil && types.BuilderKey(b) == pubkey {
				builderIndex = uint64(builderIdx)
				builder = b
			}
		}

		if builder == nil {
			// Fall back to DB by pubkey (primary key). This returns the exact builder identity for
			// this pubkey even if it was superseded (its index reused by a later builder), so we must
			// NOT reload by index here - that would return the current occupant instead of this one.
			dbBuilder := db.GetBuilderByPubkey(r.Context(), pubkey[:])
			if dbBuilder != nil {
				builderIndex = dbBuilder.BuilderIndex
				superseded = dbBuilder.Superseded
				builder = beacon.UnwrapDbBuilder(dbBuilder)
			}
		}
	}

	if builder == nil {
		data := InitPageData(w, r, "builders", "/builder", "Builder not found", notfoundTemplateFiles)
		w.Header().Set("Content-Type", "text/html")
		handleTemplateError(w, r, "builder.go", "BuilderDetail", "", templates.GetTemplate(notfoundTemplateFiles...).ExecuteTemplate(w, "layout", data))
		return
	}

	tabView := "blocks"
	if r.URL.Query().Has("v") {
		tabView = r.URL.Query().Get("v")
	}

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 1)
	if pageError == nil {
		data.Data, pageError = getBuilderPageData(builder, builderIndex, superseded, tabView)
	}
	if data.Data == nil {
		pageError = errors.New("builder not found")
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")

	if r.URL.Query().Has("lazy") {
		// return the selected tab content only (lazy loaded)
		handleTemplateError(w, r, "builder.go", "BuilderDetail", "", pageTemplate.ExecuteTemplate(w, "lazyPage", data.Data))
	} else {
		handleTemplateError(w, r, "builder.go", "BuilderDetail", "", pageTemplate.ExecuteTemplate(w, "layout", data))
	}
}

func getBuilderPageData(builder *all.Builder, builderIndex uint64, superseded bool, tabView string) (*models.BuilderPageData, error) {
	pageData := &models.BuilderPageData{}
	// Cache by pubkey, not index: a reused index can point to different builder identities and each
	// must have its own cached page (the old index-only key mixed superseded and current builders).
	pageCacheKey := fmt.Sprintf("builder:0x%x:%v", types.BuilderKey(builder).Bytes(), tabView)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildBuilderPageData(pageCall.CallCtx, builder, builderIndex, superseded, tabView)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.BuilderPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildBuilderPageData(ctx context.Context, builder *all.Builder, builderIndex uint64, superseded bool, tabView string) (*models.BuilderPageData, time.Duration) {
	logrus.Debugf("builder page called: index=%v pubkey=0x%x superseded=%v", builderIndex, types.BuilderKey(builder).Bytes(), superseded)

	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	currentEpoch := chainState.CurrentEpoch()

	// Balances are indexed by the current occupant of an index, so only apply the live balance
	// override when this builder still owns its index (not superseded).
	if !superseded {
		balances := services.GlobalBeaconService.GetBuilderBalances()
		if int(builderIndex) < len(balances) {
			builder.Balance = balances[builderIndex]
		}
	}

	// Resolve this builder's tenure on the index (EIP-8282 index reuse). Index-keyed data (blocks,
	// bids, withdrawals) is scoped to [tenureStartSlot, tenureEndSlot] so a reused index only shows
	// the data produced while THIS builder owned it. Deposits/exits are keyed by pubkey and need no
	// window. minSlot is inclusive; maxSlot is inclusive.
	//
	// Only a SUPERSEDED builder has a bounded tenure (its index was taken over by a later builder).
	// The current occupant (not superseded) still owns the index up to now, so its tenure is
	// open-ended - it must never get a maxSlot, otherwise its own recent blocks/bids/withdrawals get
	// clipped off the top.
	tenureMinSlot := uint64(builder.DepositEpoch) * specs.SlotsPerEpoch
	var tenureMaxSlot *uint64
	if superseded {
		if endEpoch := services.GlobalBeaconService.GetBuilderTenureEndEpoch(ctx, gloas.BuilderIndex(builderIndex), builder.DepositEpoch); endEpoch != nil {
			// the successor takes over at its own deposit epoch; this builder's last slot is just before it
			successorStartSlot := uint64(*endEpoch) * specs.SlotsPerEpoch
			lastSlot := uint64(0)
			if successorStartSlot > 0 {
				lastSlot = successorStartSlot - 1
			}
			tenureMaxSlot = &lastSlot
		}
	}

	// Determine state
	finalizedEpoch, _ := chainState.GetFinalizedCheckpoint()
	state := "Active"
	if superseded {
		state = "Superseded"
	} else if builder.WithdrawableEpoch <= currentEpoch {
		state = "Exited"
	} else if builder.DepositEpoch > finalizedEpoch {
		state = "Pending"
	}

	pageData := &models.BuilderPageData{
		CurrentEpoch:        uint64(currentEpoch),
		Index:               builderIndex,
		PublicKey:           types.BuilderKey(builder).Bytes(),
		Balance:             uint64(builder.Balance),
		ExecutionAddress:    builder.ExecutionAddress[:],
		Version:             builder.BuilderVersion,
		State:               state,
		IsSuperseded:        superseded,
		TabView:             tabView,
		GloasIsActive:       specs.GloasForkEpoch != nil && uint64(currentEpoch) >= *specs.GloasForkEpoch,
		ShowPQRegistrations: specs.HezeForkEpoch != nil && *specs.HezeForkEpoch < math.MaxUint64,
	}

	if registration, ok := services.GlobalBeaconService.GetBuilderPQRegistration(phase0.BLSPubKey(builder.PublicKey)); ok {
		pageData.PQData = registration.PQData[:]
		pageData.PQSlot = uint64(registration.Slot)
	}

	// Index-keyed names and buildoor links belong to the current occupant of the index, so a
	// superseded builder is only named by its pubkey.
	if superseded {
		pageData.Name = services.GlobalBeaconService.GetBuilderNameByPubkey(types.BuilderKey(builder))
	} else {
		pageData.Name = services.GlobalBeaconService.GetBuilderName(builderIndex)
		pageData.BuildoorURL = services.GlobalBeaconService.GetBuilderURL(builderIndex)
	}

	// Canonical URL segment: superseded builders no longer own their index (it was reused), so they
	// must be addressed by pubkey; the current occupant is addressed by index.
	if superseded {
		pageData.RouteKey = fmt.Sprintf("0x%x", types.BuilderKey(builder).Bytes())
	} else {
		pageData.RouteKey = fmt.Sprintf("%d", builderIndex)
	}

	// Deposit epoch
	if builder.DepositEpoch < 18446744073709551615 {
		pageData.ShowDeposit = true
		pageData.DepositEpoch = uint64(builder.DepositEpoch)
		pageData.DepositTs = chainState.EpochToTime(builder.DepositEpoch)
	}

	// Withdrawable epoch
	if builder.WithdrawableEpoch < 18446744073709551615 {
		pageData.ShowWithdrawable = true
		pageData.WithdrawableEpoch = uint64(builder.WithdrawableEpoch)
		pageData.WithdrawableTs = chainState.EpochToTime(builder.WithdrawableEpoch)
	}

	// Check for exit reason if builder has exited or is exiting
	if pageData.ShowWithdrawable {
		builderIndexWithFlag := builderIndex | services.BuilderIndexFlag

		// Check for voluntary exit
		if exits, totalExits := services.GlobalBeaconService.GetVoluntaryExitsByFilter(ctx, &dbtypes.VoluntaryExitFilter{
			MinIndex: builderIndexWithFlag,
			MaxIndex: builderIndexWithFlag,
		}, 0, 1); totalExits > 0 && len(exits) > 0 {
			pageData.ExitReason = "Builder submitted a voluntary exit request"
			pageData.ExitReasonVoluntaryExit = true
			pageData.ExitReasonSlot = exits[0].SlotNumber

			// Check for EL-triggered withdrawal request (full exit with amount=0)
		} else {
			zeroAmount := uint64(0)
			if withdrawals, totalPendingTxs, totalReqs := services.GlobalBeaconService.GetWithdrawalRequestsByFilter(ctx, &services.CombinedWithdrawalRequestFilter{
				Filter: &dbtypes.WithdrawalRequestFilter{
					PublicKey: types.BuilderKey(builder).Bytes(),
					MaxAmount: &zeroAmount,
				},
			}, 0, 1); totalPendingTxs+totalReqs > 0 && len(withdrawals) > 0 {
				withdrawal := withdrawals[0]
				pageData.ExitReason = "Builder submitted a full withdrawal request"
				pageData.ExitReasonWithdrawal = true
				if withdrawal.Request != nil {
					pageData.ExitReasonSlot = withdrawal.Request.SlotNumber
				}

				if withdrawal.Transaction != nil {
					pageData.ExitReasonTxHash = withdrawal.Transaction.TxHash
					pageData.ExitReasonTxDetails = &models.BuilderPageDataExitTxDetails{
						BlockNumber: withdrawal.Transaction.BlockNumber,
						BlockHash:   fmt.Sprintf("%#x", withdrawal.Transaction.BlockRoot),
						BlockTime:   withdrawal.Transaction.BlockTime,
						TxOrigin:    common.Address(withdrawal.Transaction.TxSender).Hex(),
						TxTarget:    common.Address(withdrawal.Transaction.TxTarget).Hex(),
						TxHash:      fmt.Sprintf("%#x", withdrawal.Transaction.TxHash),
					}
				}
			}
		}
	}

	// Load tab-specific data
	switch tabView {
	case "blocks":
		pageData.RecentBlocks = buildBuilderRecentBlocks(ctx, builderIndex, tenureMinSlot, tenureMaxSlot, chainState)
		if len(pageData.RecentBlocks) >= 20 {
			pageData.HasMoreBlocks = true
		}
	case "bids":
		pageData.RecentBids = buildBuilderRecentBids(ctx, builderIndex, tenureMinSlot, tenureMaxSlot, chainState)
	case "deposits":
		pageData.RecentDeposits = buildBuilderRecentDeposits(ctx, types.BuilderKey(builder).Bytes(), chainState)
	case "pqregistrations":
		// scoped to the builder's tenure on its index
		pqFilter := &dbtypes.PQRegistrationFilter{
			Builder:      true,
			OwnerIndex:   &builderIndex,
			MinSlot:      tenureMinSlot,
			WithOrphaned: 1,
		}
		pageData.PQRegistrationsMinSlot = tenureMinSlot
		if tenureMaxSlot != nil {
			pqFilter.MaxSlot = *tenureMaxSlot
			pageData.PQRegistrationsMaxSlot = *tenureMaxSlot
		}

		dbRegistrations, totalRegistrations := services.GlobalBeaconService.GetPQRegistrationsByFilter(ctx, pqFilter, 0, 10)
		if totalRegistrations > 10 {
			pageData.AdditionalPQRegistrationCount = totalRegistrations - 10
		}

		for _, registration := range dbRegistrations {
			request := registration.Request
			registrationData := &models.PQRegistrationsPageDataRegistration{
				SlotNumber:    request.SlotNumber,
				SlotRoot:      request.SlotRoot,
				Time:          chainState.SlotToTime(phase0.Slot(request.SlotNumber)),
				Orphaned:      registration.RequestOrphaned,
				SourceAddress: request.SourceAddress,
				PublicKey:     request.PublicKey,
				PQData:        request.PQData,
				Result:        request.Result,
				ResultMessage: getPQRegistrationResultMessage(request.Result, true),
				IsApplied:     isPQRegistrationApplied(request.Result),
				IsRejected:    isPQRegistrationRejected(request.Result),
			}

			if tx := registration.Transaction; tx != nil {
				registrationData.HasTransaction = true
				registrationData.TransactionHash = tx.TxHash
				registrationData.TransactionOrphaned = registration.TransactionOrphaned
				registrationData.TransactionDetails = buildPQRegistrationTxDetails(tx)
			}

			pageData.PQRegistrations = append(pageData.PQRegistrations, registrationData)
		}
		pageData.PQRegistrationCount = uint64(len(pageData.PQRegistrations))
	case "withdrawals":
		builderValidatorIndex := builderIndex | services.BuilderIndexFlag
		withdrawalFilter := &dbtypes.WithdrawalFilter{
			MinIndex:     builderValidatorIndex,
			MaxIndex:     builderValidatorIndex,
			MinSlot:      &tenureMinSlot,
			MaxSlot:      tenureMaxSlot,
			WithOrphaned: 1,
		}
		dbWithdrawals, totalRows := services.GlobalBeaconService.GetWithdrawalsByFilter(ctx, withdrawalFilter, 0, 10)
		if totalRows > 10 {
			pageData.AdditionalWithdrawalCount = totalRows - 10
		}

		// Batch resolve blocks (including ref slot blocks)
		blockUids := make([]uint64, 0, len(dbWithdrawals)*2)
		blockUidSet := make(map[uint64]bool, len(dbWithdrawals)*2)
		for _, w := range dbWithdrawals {
			if !blockUidSet[w.BlockUid] {
				blockUidSet[w.BlockUid] = true
				blockUids = append(blockUids, w.BlockUid)
			}
			if w.RefSlot != nil && !blockUidSet[*w.RefSlot] {
				blockUidSet[*w.RefSlot] = true
				blockUids = append(blockUids, *w.RefSlot)
			}
		}
		blockMap := make(map[uint64]*dbtypes.AssignedSlot, len(blockUids))
		if len(blockUids) > 0 {
			blockFilter := &dbtypes.BlockFilter{
				BlockUids:    blockUids,
				WithOrphaned: 1,
			}
			blocks := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, blockFilter, 0, uint32(len(blockUids)), 0)
			for _, b := range blocks {
				if b.Block != nil {
					blockMap[b.Block.BlockUid] = b
				}
			}
		}

		for _, w := range dbWithdrawals {
			slot := w.BlockUid >> 16
			wd := &models.BuilderPageDataWithdrawal{
				SlotNumber: slot,
				Time:       chainState.SlotToTime(phase0.Slot(slot)),
				Orphaned:   w.Orphaned,
				Type:       w.Type,
				Amount:     w.Amount,
			}

			if blockInfo, ok := blockMap[w.BlockUid]; ok && blockInfo.Block != nil {
				wd.BlockRoot = blockInfo.Block.Root
			}

			if w.RefSlot != nil {
				wd.RefSlot = *w.RefSlot >> 16
				if refBlock, ok := blockMap[*w.RefSlot]; ok && refBlock.Block != nil {
					wd.RefSlotRoot = refBlock.Block.Root
				}
			}

			pageData.Withdrawals = append(pageData.Withdrawals, wd)
		}
		pageData.WithdrawalCount = uint64(len(pageData.Withdrawals))
	}

	ensAddrs := make([][]byte, 0, 1+len(pageData.RecentBlocks)+len(pageData.RecentBids)+len(pageData.RecentDeposits))
	ensAddrs = append(ensAddrs, pageData.ExecutionAddress)
	for _, block := range pageData.RecentBlocks {
		ensAddrs = append(ensAddrs, block.FeeRecipient)
	}
	for _, bid := range pageData.RecentBids {
		ensAddrs = append(ensAddrs, bid.FeeRecipient)
	}
	for _, deposit := range pageData.RecentDeposits {
		ensAddrs = append(ensAddrs, deposit.DepositorAddress)
		if deposit.TransactionDetails != nil {
			ensAddrs = appendEnsHexAddrs(ensAddrs, deposit.TransactionDetails.TxOrigin, deposit.TransactionDetails.TxTarget)
		}
	}
	for _, registration := range pageData.PQRegistrations {
		if registration.TransactionDetails != nil {
			ensAddrs = appendEnsHexAddrs(ensAddrs, registration.TransactionDetails.TxOrigin, registration.TransactionDetails.TxTarget)
		}
	}
	if pageData.ExitReasonTxDetails != nil {
		ensAddrs = appendEnsHexAddrs(ensAddrs, pageData.ExitReasonTxDetails.TxOrigin, pageData.ExitReasonTxDetails.TxTarget)
	}
	pageData.SetEnsNames(resolveEnsNames(ctx, ensAddrs))

	return pageData, 10 * time.Minute
}

func buildBuilderRecentBlocks(ctx context.Context, builderIndex uint64, minSlot uint64, maxSlot *uint64, chainState *consensus.ChainState) []*models.BuilderPageDataBlock {
	// Filter blocks by builder index, scoped to this builder's tenure on the index (index reuse).
	builderIndexInt64 := int64(builderIndex)
	filter := &dbtypes.BlockFilter{
		BuilderIndex: &builderIndexInt64,
		MinSlot:      &minSlot,
		MaxSlot:      maxSlot,
		WithOrphaned: 1, // Include both canonical and orphaned
		WithMissing:  0, // Exclude missing blocks
	}

	// Get blocks built by this builder via chainservice (cache + DB)
	dbBlocks := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, filter, 0, 20, 0)

	validBlocks := make([]*dbtypes.Slot, 0, len(dbBlocks))
	for _, assignedSlot := range dbBlocks {
		if assignedSlot.Block == nil {
			continue
		}

		validBlocks = append(validBlocks, assignedSlot.Block)
	}

	blocks := make([]*models.BuilderPageDataBlock, 0, len(validBlocks))
	for _, slot := range validBlocks {
		blocks = append(blocks, &models.BuilderPageDataBlock{
			Epoch:        uint64(chainState.EpochOfSlot(phase0.Slot(slot.Slot))),
			Slot:         slot.Slot,
			Ts:           chainState.SlotToTime(phase0.Slot(slot.Slot)),
			BlockRoot:    slot.Root,
			BlockHash:    slot.EthBlockHash,
			Status:       uint16(slot.PayloadStatus),
			FeeRecipient: slot.EthFeeRecipient,
			GasLimit:     slot.EthGasLimit,
			Value:        slot.EthBidValue,
		})
	}

	return blocks
}

func buildBuilderRecentBids(ctx context.Context, builderIndex uint64, tenureMinSlot uint64, tenureMaxSlot *uint64, chainState *consensus.ChainState) []*models.BuilderPageDataBid {
	// Scope bids to this builder's tenure on the index so a reused index doesn't mix predecessors' bids.
	// Route through the chainservice so recent (not-yet-flushed) cached bids are included alongside DB.
	bids := services.GlobalBeaconService.GetBuilderBids(ctx, builderIndex, tenureMinSlot, tenureMaxSlot, 20)
	if len(bids) == 0 {
		return nil
	}

	// Collect block hashes and determine slot range for batch lookup
	bidBlockHashes := make(map[string]bool, len(bids))
	var minSlot, maxSlot uint64
	for i, bid := range bids {
		bidBlockHashes[fmt.Sprintf("%x", bid.BlockHash)] = true
		if i == 0 || bid.Slot > maxSlot {
			maxSlot = bid.Slot
		}
		if i == 0 || bid.Slot < minSlot {
			minSlot = bid.Slot
		}
	}

	// Batch fetch blocks for the slot range via chainservice (covers cache + DB)
	canonicalBlockHashes := make(map[string]bool, len(bids))
	builderIndexInt64 := int64(builderIndex)
	blockFilter := &dbtypes.BlockFilter{
		BuilderIndex: &builderIndexInt64,
		MinSlot:      &minSlot,
		MaxSlot:      &maxSlot,
		WithOrphaned: 1,
		WithMissing:  0,
	}
	dbBlocks := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, blockFilter, 0, uint32(len(bids)*2), 0)
	for _, assignedSlot := range dbBlocks {
		if assignedSlot.Block == nil {
			continue
		}
		hashKey := fmt.Sprintf("%x", assignedSlot.Block.EthBlockHash)
		if bidBlockHashes[hashKey] && assignedSlot.Block.PayloadStatus == dbtypes.PayloadStatusCanonical {
			canonicalBlockHashes[hashKey] = true
		}
	}

	result := make([]*models.BuilderPageDataBid, 0, len(bids))
	for _, bid := range bids {
		bidData := &models.BuilderPageDataBid{
			Slot:         bid.Slot,
			Ts:           chainState.SlotToTime(phase0.Slot(bid.Slot)),
			ParentRoot:   bid.ParentRoot,
			ParentHash:   bid.ParentHash,
			BlockHash:    bid.BlockHash,
			FeeRecipient: bid.FeeRecipient,
			GasLimit:     bid.GasLimit,
			Value:        bid.Value,
			ElPayment:    bid.ElPayment,
			IsWinning:    canonicalBlockHashes[fmt.Sprintf("%x", bid.BlockHash)],
		}

		result = append(result, bidData)
	}

	return result
}

func buildBuilderRecentDeposits(ctx context.Context, pubkey []byte, chainState *consensus.ChainState) []*models.BuilderPageDataDeposit {
	result := make([]*models.BuilderPageDataDeposit, 0)

	// Query the dedicated builder deposit requests (EIP-8282) by builder pubkey.
	filter := &dbtypes.BuilderDepositFilter{
		PublicKey:    pubkey,
		WithOrphaned: 1,
	}
	deposits, _, _ := services.GlobalBeaconService.GetBuilderDepositsByFilter(ctx, filter, 0, 20)

	// builder deposits at the exact Gloas fork boundary slot are the one-time onboarding of
	// builders from the pending deposit queue (they came through the validator deposit contract).
	onboardingSlot, hasOnboardingSlot := uint64(0), false
	if specs := chainState.GetSpecs(); specs.GloasForkEpoch != nil {
		onboardingSlot = *specs.GloasForkEpoch * specs.SlotsPerEpoch
		hasOnboardingSlot = true
	}

	for _, deposit := range deposits {
		entry := &models.BuilderPageDataDeposit{
			Type: "deposit",
		}
		if deposit.Request != nil {
			entry.SlotNumber = deposit.Request.SlotNumber
			entry.SlotRoot = deposit.Request.SlotRoot
			entry.Time = chainState.SlotToTime(phase0.Slot(deposit.Request.SlotNumber))
			entry.Orphaned = deposit.RequestOrphaned
			entry.Amount = deposit.Request.Amount
			entry.IsOnboarding = hasOnboardingSlot && deposit.Request.SlotNumber == onboardingSlot
		} else if deposit.Transaction != nil {
			entry.Amount = deposit.Transaction.Amount
			entry.Time = time.Unix(int64(deposit.Transaction.BlockTime), 0)
		}

		// Add transaction details if available
		if deposit.Transaction != nil {
			entry.HasTransaction = true
			entry.TransactionHash = deposit.Transaction.TxHash
			entry.DepositorAddress = deposit.Transaction.TxSender
			entry.TransactionDetails = &models.BuilderPageDataDepositTxDetails{
				BlockNumber: deposit.Transaction.BlockNumber,
				BlockHash:   fmt.Sprintf("%#x", deposit.Transaction.BlockRoot),
				BlockTime:   deposit.Transaction.BlockTime,
				TxOrigin:    common.Address(deposit.Transaction.TxSender).Hex(),
				TxTarget:    common.Address(deposit.Transaction.TxTarget).Hex(),
				TxHash:      fmt.Sprintf("%#x", deposit.Transaction.TxHash),
			}
		}

		result = append(result, entry)
	}

	return result
}
