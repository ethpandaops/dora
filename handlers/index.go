package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"
)

// Index will return the main "index" page using a go template
func Index(w http.ResponseWriter, r *http.Request) {
	var indexTemplateFiles = append(layoutTemplateFiles,
		"index/index.html",
		"index/networkOverview.html",
		"index/recentBlocks.html",
		"index/recentEpochs.html",
		"index/recentSlots.html",
		"_svg/timeline.html",
	)

	var indexTemplate = templates.GetTemplate(indexTemplateFiles...)
	data := InitPageData(w, r, "index", "", "", indexTemplateFiles)

	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 1)
	if pageError == nil {
		data.Data, pageError = getIndexPageData()
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "index.go", "Index", "", indexTemplate.ExecuteTemplate(w, "layout", data)) != nil {
		return // an error has occurred and was processed
	}
}

func IndexData(w http.ResponseWriter, r *http.Request) {
	var pageData *models.IndexPageData
	var pageError error
	pageError = services.GlobalCallRateLimiter.CheckCallLimit(r, 1)
	if pageError == nil {
		pageData, pageError = getIndexPageData()
	}
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	// stamp live server time outside of cached page data so clients can correct local clock drift
	w.Header().Set("X-Server-Time", strconv.FormatInt(time.Now().UnixMilli(), 10))
	w.Header().Set("Content-Type", "application/json")
	err := json.NewEncoder(w).Encode(pageData)
	if err != nil {
		logrus.WithError(err).Error("error encoding index data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
	}
}

func getIndexPageData() (*models.IndexPageData, error) {
	pageData := &models.IndexPageData{}
	pageCacheKey := "index"
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildIndexPageData(pageCall.CallCtx)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.IndexPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildIndexPageData(ctx context.Context) (*models.IndexPageData, time.Duration) {
	logrus.Debugf("index page called")

	recentEpochCount := 7
	recentBlockCount := 7
	recentSlotsCount := 16

	// network overview
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()
	currentEpoch := chainState.CurrentEpoch()
	currentSlot := chainState.CurrentSlot()
	currentSlotIndex := chainState.SlotToSlotIndex(currentSlot) + 1

	finalizedEpoch, _ := chainState.GetFinalizedCheckpoint()
	justifiedEpoch, _ := chainState.GetJustifiedCheckpoint()
	safeSlot, safeRoot, lastFastConfirmation := chainState.GetFastConfirmedBlock()

	syncState := dbtypes.IndexerSyncState{}
	db.GetExplorerState(ctx, "indexer.syncstate", &syncState)
	var isSynced bool
	if finalizedEpoch >= 1 {
		isSynced = syncState.Epoch >= uint64(finalizedEpoch-1)
	} else {
		isSynced = true
	}

	pageData := &models.IndexPageData{
		NetworkName:           specs.ConfigName,
		DepositContract:       common.Address(specs.DepositContractAddress).String(),
		ShowSyncingMessage:    !isSynced,
		SlotsPerEpoch:         specs.SlotsPerEpoch,
		SlotDurationMs:        uint64(chainState.GetCurrentSlotDuration().Milliseconds()),
		EpochDurationMs:       uint64(chainState.GetCurrentSlotDuration().Milliseconds()) * specs.SlotsPerEpoch,
		CurrentEpoch:          uint64(currentEpoch),
		CurrentFinalizedEpoch: int64(finalizedEpoch),
		CurrentJustifiedEpoch: int64(justifiedEpoch),
		CurrentSlot:           uint64(currentSlot),
		CurrentScheduledCount: specs.SlotsPerEpoch - uint64(currentSlotIndex),
		CurrentEpochProgress:  float64(100) * float64(currentSlotIndex) / float64(specs.SlotsPerEpoch),
		FcrEnabled:            !lastFastConfirmation.IsZero(),
		SafeSlot:              uint64(safeSlot),
		SafeRoot:              safeRoot[:],
	}
	if utils.Config.Chain.DisplayName != "" {
		pageData.NetworkName = utils.Config.Chain.DisplayName
	}

	recentEpochStatsValues, _ := services.GlobalBeaconService.GetRecentEpochStats(nil)

	if recentEpochStatsValues != nil {
		pageData.ActiveValidatorCount = recentEpochStatsValues.ActiveValidators
		pageData.TotalEligibleEther = uint64(recentEpochStatsValues.EffectiveBalance)
		pageData.AverageValidatorBalance = uint64(recentEpochStatsValues.ActiveBalance) / recentEpochStatsValues.ActiveValidators
	}

	activationQueueLength, exitQueueLength := services.GlobalBeaconService.GetBeaconIndexer().GetActivationExitQueueLengths(currentEpoch, nil)
	pageData.EnteringValidatorCount = activationQueueLength
	pageData.ExitingValidatorCount = exitQueueLength

	if specs.ElectraForkEpoch != nil && *specs.ElectraForkEpoch <= uint64(currentEpoch) {
		// electra deposit queue - use the shared indexed queue so the entering counts match
		// the deposits page (TotalNew counts projected validators that the raw queue does not).
		headBlock := services.GlobalBeaconService.GetBeaconIndexer().GetCanonicalHead(nil)
		queuedDeposits := services.GlobalBeaconService.GetIndexedDepositQueue(ctx, headBlock)
		if queuedDeposits != nil {
			pageData.EnteringValidatorCount = queuedDeposits.TotalNew
			pageData.EnteringEtherAmount = uint64(queuedDeposits.TotalGwei)
			// Deposits consume the activation-only churn budget from Gloas on (EIP-8061).
			pageData.EtherChurnPerEpoch = chainState.GetActivationChurnLimit(currentEpoch, pageData.TotalEligibleEther)
			pageData.EtherChurnPerDay = pageData.EtherChurnPerEpoch * 225

			// QueueEstimation is the epoch the queue is fully processed; render the remaining
			// time as a coarse "X days and Y hours" string (0 for an empty/all-postponed queue).
			if queuedDeposits.QueueEstimation > 0 {
				depositQueueTime := time.Until(chainState.EpochToTime(queuedDeposits.QueueEstimation))
				if depositQueueTime > 0 {
					depositQueueDays := int(depositQueueTime.Hours()) / 24
					depositQueueHours := int(depositQueueTime.Hours()) % 24
					pageData.NewDepositProcessAfter = fmt.Sprintf("%d days and %d hours", depositQueueDays, depositQueueHours)
				}
			}
		}
	} else {
		// pre-electra
		pageData.ValidatorsPerEpoch = chainState.GetValidatorChurnLimit(pageData.ActiveValidatorCount)
		pageData.ValidatorsPerDay = pageData.ValidatorsPerEpoch * 225
		depositQueueTime := float64(pageData.EnteringValidatorCount) / float64(pageData.ValidatorsPerDay)
		if depositQueueTime > 0 {
			depositQueueDays, depositQueueFractionalDays := math.Modf(depositQueueTime)
			depositQueueHours := int(depositQueueFractionalDays * 24)
			pageData.NewDepositProcessAfter = fmt.Sprintf("%d days and %d hours", int(depositQueueDays), depositQueueHours)
		}
	}

	networkGenesis, _ := services.GlobalBeaconService.GetGenesis()
	if networkGenesis != nil {
		pageData.GenesisTime = networkGenesis.GenesisTime
		pageData.GenesisForkVersion = networkGenesis.GenesisForkVersion[:]
		pageData.GenesisValidatorsRoot = networkGenesis.GenesisValidatorsRoot[:]
	}

	pageData.NetworkForks = make([]*models.IndexPageDataForks, 0)

	// Add Phase0 (Genesis) fork
	if networkGenesis != nil {
		forkDigest := chainState.GetForkDigest(phase0.Version(networkGenesis.GenesisForkVersion), nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Phase0",
			Epoch:      0,
			Version:    networkGenesis.GenesisForkVersion[:],
			Time:       uint64(networkGenesis.GenesisTime.Unix()),
			Active:     true,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}

	// Add consensus forks
	if specs.AltairForkEpoch != nil && *specs.AltairForkEpoch < uint64(18446744073709551615) {
		forkDigest := chainState.GetForkDigest(specs.AltairForkVersion, nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Altair",
			Epoch:      *specs.AltairForkEpoch,
			Version:    specs.AltairForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.AltairForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.AltairForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.BellatrixForkEpoch != nil && *specs.BellatrixForkEpoch < uint64(18446744073709551615) {
		forkDigest := chainState.GetForkDigest(specs.BellatrixForkVersion, nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Bellatrix",
			Epoch:      *specs.BellatrixForkEpoch,
			Version:    specs.BellatrixForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.BellatrixForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.BellatrixForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.CapellaForkEpoch != nil && *specs.CapellaForkEpoch < uint64(18446744073709551615) {
		forkDigest := chainState.GetForkDigest(specs.CapellaForkVersion, nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Capella",
			Epoch:      *specs.CapellaForkEpoch,
			Version:    specs.CapellaForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.CapellaForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.CapellaForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.DenebForkEpoch != nil && *specs.DenebForkEpoch < uint64(18446744073709551615) {
		forkDigest := chainState.GetForkDigest(specs.DenebForkVersion, nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Deneb",
			Epoch:      *specs.DenebForkEpoch,
			Version:    specs.DenebForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.DenebForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.DenebForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.ElectraForkEpoch != nil && *specs.ElectraForkEpoch < uint64(18446744073709551615) {
		forkDigest := chainState.GetForkDigest(specs.ElectraForkVersion, nil)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Electra",
			Epoch:      *specs.ElectraForkEpoch,
			Version:    specs.ElectraForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.ElectraForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.ElectraForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.FuluForkEpoch != nil && *specs.FuluForkEpoch < uint64(18446744073709551615) {
		currentBlobParams := &consensus.BlobScheduleEntry{
			Epoch:            *specs.ElectraForkEpoch,
			MaxBlobsPerBlock: specs.MaxBlobsPerBlockElectra,
		}
		forkDigest := chainState.GetForkDigest(specs.FuluForkVersion, currentBlobParams)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Fulu",
			Epoch:      *specs.FuluForkEpoch,
			Version:    specs.FuluForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.FuluForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.FuluForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}
	if specs.GloasForkEpoch != nil && *specs.GloasForkEpoch < uint64(18446744073709551615) {
		blobParams := chainState.GetBlobScheduleForEpoch(phase0.Epoch(*specs.GloasForkEpoch))
		forkDigest := chainState.GetForkDigest(specs.GloasForkVersion, blobParams)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Gloas",
			Epoch:      *specs.GloasForkEpoch,
			Version:    specs.GloasForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.GloasForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.GloasForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}

	if specs.HezeForkEpoch != nil && *specs.HezeForkEpoch < uint64(18446744073709551615) {
		blobParams := chainState.GetBlobScheduleForEpoch(phase0.Epoch(*specs.HezeForkEpoch))
		forkDigest := chainState.GetForkDigest(specs.HezeForkVersion, blobParams)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "Heze",
			Epoch:      *specs.HezeForkEpoch,
			Version:    specs.HezeForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.HezeForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.HezeForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}

	if specs.Eip8450ForkEpoch != nil && *specs.Eip8450ForkEpoch < uint64(18446744073709551615) {
		blobParams := chainState.GetBlobScheduleForEpoch(phase0.Epoch(*specs.Eip8450ForkEpoch))
		forkDigest := chainState.GetForkDigest(specs.Eip8450ForkVersion, blobParams)
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       "EIP-8450",
			Epoch:      *specs.Eip8450ForkEpoch,
			Version:    specs.Eip8450ForkVersion[:],
			Time:       uint64(chainState.EpochToTime(phase0.Epoch(*specs.Eip8450ForkEpoch)).Unix()),
			Active:     uint64(currentEpoch) >= *specs.Eip8450ForkEpoch,
			Type:       "consensus",
			ForkDigest: forkDigest[:],
		})
	}

	// Add BPO forks (from el genesis config if available, cl BLOB_SCHEDULE otherwise)
	for _, bpoFork := range services.GlobalBeaconService.GetBpoForks() {
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:             bpoFork.Name,
			Epoch:            uint64(bpoFork.Epoch),
			Version:          nil, // BPO forks don't have fork versions
			Time:             uint64(bpoFork.Time.Unix()),
			Active:           currentEpoch >= bpoFork.Epoch,
			Type:             "bpo",
			MaxBlobsPerBlock: &bpoFork.MaxBlobsPerBlock,
			ForkDigest:       bpoFork.ForkDigest[:],
		})
	}

	// Add EL-only forks (EL fork scheduled while its CL counterpart is not)
	for _, elFork := range services.GlobalBeaconService.GetElOnlyForks() {
		pageData.NetworkForks = append(pageData.NetworkForks, &models.IndexPageDataForks{
			Name:       elFork.Name,
			Epoch:      uint64(elFork.Epoch),
			Version:    nil, // the CL fork version does not change
			Time:       uint64(elFork.Time.Unix()),
			Active:     currentEpoch >= elFork.Epoch,
			Type:       "execution",
			ForkDigest: elFork.ForkDigest[:],
		})
	}

	// Sort all forks by epoch
	sort.Slice(pageData.NetworkForks, func(i, j int) bool {
		return pageData.NetworkForks[i].Epoch < pageData.NetworkForks[j].Epoch
	})

	// load recent epochs
	buildIndexPageRecentEpochsData(ctx, pageData, currentEpoch, finalizedEpoch, justifiedEpoch, recentEpochCount)

	// load recent blocks
	buildIndexPageRecentBlocksData(ctx, pageData, recentBlockCount)

	// load recent slots
	buildIndexPageRecentSlotsData(ctx, pageData, currentSlot, recentSlotsCount)

	return pageData, 12 * time.Second
}

func buildIndexPageRecentEpochsData(ctx context.Context, pageData *models.IndexPageData, currentEpoch phase0.Epoch, finalizedEpoch phase0.Epoch, justifiedEpoch phase0.Epoch, recentEpochCount int) {
	pageData.RecentEpochs = make([]*models.IndexPageDataEpochs, 0)

	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()

	epochsData := services.GlobalBeaconService.GetDbEpochs(ctx, uint64(currentEpoch), uint32(recentEpochCount))
	for i := 0; i < len(epochsData); i++ {
		epochData := epochsData[i]
		if epochData == nil {
			continue
		}
		voteParticipation := float64(1)
		if epochData.Eligible > 0 {
			voteParticipation = float64(epochData.VotedTarget) * 100.0 / float64(epochData.Eligible)
		}
		proposalParticipation := float64(0)
		if specs.SlotsPerEpoch > 0 {
			proposalParticipation = float64(epochData.BlockCount) * 100.0 / float64(specs.SlotsPerEpoch)
		}

		// Pre-ePBS the execution payload is bundled inside the beacon block, so every
		// canonical block implicitly carries a payload. Post-ePBS (EIP-7732) payloads are
		// revealed separately and may be missing, so use the dedicated payload count.
		payloadCount := uint64(epochData.BlockCount)
		if chainState.IsEip7732Enabled(phase0.Epoch(epochData.Epoch)) {
			payloadCount = epochData.PayloadCount
		}
		payloadParticipation := float64(0)
		if specs.SlotsPerEpoch > 0 {
			payloadParticipation = float64(payloadCount) * 100.0 / float64(specs.SlotsPerEpoch)
		}

		pageData.RecentEpochs = append(pageData.RecentEpochs, &models.IndexPageDataEpochs{
			Epoch:                 epochData.Epoch,
			Ts:                    chainState.EpochToTime(phase0.Epoch(epochData.Epoch)),
			Finalized:             uint64(finalizedEpoch) > 0 && uint64(finalizedEpoch) >= epochData.Epoch,
			Justified:             uint64(justifiedEpoch) > 0 && uint64(justifiedEpoch) >= epochData.Epoch,
			EligibleEther:         epochData.Eligible,
			TargetVoted:           epochData.VotedTarget,
			VoteParticipation:     voteParticipation,
			BlockCount:            uint64(epochData.BlockCount),
			SlotsPerEpoch:         specs.SlotsPerEpoch,
			ProposalParticipation: proposalParticipation,
			PayloadCount:          payloadCount,
			PayloadParticipation:  payloadParticipation,
		})
	}
	pageData.RecentEpochCount = uint64(len(pageData.RecentEpochs))
}

// resolveBuildSource maps a db builder index (-1 = self-built) to the model fields
// driving the proposer build-source icon (house / hard-hat), matching the slots page.
func resolveBuildSource(dbBuilderIndex int64) (hasBuilder bool, builderIndex uint64, builderName string, builderURL string) {
	if dbBuilderIndex == -1 {
		return true, math.MaxUint64, "", ""
	}
	if dbBuilderIndex < 0 {
		return false, 0, "", ""
	}
	builderIndex = uint64(dbBuilderIndex)
	builderName = services.GlobalBeaconService.GetValidatorName(builderIndex | services.BuilderIndexFlag)
	builderURL = services.GlobalBeaconService.GetBuilderURL(builderIndex)
	return true, builderIndex, builderName, builderURL
}

func buildIndexPageRecentBlocksData(ctx context.Context, pageData *models.IndexPageData, recentBlockCount int) {
	pageData.RecentBlocks = make([]*models.IndexPageDataBlocks, 0)

	chainState := services.GlobalBeaconService.GetChainState()

	blocksData := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, &dbtypes.BlockFilter{
		WithOrphaned: 0,
		WithMissing:  0,
	}, 0, uint32(recentBlockCount), 0)
	limit := len(blocksData)
	if limit > recentBlockCount {
		limit = recentBlockCount
	}

	for i := 0; i < limit; i++ {
		blockData := blocksData[i].Block
		if blockData == nil {
			continue
		}

		epoch := chainState.EpochOfSlot(phase0.Slot(blockData.Slot))

		payloadStatus := blockData.PayloadStatus
		if !chainState.IsEip7732Enabled(epoch) {
			payloadStatus = dbtypes.PayloadStatusCanonical
		}

		blockModel := &models.IndexPageDataBlocks{
			Epoch:         uint64(epoch),
			Slot:          blockData.Slot,
			Ts:            chainState.SlotToTime(phase0.Slot(blockData.Slot)),
			Proposer:      blockData.Proposer,
			ProposerName:  services.GlobalBeaconService.GetValidatorNameAt(blockData.Proposer, phase0.Slot(blockData.Slot)),
			Status:        uint8(blockData.Status),
			PayloadStatus: uint8(payloadStatus),
			BlockRoot:     blockData.Root,
		}
		blockModel.HasBuilder, blockModel.BuilderIndex, blockModel.BuilderName, blockModel.BuilderURL = resolveBuildSource(blockData.BuilderIndex)
		if blockData.EthBlockNumber != nil {
			blockModel.WithEthBlock = true
			blockModel.EthBlock = *blockData.EthBlockNumber
			if utils.Config.Frontend.EthExplorerLink != "" {
				blockModel.EthBlockLink, _ = url.JoinPath(utils.Config.Frontend.EthExplorerLink, "block", strconv.FormatUint(blockModel.EthBlock, 10))
			}
		}
		pageData.RecentBlocks = append(pageData.RecentBlocks, blockModel)
	}
	pageData.RecentBlockCount = uint64(len(pageData.RecentBlocks))
}

func buildIndexPageRecentSlotsData(ctx context.Context, pageData *models.IndexPageData, firstSlot phase0.Slot, slotLimit int) {
	var lastSlot uint64
	if uint64(firstSlot) >= uint64(slotLimit) {
		lastSlot = uint64(firstSlot) - uint64(slotLimit)
	} else {
		lastSlot = 0
	}

	chainState := services.GlobalBeaconService.GetChainState()
	safeSlot, _, lastFastConfirmation := chainState.GetFastConfirmedBlock()
	fcrEnabled := !lastFastConfirmation.IsZero()

	// load slots
	pageData.RecentSlots = make([]*models.IndexPageDataSlots, 0)
	dbSlots := services.GlobalBeaconService.GetDbBlocksForSlots(ctx, uint64(firstSlot), uint32(slotLimit), true, true)
	dbIdx := 0
	dbCnt := len(dbSlots)
	blockCount := uint64(0)
	openForks := map[int][]byte{}
	maxOpenFork := 0
	upgrades := services.GlobalBeaconService.GetUpgradeWindows(ctx, lastSlot, uint64(firstSlot), nil)

	for slotIdx := int64(firstSlot); slotIdx >= int64(lastSlot); slotIdx-- {
		slot := uint64(slotIdx)
		for dbIdx < dbCnt && dbSlots[dbIdx] != nil && dbSlots[dbIdx].Slot == slot {
			dbSlot := dbSlots[dbIdx]
			dbIdx++

			epoch := chainState.EpochOfSlot(phase0.Slot(dbSlot.Slot))

			payloadStatus := dbSlot.PayloadStatus
			if !chainState.IsEip7732Enabled(phase0.Epoch(epoch)) {
				payloadStatus = dbtypes.PayloadStatusCanonical
			}

			slotData := &models.IndexPageDataSlots{
				Slot:          slot,
				Epoch:         uint64(epoch),
				Ts:            chainState.SlotToTime(phase0.Slot(slot)),
				Status:        uint8(dbSlot.Status),
				PayloadStatus: uint8(payloadStatus),
				Safe:          fcrEnabled && dbSlot.Status == dbtypes.Canonical && slot <= uint64(safeSlot),
				Proposer:      dbSlot.Proposer,
				ProposerName:  services.GlobalBeaconService.GetValidatorNameAt(dbSlot.Proposer, phase0.Slot(slot)),
				BlockRoot:     dbSlot.Root,
				ParentRoot:    dbSlot.ParentRoot,
				ForkGraph:     make([]*models.IndexPageDataForkGraph, 0),
			}
			if dbSlot.Status > 0 {
				slotData.HasBuilder, slotData.BuilderIndex, slotData.BuilderName, slotData.BuilderURL = resolveBuildSource(dbSlot.BuilderIndex)
			}
			if dbSlot.Status == dbtypes.Missing || dbSlot.Status == dbtypes.Orphaned {
				slotData.UpgradeLink, slotData.UpgradeTitle, slotData.UpgradeIcon = upgrades.Marker(slot, dbSlot.Proposer)
			}
			pageData.RecentSlots = append(pageData.RecentSlots, slotData)
			blockCount++
			buildIndexPageSlotGraph(slotData, &maxOpenFork, openForks)

			if blockCount >= uint64(slotLimit) {
				break
			}
		}
	}
	pageData.RecentSlotCount = uint64(blockCount)
	pageData.ForkTreeWidth = int32((maxOpenFork * 20) + 20)
}

func buildIndexPageSlotGraph(slotData *models.IndexPageDataSlots, maxOpenFork *int, openForks map[int][]byte) {
	// fork tree
	var forkGraphIdx int = -1
	var freeForkIdx int = -1
	getForkGraph := func(slotData *models.IndexPageDataSlots, forkIdx int) *models.IndexPageDataForkGraph {
		forkGraph := &models.IndexPageDataForkGraph{}
		graphCount := len(slotData.ForkGraph)
		if graphCount > forkIdx {
			forkGraph = slotData.ForkGraph[forkIdx]
		} else {
			for graphCount <= forkIdx {
				forkGraph = &models.IndexPageDataForkGraph{
					Index: int32(graphCount),
					Left:  int32(10 + (graphCount * 20)),
					Tiles: make([]string, 0),
				}
				slotData.ForkGraph = append(slotData.ForkGraph, forkGraph)
				graphCount++
			}
		}
		return forkGraph
	}

	addTile := func(forkGraph *models.IndexPageDataForkGraph, tile string) {
		if slices.Contains(forkGraph.Tiles, tile) {
			return
		}
		forkGraph.Tiles = append(forkGraph.Tiles, tile)
	}

	for forkIdx := 0; forkIdx < *maxOpenFork; forkIdx++ {
		forkGraph := getForkGraph(slotData, forkIdx)
		if openForks[forkIdx] == nil {
			if freeForkIdx == -1 {
				freeForkIdx = forkIdx
			}
			continue
		} else {
			addTile(forkGraph, "vline")
			if bytes.Equal(openForks[forkIdx], slotData.BlockRoot) {
				if forkGraphIdx != -1 {
					continue
				}
				forkGraphIdx = forkIdx
				openForks[forkIdx] = slotData.ParentRoot
				forkGraph.Block = true
				for targetIdx := forkIdx + 1; targetIdx < *maxOpenFork; targetIdx++ {
					if openForks[targetIdx] == nil || !bytes.Equal(openForks[targetIdx], slotData.BlockRoot) {
						continue
					}
					for idx := forkIdx + 1; idx <= targetIdx; idx++ {
						splitGraph := getForkGraph(slotData, idx)
						if idx == targetIdx {
							addTile(splitGraph, "tline")
							addTile(splitGraph, "lline")
							addTile(splitGraph, "fork")
						} else {
							addTile(splitGraph, "hline")
						}
					}
					addTile(forkGraph, "rline")
					openForks[targetIdx] = nil
				}
			}
		}
	}
	if forkGraphIdx == -1 && slotData.Status > 0 {
		// fork head
		if freeForkIdx == -1 {
			freeForkIdx = *maxOpenFork
			*maxOpenFork++
		}
		openForks[freeForkIdx] = slotData.ParentRoot
		forkGraph := getForkGraph(slotData, freeForkIdx)
		forkGraph.Block = true
		addTile(forkGraph, "bline")
	}
}
