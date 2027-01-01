package handlers

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/capella"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/gorilla/mux"
	"github.com/sirupsen/logrus"

	"github.com/ethpandaops/dora/blockdb"
	"github.com/ethpandaops/dora/clients/xatu"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/dora/indexer/beacon/statetransition"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
)

// Index will return the main "index" page using a go template
func Slot(w http.ResponseWriter, r *http.Request) {
	var slotTemplateFiles = append(layoutTemplateFiles,
		"slot/slot.html",
		"slot/overview.html",
		"slot/transactions.html",
		"slot/attestations.html",
		"slot/proofs.html",
		"slot/deposits.html",
		"slot/withdrawals.html",
		"slot/voluntary_exits.html",
		"slot/slashings.html",
		"slot/blobs.html",
		"slot/deposit_requests.html",
		"slot/withdrawal_requests.html",
		"slot/consolidation_requests.html",
		"slot/builder_deposit_requests.html",
		"slot/builder_exit_requests.html",
		"slot/validator_pq_registration_requests.html",
		"slot/builder_pq_registration_requests.html",
		"slot/bids.html",
		"slot/arrival.html",
		"_shared/arrival_chart.html",
		"slot/ptc_votes.html",
		"slot/block_access_list.html",
	)
	var notfoundTemplateFiles = append(layoutTemplateFiles,
		"slot/notfound.html",
	)

	vars := mux.Vars(r)
	slotOrHash := strings.Replace(vars["slotOrHash"], "0x", "", -1)
	blockSlot := int64(-1)
	blockRootHash, err := hex.DecodeString(slotOrHash)
	if err != nil || len(slotOrHash) != 64 {
		blockRootHash = []byte{}
		blockSlot, err = strconv.ParseInt(vars["slotOrHash"], 10, 64)
		if err != nil || blockSlot >= 2147483648 { // block slot must be lower then max int4
			data := InitPageData(w, r, "blockchain", "/slots", fmt.Sprintf("Slot %v", slotOrHash), notfoundTemplateFiles)
			w.Header().Set("Content-Type", "text/html")
			if handleTemplateError(w, r, "slot.go", "Slot", "blockSlot", templates.GetTemplate(notfoundTemplateFiles...).ExecuteTemplate(w, "layout", data)) != nil {
				return // an error has occurred and was processed
			}
			return
		}
	}

	// a download serializes the whole block, payload or receipts; it costs more
	// of the visitor's call budget than a page view
	urlArgs := r.URL.Query()
	callCost := uint(1)
	if urlArgs.Has("download") {
		callCost = 4
	}
	if pageError := services.GlobalCallRateLimiter.CheckCallLimit(r, callCost); pageError != nil {
		handlePageError(w, r, pageError)
		return
	}

	if urlArgs.Has("download") {
		if err := handleSlotDownload(r.Context(), w, blockSlot, blockRootHash, urlArgs.Get("download")); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		return
	}

	if urlArgs.Get("action") == "parse-access-list" {
		if err := handleSlotParseAccessList(w, r); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		return
	}

	pageData, pageError := getSlotPageData(blockSlot, blockRootHash)
	if pageError != nil {
		handlePageError(w, r, pageError)
		return
	}
	if pageData == nil {
		data := InitPageData(w, r, "blockchain", "/slots", fmt.Sprintf("Slot %v", slotOrHash), notfoundTemplateFiles)
		data.Data = "slot"
		w.Header().Set("Content-Type", "text/html")
		if handleTemplateError(w, r, "slot.go", "Slot", "notFound", templates.GetTemplate(notfoundTemplateFiles...).ExecuteTemplate(w, "layout", data)) != nil {
			return // an error has occurred and was processed
		}
		return
	}

	template := templates.GetTemplate(slotTemplateFiles...)
	data := InitPageData(w, r, "blockchain", "/slots", fmt.Sprintf("Slot %v", slotOrHash), slotTemplateFiles)
	data.Data = pageData
	w.Header().Set("Content-Type", "text/html")
	if handleTemplateError(w, r, "index.go", "Slot", "", template.ExecuteTemplate(w, "layout", data)) != nil {
		return // an error has occurred and was processed
	}
}

// SlotBlob handles responses for the block blobs tab
func SlotBlob(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	vars := mux.Vars(r)
	blobIndex, err := strconv.ParseUint(vars["index"], 10, 64)
	if err != nil {
		http.Error(w, "Invalid blob index", http.StatusBadRequest)
		return
	}

	blockRoot, err := hex.DecodeString(strings.Replace(vars["root"], "0x", "", -1))
	if err != nil || len(blockRoot) != 32 {
		http.Error(w, "Invalid block root", http.StatusBadRequest)
		return
	}

	// Get the block to retrieve the KZG commitment
	blockData, err := services.GlobalBeaconService.GetSlotDetailsByBlockroot(r.Context(), phase0.Root(blockRoot))
	if err != nil || blockData == nil || blockData.Block == nil || blockData.Block.Message == nil || blockData.Block.Message.Body == nil {
		http.Error(w, "Block not found", http.StatusNotFound)
		return
	}

	commitments := utils.BlockBodyBlobCommitments(blockData.Block.Message.Body)
	if int(blobIndex) >= len(commitments) {
		http.Error(w, "Blob index out of range", http.StatusBadRequest)
		return
	}

	blobData, err := services.GlobalBeaconService.GetBlockBlob(r.Context(), phase0.Root(blockRoot), blobIndex)
	if err != nil {
		logrus.WithError(err).Error("error loading blob data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
		return
	}
	if blobData == nil {
		http.Error(w, "Blob not found", http.StatusNotFound)
		return
	}

	result := &models.SlotPageBlobDetails{
		Index:         blobIndex,
		KzgCommitment: fmt.Sprintf("%x", commitments[blobIndex][:]),
		Blob:          fmt.Sprintf("%x", blobData[:]),
	}
	err = json.NewEncoder(w).Encode(result)
	if err != nil {
		logrus.WithError(err).Error("error encoding blob data")
		http.Error(w, "Internal server error", http.StatusServiceUnavailable)
	}
}

func getSlotPageData(blockSlot int64, blockRoot []byte) (*models.SlotPageData, error) {
	pageData := &models.SlotPageData{}
	pageCacheKey := fmt.Sprintf("slot:%v:%x", blockSlot, blockRoot)
	pageRes, pageErr := services.GlobalFrontendCache.ProcessCachedPage(pageCacheKey, true, pageData, func(pageCall *services.FrontendCacheProcessingPage) interface{} {
		pageData, cacheTimeout := buildSlotPageData(pageCall.CallCtx, blockSlot, blockRoot)
		pageCall.CacheTimeout = cacheTimeout
		return pageData
	})
	if pageErr == nil && pageRes != nil {
		resData, resOk := pageRes.(*models.SlotPageData)
		if !resOk {
			return nil, ErrInvalidPageModel
		}
		pageData = resData
	}
	return pageData, pageErr
}

func buildSlotPageData(ctx context.Context, blockSlot int64, blockRoot []byte) (*models.SlotPageData, time.Duration) {
	chainState := services.GlobalBeaconService.GetChainState()
	currentSlot := chainState.CurrentSlot()
	finalizedEpoch, _ := services.GlobalBeaconService.GetFinalizedEpoch()
	var blockData *services.CombinedBlockResponse
	var err error
	if blockSlot > -1 {
		if phase0.Slot(blockSlot) <= currentSlot {
			blockData, err = services.GlobalBeaconService.GetSlotDetailsBySlot(ctx, phase0.Slot(blockSlot))
		}
	} else {
		blockData, err = services.GlobalBeaconService.GetSlotDetailsByBlockroot(ctx, phase0.Root(blockRoot))
	}

	if err != nil {
		// A by-hash lookup that errors has no slot to fall back to, so surface the
		// not-found page. A by-number lookup must never 404 (it would break the
		// prev/next header navigation when traversing slots by range) - fall through
		// and render the slot as missed/unavailable instead.
		if blockSlot < 0 {
			return nil, -1
		}
		blockData = nil
	}

	var slot phase0.Slot
	if blockData != nil {
		slot = blockData.Header.Message.Slot
	} else if blockSlot > -1 {
		slot = phase0.Slot(blockSlot)
	} else {
		return nil, -1
	}
	logrus.Debugf("slot page called: %v", slot)

	epoch := chainState.EpochOfSlot(slot)

	pageData := &models.SlotPageData{
		Slot:             uint64(slot),
		Epoch:            uint64(chainState.EpochOfSlot(slot)),
		Ts:               chainState.SlotToTime(slot),
		NextSlot:         uint64(slot + 1),
		PreviousSlot:     uint64(slot - 1),
		Future:           slot >= currentSlot,
		EpochFinalized:   finalizedEpoch >= chainState.EpochOfSlot(slot),
		Badges:           []*models.SlotPageBlockBadge{},
		TracoorUrl:       utils.Config.Frontend.TracoorUrl,
		XatuEnabled:      xatu.GlobalClient != nil,
		XatuCbtEnabled:   xatu.GlobalCbtClient != nil,
		AttestersEnabled: utils.Config.Indexer.AttestationArrivals.Enabled,
	}

	var epochStatsValues *beacon.EpochStatsValues
	if chainState.EpochOfSlot(slot) >= finalizedEpoch {
		beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
		if epochStats := beaconIndexer.GetEpochStats(epoch, nil); epochStats != nil {
			epochStatsValues = epochStats.GetOrLoadValues(ctx, beaconIndexer, true, false)
		}
	}

	var cacheTimeout time.Duration
	if pageData.Future {
		timeDiff := time.Until(pageData.Ts)
		if timeDiff > 10*time.Minute {
			cacheTimeout = 10 * time.Minute
		} else {
			cacheTimeout = timeDiff
		}
	} else if pageData.EpochFinalized {
		cacheTimeout = 30 * time.Minute
	} else if blockData != nil {
		cacheTimeout = 5 * time.Minute
	} else {
		cacheTimeout = 10 * time.Second
	}

	// Get all blocks for this slot (used for multi-block display and proposer fallback)
	slotBlocks, slotBlockProposers, proofCount := getSlotBlocks(ctx, slot, blockRoot, blockData)
	pageData.SlotBlocks = slotBlocks

	if blockData == nil {
		pageData.Status = uint16(models.SlotStatusMissed)
		// A canonical block is indexed for this slot but its contents could not be
		// loaded from any client or the block db (e.g. all nodes checkpoint-synced
		// past it). Surface this as "data unavailable" rather than "missed".
		for _, sb := range slotBlocks {
			if sb.Status == uint16(models.SlotStatusFound) && len(sb.BlockRoot) == 32 {
				pageData.Status = uint16(models.SlotStatusDataUnavailable)
				break
			}
		}
		pageData.Proposer = math.MaxInt64
		if epochStatsValues != nil {
			if slotIndex := int(chainState.SlotToSlotIndex(slot)); slotIndex < len(epochStatsValues.ProposerDuties) {
				pageData.Proposer = uint64(epochStatsValues.ProposerDuties[slotIndex])
			}
		}
		if pageData.Proposer == math.MaxInt64 {
			pageData.Proposer = db.GetSlotAssignment(ctx, uint64(slot))
		}
		// If proposer is still unknown, check if there's exactly one orphaned block and use its proposer
		if pageData.Proposer == math.MaxInt64 && len(slotBlockProposers) == 1 {
			pageData.Proposer = slotBlockProposers[0]
		}
		pageData.ProposerName = services.GlobalBeaconService.GetValidatorNameAt(pageData.Proposer, slot)
		pageData.UpgradeLink, pageData.UpgradeTitle, pageData.UpgradeIcon = services.GlobalBeaconService.GetUpgradeWindows(ctx, uint64(slot), uint64(slot), &pageData.Proposer).Marker(uint64(slot), pageData.Proposer)
	} else {
		if blockData.Orphaned {
			pageData.Status = uint16(models.SlotStatusOrphaned)
		} else {
			pageData.Status = uint16(models.SlotStatusFound)
		}
		pageData.Proposer = uint64(blockData.Header.Message.ProposerIndex)
		pageData.ProposerName = services.GlobalBeaconService.GetValidatorNameAt(pageData.Proposer, blockData.Header.Message.Slot)
		if blockData.Orphaned {
			pageData.UpgradeLink, pageData.UpgradeTitle, pageData.UpgradeIcon = services.GlobalBeaconService.GetUpgradeWindows(ctx, uint64(slot), uint64(slot), &pageData.Proposer).Marker(uint64(slot), pageData.Proposer)
		}

		blockUid := uint64(blockData.Header.Message.Slot)<<16 | 0xffff
		if cacheBlock := services.GlobalBeaconService.GetBeaconIndexer().GetBlockByRoot(blockData.Root); cacheBlock != nil {
			blockUid = cacheBlock.BlockUID
		} else if dbBlock := db.GetBlockHeadByRoot(ctx, blockData.Root[:]); dbBlock != nil {
			blockUid = dbBlock.BlockUid
		}
		pageData.Block = getSlotPageBlockData(ctx, blockData, epochStatsValues, blockUid)
		// The execution proofs of the block are loaded lazily; only their count from
		// the slots index is known here.
		if pageData.Block != nil {
			pageData.Block.ExecutionProofsCount = uint64(max(proofCount, 0))
		}

		// Expose block transactions to the access-list UI via a stable field.
		if pageData.Block != nil && pageData.Block.Transactions != nil {
			pageData.TransactionDetails = pageData.Block.Transactions
		}

		// check mev block
		if pageData.Block.ExecutionData != nil {
			mevBlock := db.GetMevBlockByBlockHash(ctx, pageData.Block.ExecutionData.BlockHash)
			if mevBlock != nil {
				relays := []string{}
				for _, relay := range utils.Config.MevIndexer.Relays {
					relayFlag := uint64(1) << uint64(relay.Index)
					if mevBlock.SeenbyRelays&relayFlag > 0 {
						relays = append(relays, relay.Name)
					}
				}

				pageData.Badges = append(pageData.Badges, &models.SlotPageBlockBadge{
					Title:       "MEV Block",
					Icon:        "fa-money-bill",
					Description: fmt.Sprintf("Block proposed via Relay: %v", strings.Join(relays, ", ")),
					ClassName:   "text-bg-warning",
				})
			}
		}
	}

	// Collect system contract addresses for the access-list UI to label.
	if contracts := services.GlobalBeaconService.GetSystemContractAddresses(); len(contracts) > 0 {
		pageData.SystemContracts = make([]*types.SystemContract, 0, len(contracts))
		for addr, name := range contracts {
			pageData.SystemContracts = append(pageData.SystemContracts, &types.SystemContract{
				Address: addr.Hex(),
				Name:    name,
			})
		}
	}

	if pageData.Block != nil {
		block := pageData.Block
		ensAddrs := make([][]byte, 0)
		if block.ExecutionData != nil {
			ensAddrs = append(ensAddrs, block.ExecutionData.FeeRecipient)
		}
		for _, tx := range block.Transactions {
			ensAddrs = append(ensAddrs, tx.From, tx.To)
		}
		for _, wd := range block.Withdrawals {
			ensAddrs = append(ensAddrs, wd.Address)
		}
		for _, change := range block.BLSChanges {
			ensAddrs = append(ensAddrs, change.Address)
		}
		for _, req := range block.WithdrawalRequests {
			ensAddrs = append(ensAddrs, req.Address)
		}
		for _, req := range block.ConsolidationRequests {
			ensAddrs = append(ensAddrs, req.Address)
		}
		for _, req := range block.BuilderExitRequests {
			ensAddrs = append(ensAddrs, req.SourceAddress)
		}
		for _, req := range block.ValidatorPQRegistrationRequests {
			ensAddrs = append(ensAddrs, req.SourceAddress)
		}
		for _, req := range block.BuilderPQRegistrationRequests {
			ensAddrs = append(ensAddrs, req.SourceAddress)
		}
		pageData.SetEnsNames(resolveEnsNames(ctx, ensAddrs))
	}

	return pageData, cacheTimeout
}

// getSlotBlocks retrieves all blocks for a given slot and builds the SlotBlocks slice
// for the multi-block display. Uses GetDbBlocksByFilter which handles both cache and database.
// It also returns the execution proof count of the displayed block and a list of proposers
// from orphaned blocks (used as fallback when proposer is unknown).
func getSlotBlocks(ctx context.Context, slot phase0.Slot, currentBlockRoot []byte, currentBlockData *services.CombinedBlockResponse) ([]*models.SlotPageSlotBlock, []uint64, int16) {
	slotBlocks := make([]*models.SlotPageSlotBlock, 0)
	orphanedProposers := make([]uint64, 0)
	var proofCount int16
	hasCanonicalOrMissed := false

	// Get all blocks for the slot (from cache and database)
	slotNum := uint64(slot)
	dbBlocks := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, &dbtypes.BlockFilter{
		Slot:         &slotNum,
		WithOrphaned: 1, // include both canonical and orphaned
		WithMissing:  1, // include missing slots
	}, 0, 100, 0)

	for _, dbBlock := range dbBlocks {
		if dbBlock.Block == nil {
			// This is a missed slot row (canonical proposer info without a block)
			hasCanonicalOrMissed = true
			slotBlocks = append(slotBlocks, &models.SlotPageSlotBlock{
				BlockRoot: nil, // nil indicates missed
				Status:    uint16(models.SlotStatusMissed),
				IsCurrent: currentBlockData == nil,
			})
			continue
		}

		var blockRoot phase0.Root
		copy(blockRoot[:], dbBlock.Block.Root)

		isCanonical := dbBlock.Block.Status == dbtypes.Canonical
		if isCanonical {
			hasCanonicalOrMissed = true
		} else {
			// Track orphaned block proposers for fallback
			orphanedProposers = append(orphanedProposers, dbBlock.Block.Proposer)
		}

		isCurrent := false
		if currentBlockData != nil && blockRoot == currentBlockData.Root {
			isCurrent = true
		} else if len(currentBlockRoot) == 32 && blockRoot == phase0.Root(currentBlockRoot) {
			isCurrent = true
		}

		status := uint16(models.SlotStatusOrphaned)
		if isCanonical {
			status = uint16(models.SlotStatusFound)
		}

		slotBlocks = append(slotBlocks, &models.SlotPageSlotBlock{
			BlockRoot: blockRoot[:],
			Status:    status,
			IsCurrent: isCurrent,
		})

		if isCurrent {
			proofCount = dbBlock.Block.ProofCount
		}
	}

	// If no canonical or missed block was returned but there are orphaned blocks,
	// add a "missed (canonical)" entry (fallback for edge cases)
	if !hasCanonicalOrMissed && len(slotBlocks) > 0 {
		missedBlock := &models.SlotPageSlotBlock{
			BlockRoot: nil, // nil indicates missed
			Status:    uint16(models.SlotStatusMissed),
			IsCurrent: currentBlockData == nil,
		}
		// Insert missed block at the beginning
		slotBlocks = append([]*models.SlotPageSlotBlock{missedBlock}, slotBlocks...)
	}

	return slotBlocks, orphanedProposers, proofCount
}

func getSlotPageBlockData(ctx context.Context, blockData *services.CombinedBlockResponse, epochStatsValues *beacon.EpochStatsValues, blockUid uint64) *models.SlotPageBlockData {
	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()

	if blockData.Block == nil || blockData.Block.Message == nil || blockData.Block.Message.Body == nil {
		return nil
	}

	body := blockData.Block.Message.Body
	graffiti := body.Graffiti
	randaoReveal := body.RANDAOReveal
	eth1Data := body.ETH1Data
	attestations := body.Attestations
	deposits := body.Deposits
	voluntaryExits := body.VoluntaryExits
	attesterSlashings := body.AttesterSlashings
	proposerSlashings := body.ProposerSlashings
	blsToExecChanges := body.BLSToExecutionChanges
	syncAggregate := body.SyncAggregate
	blobKzgCommitments := utils.BlockBodyBlobCommitments(body)
	var executionWithdrawals []*capella.Withdrawal
	if body.ExecutionPayload != nil {
		executionWithdrawals = body.ExecutionPayload.Withdrawals
	}

	pageData := &models.SlotPageBlockData{
		BlockRoot:              blockData.Root[:],
		ParentRoot:             blockData.Header.Message.ParentRoot[:],
		StateRoot:              blockData.Header.Message.StateRoot[:],
		BodyRoot:               blockData.Header.Message.BodyRoot[:],
		Graffiti:               graffiti[:],
		ValidatorNames:         make([]models.SlotPageValidatorName, 0),
		SlotsPerEpoch:          specs.SlotsPerEpoch,
		TargetCommitteeSize:    specs.TargetCommitteeSize,
		MaxCommitteesPerSlot:   specs.MaxCommitteesPerSlot,
		ProposerSlashingsCount: uint64(len(proposerSlashings)),
		AttesterSlashingsCount: uint64(len(attesterSlashings)),
		AttestationsCount:      uint64(len(attestations)),
		DepositsCount:          uint64(len(deposits)),
		VoluntaryExitsCount:    uint64(len(voluntaryExits)),
		SlashingsCount:         uint64(len(proposerSlashings)) + uint64(len(attesterSlashings)),
	}

	if blockData.Block.Version == spec.DataVersionIzar {
		signature := blockData.Block.Signature
		vrfProof := make([]byte, 0, len(body.VRFReveal)*len(body.VRFReveal[0]))

		for i := range body.VRFReveal {
			vrfProof = append(vrfProof, body.VRFReveal[i][:]...)
		}

		attestationSignatures := uint64(0)
		for _, attestation := range attestations {
			if attestation != nil {
				attestationSignatures += uint64(len(attestation.Signatures))
			}
		}

		pageData.Izar = &models.SlotPageIzarData{
			Signature:             signature[:],
			SignatureLeafIndex:    uint64(signature.LeafIndex()),
			VRFLeaf:               body.VRFReveal[0][:],
			VRFProof:              vrfProof,
			AttestationSignatures: attestationSignatures,
		}
	} else {
		pageData.Signature = utils.SignatureBytes(blockData.Header.Version, &blockData.Header.Signature)
		pageData.RandaoReveal = randaoReveal[:]
	}

	if eth1Data != nil {
		pageData.HasEth1Data = true
		pageData.Eth1dataDepositroot = eth1Data.DepositRoot[:]
		pageData.Eth1dataDepositcount = eth1Data.DepositCount
		pageData.Eth1dataBlockhash = eth1Data.BlockHash
	}

	epoch := chainState.EpochOfSlot(blockData.Header.Message.Slot)
	assignmentsMap := make(map[phase0.Epoch]*beacon.EpochStatsValues)
	assignmentsLoaded := make(map[phase0.Epoch]bool)
	dbEpochMap := make(map[phase0.Epoch]*dbtypes.Epoch)
	dbEpochLoaded := make(map[phase0.Epoch]bool)
	izarCommitteeValidators := make(map[phase0.Epoch]uint64)
	assignmentsMap[epoch] = epochStatsValues
	assignmentsLoaded[epoch] = true

	// The head blocks the attestations vote for are resolved in one go.
	attHeadRoots := make([]phase0.Root, 0, len(attestations))
	for _, att := range attestations {
		if att != nil && att.Data != nil {
			attHeadRoots = append(attHeadRoots, att.Data.BeaconBlockRoot)
		}
	}
	attHeadBlocks := services.GlobalBeaconService.GetBlockSlotsByRoots(ctx, attHeadRoots)

	// Committee membership is loaded on demand via /slot/{slot}/duties; only the
	// committee indices and aggregation bits are populated here.
	pageData.Attestations = make([]*models.SlotPageAttestation, pageData.AttestationsCount)
	for i, att := range attestations {
		if att == nil || att.Data == nil {
			continue
		}

		attData := att.Data
		attSignature := att.Signature
		attAggregationBits := att.AggregationBits

		totalActiveValidators := uint64(0)

		attEpoch := chainState.EpochOfSlot(attData.Slot)
		if !assignmentsLoaded[attEpoch] { // get epoch duties from cache
			assignmentsLoaded[attEpoch] = true
			beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
			if epochStats := beaconIndexer.GetEpochStats(attEpoch, nil); epochStats != nil {
				epochStatsValues := epochStats.GetOrLoadValues(ctx, beaconIndexer, true, false)

				assignmentsMap[attEpoch] = epochStatsValues
			}
		}

		if assignmentsMap[attEpoch] != nil {
			totalActiveValidators = assignmentsMap[attEpoch].CommitteeValidatorCount()
		} else if specs.IsIzarActive(attEpoch) {
			if _, loaded := izarCommitteeValidators[attEpoch]; !loaded {
				count := uint64(0)
				for _, slotCommittees := range services.GlobalBeaconService.GetEpochCommittees(ctx, attEpoch) {
					for _, committee := range slotCommittees {
						count += uint64(len(committee))
					}
				}
				izarCommitteeValidators[attEpoch] = count
			}

			totalActiveValidators = izarCommitteeValidators[attEpoch]
		} else {
			if !dbEpochLoaded[attEpoch] {
				dbEpochLoaded[attEpoch] = true
				dbEpochs := db.GetEpochs(ctx, uint64(attEpoch), 1)
				if len(dbEpochs) > 0 && dbEpochs[0].Epoch == uint64(attEpoch) {
					dbEpochMap[attEpoch] = dbEpochs[0]
				}
			}

			if dbEpochMap[attEpoch] != nil {
				totalActiveValidators = dbEpochMap[attEpoch].ValidatorCount
			}
		}

		attPageData := models.SlotPageAttestation{
			Slot:            uint64(attData.Slot),
			TotalActive:     totalActiveValidators,
			AggregationBits: attAggregationBits,
			Signature:       attSignature[:],
			BeaconBlockRoot: attData.BeaconBlockRoot[:],
			SourceEpoch:     uint64(attData.Source.Epoch),
			SourceRoot:      attData.Source.Root[:],
			TargetEpoch:     uint64(attData.Target.Epoch),
			TargetRoot:      attData.Target.Root[:],
		}

		if slot, ok := attHeadBlocks[attData.BeaconBlockRoot]; ok {
			attPageData.BeaconBlockSlot = uint64(slot)
		}

		if att.Version >= spec.DataVersionGloas {
			payloadStatus := uint64(attData.Index)
			attPageData.PayloadStatus = &payloadStatus
		}

		if att.Version == spec.DataVersionIzar {
			attPageData.XMSSSignatures = make([]*models.SlotPageXMSSSignature, len(att.Signatures))
			for j := range att.Signatures {
				signature := &att.Signatures[j]
				attPageData.XMSSSignatures[j] = &models.SlotPageXMSSSignature{
					LeafIndex: signature.LeafIndex(),
					Prefix:    signature[4:12],
				}
			}
		}

		if att.Version >= spec.DataVersionElectra {
			// EIP-7549 attestation
			attPageData.CommitteeIndex = []uint64{}
			for _, committee := range att.CommitteeBits.BitIndices() {
				if uint64(committee) >= specs.MaxCommitteesPerSlot {
					continue
				}
				attPageData.CommitteeIndex = append(attPageData.CommitteeIndex, uint64(committee))
			}
		} else {
			attPageData.CommitteeIndex = []uint64{uint64(attData.Index)}
		}

		attPageData.Validators = []uint64{}
		attPageData.IncludedValidators = []uint64{}

		pageData.Attestations[i] = &attPageData
	}

	pageData.Deposits = make([]*models.SlotPageDeposit, pageData.DepositsCount)
	for i, deposit := range deposits {
		pageData.Deposits[i] = &models.SlotPageDeposit{
			PublicKey:             deposit.Data.PublicKey[:],
			Withdrawalcredentials: deposit.Data.WithdrawalCredentials,
			Amount:                uint64(deposit.Data.Amount),
			Signature:             deposit.Data.Signature[:],
		}
	}

	pageData.VoluntaryExits = make([]*models.SlotPageVoluntaryExit, pageData.VoluntaryExitsCount)
	for i, exit := range voluntaryExits {
		validatorIndex := uint64(exit.Message.ValidatorIndex)
		isBuilder := validatorIndex&services.BuilderIndexFlag != 0
		displayIndex := validatorIndex
		if isBuilder {
			displayIndex = validatorIndex &^ services.BuilderIndexFlag
		}
		pageData.VoluntaryExits[i] = &models.SlotPageVoluntaryExit{
			ValidatorIndex: displayIndex,
			ValidatorName:  services.GlobalBeaconService.GetValidatorNameAt(validatorIndex, blockData.Header.Message.Slot),
			IsBuilder:      isBuilder,
			Epoch:          uint64(exit.Message.Epoch),
			Signature:      exit.Signature[:],
		}
	}

	pageData.AttesterSlashings = make([]*models.SlotPageAttesterSlashing, pageData.AttesterSlashingsCount)
	for i, slashing := range attesterSlashings {
		if slashing == nil || slashing.Attestation1 == nil || slashing.Attestation2 == nil {
			continue
		}

		att1, att2 := slashing.Attestation1, slashing.Attestation2

		att1AttestingIndices := att1.AttestingIndices
		att2AttestingIndices := att2.AttestingIndices
		if att1AttestingIndices == nil || att2AttestingIndices == nil {
			continue
		}

		att1Signature := att1.Signature
		att2Signature := att2.Signature

		att1Data := att1.Data
		att2Data := att2.Data
		if att1Data == nil || att2Data == nil {
			continue
		}

		slashingData := &models.SlotPageAttesterSlashing{
			Attestation1Indices:         make([]uint64, len(att1AttestingIndices)),
			Attestation1Signature:       att1Signature[:],
			Attestation1Slot:            uint64(att1Data.Slot),
			Attestation1Index:           uint64(att1Data.Index),
			Attestation1BeaconBlockRoot: att1Data.BeaconBlockRoot[:],
			Attestation1SourceEpoch:     uint64(att1Data.Source.Epoch),
			Attestation1SourceRoot:      att1Data.Source.Root[:],
			Attestation1TargetEpoch:     uint64(att1Data.Target.Epoch),
			Attestation1TargetRoot:      att1Data.Target.Root[:],
			Attestation2Indices:         make([]uint64, len(att2AttestingIndices)),
			Attestation2Signature:       att2Signature[:],
			Attestation2Slot:            uint64(att2Data.Slot),
			Attestation2Index:           uint64(att2Data.Index),
			Attestation2BeaconBlockRoot: att2Data.BeaconBlockRoot[:],
			Attestation2SourceEpoch:     uint64(att2Data.Source.Epoch),
			Attestation2SourceRoot:      att2Data.Source.Root[:],
			Attestation2TargetEpoch:     uint64(att2Data.Target.Epoch),
			Attestation2TargetRoot:      att2Data.Target.Root[:],
			SlashedValidators:           make([]types.NamedValidator, 0),
		}
		pageData.AttesterSlashings[i] = slashingData
		for j := range att1AttestingIndices {
			slashingData.Attestation1Indices[j] = uint64(att1AttestingIndices[j])
		}
		for j := range att2AttestingIndices {
			slashingData.Attestation2Indices[j] = uint64(att2AttestingIndices[j])
		}
		for _, valIdx := range utils.FindMatchingIndices(att1AttestingIndices, att2AttestingIndices) {
			slashingData.SlashedValidators = append(slashingData.SlashedValidators, types.NamedValidator{
				Index: valIdx,
				Name:  services.GlobalBeaconService.GetValidatorNameAt(valIdx, blockData.Header.Message.Slot),
			})
		}
	}

	pageData.ProposerSlashings = make([]*models.SlotPageProposerSlashing, pageData.ProposerSlashingsCount)
	for i, slashing := range proposerSlashings {
		pageData.ProposerSlashings[i] = &models.SlotPageProposerSlashing{
			ProposerIndex:     uint64(slashing.SignedHeader1.Message.ProposerIndex),
			ProposerName:      services.GlobalBeaconService.GetValidatorNameAt(uint64(slashing.SignedHeader1.Message.ProposerIndex), blockData.Header.Message.Slot),
			Header1Slot:       uint64(slashing.SignedHeader1.Message.Slot),
			Header1ParentRoot: slashing.SignedHeader1.Message.ParentRoot[:],
			Header1StateRoot:  slashing.SignedHeader1.Message.StateRoot[:],
			Header1BodyRoot:   slashing.SignedHeader1.Message.BodyRoot[:],
			Header1Signature:  utils.SignatureBytes(slashing.SignedHeader1.Version, &slashing.SignedHeader1.Signature),
			Header2Slot:       uint64(slashing.SignedHeader2.Message.Slot),
			Header2ParentRoot: slashing.SignedHeader2.Message.ParentRoot[:],
			Header2StateRoot:  slashing.SignedHeader2.Message.StateRoot[:],
			Header2BodyRoot:   slashing.SignedHeader2.Message.BodyRoot[:],
			Header2Signature:  utils.SignatureBytes(slashing.SignedHeader2.Version, &slashing.SignedHeader2.Signature),
		}
	}

	if specs.AltairForkEpoch != nil && uint64(epoch) >= *specs.AltairForkEpoch && syncAggregate != nil {
		pageData.SyncAggregateBits = syncAggregate.SyncCommitteeBits
		pageData.SyncAggregateSignature = syncAggregate.SyncCommitteeSignature[:]
		var syncAssignments []uint64
		if epochStatsValues != nil {
			syncAssignmentsInt := make([]uint64, len(epochStatsValues.SyncCommitteeDuties))
			for j := 0; j < len(epochStatsValues.SyncCommitteeDuties); j++ {
				syncAssignmentsInt[j] = uint64(epochStatsValues.SyncCommitteeDuties[j])
			}
			syncAssignments = syncAssignmentsInt
		}
		if len(syncAssignments) == 0 {
			syncPeriod := uint64(epoch) / specs.EpochsPerSyncCommitteePeriod
			syncAssignments = db.GetSyncAssignmentsForPeriod(ctx, syncPeriod)
		}

		if len(syncAssignments) != 0 {
			pageData.SyncAggCommittee = make([]types.NamedValidator, len(syncAssignments))
			for idx, vidx := range syncAssignments {
				pageData.SyncAggCommittee[idx] = types.NamedValidator{
					Index: vidx,
					Name:  services.GlobalBeaconService.GetValidatorNameAt(vidx, blockData.Header.Message.Slot),
				}
			}
		} else {
			pageData.SyncAggCommittee = []types.NamedValidator{}
		}
		pageData.SyncAggParticipation = utils.SyncCommitteeParticipation(pageData.SyncAggregateBits, specs.SyncCommitteeSize)
	}

	if signedBid := body.SignedExecutionPayloadBid; signedBid != nil && signedBid.Message != nil {
		bid := signedBid.Message
		blobKzgCommitments := bid.BlobKZGCommitments
		commitments := make([][]byte, len(blobKzgCommitments))
		for i := range blobKzgCommitments {
			commitments[i] = blobKzgCommitments[i][:]
		}

		pageData.PayloadHeader = &models.SlotPagePayloadHeader{
			PayloadStatus:      uint16(0),
			ParentBlockHash:    bid.ParentBlockHash[:],
			ParentBlockRoot:    bid.ParentBlockRoot[:],
			BlockHash:          bid.BlockHash[:],
			GasLimit:           bid.GasLimit,
			BuilderIndex:       uint64(bid.BuilderIndex),
			BuilderName:        services.GlobalBeaconService.GetValidatorName(uint64(bid.BuilderIndex) | services.BuilderIndexFlag),
			BuilderURL:         services.GlobalBeaconService.GetBuilderURL(uint64(bid.BuilderIndex)),
			Slot:               uint64(bid.Slot),
			Value:              uint64(bid.Value),
			BlobKZGCommitments: commitments,
			Signature:          utils.SignatureBytes(signedBid.Version, &signedBid.Signature),
		}
	}

	// Source the execution payload either from the in-block payload (pre-EIP-7732)
	// or from the separately-delivered envelope (Gloas+). Both share the same
	// fork-specific fields exposed via the agnostic ExecutionPayload struct.
	var executionPayload *all.ExecutionPayload
	if blockData.Block.Version >= spec.DataVersionGloas {
		havePayload := blockData.Payload != nil && blockData.Payload.Message != nil
		if havePayload {
			executionPayload = blockData.Payload.Message.Payload
		}

		payloadIncluded := false
		hasCanonicalChild := false
		if !blockData.Orphaned {
			for _, child := range services.GlobalBeaconService.GetDbBlocksByParentRoot(ctx, blockData.Root) {
				if child.Status != dbtypes.Canonical {
					continue
				}
				hasCanonicalChild = true
				if pageData.PayloadHeader != nil && bytes.Equal(child.EthBlockParentHash, pageData.PayloadHeader.BlockHash) {
					payloadIncluded = true
				}
				break
			}
		}

		switch {
		case payloadIncluded:
			// A canonical successor builds on this payload.
			pageData.PayloadHeader.PayloadStatus = uint16(dbtypes.PayloadStatusCanonical)

			if !havePayload {
				// It existed and is part of the chain, we just don't have the envelope.
				pageData.PayloadDataUnavailable = true
			}
		case havePayload && !blockData.Orphaned && !hasCanonicalChild:
			// Chain tip: no canonical successor exists yet - treat the payload as
			// canonical (pending) instead of orphaned.
			pageData.PayloadHeader.PayloadStatus = uint16(dbtypes.PayloadStatusCanonical)
		case havePayload:
			// We hold the payload but a canonical successor builds on something else
			// (or the block itself is orphaned) -> orphaned.
			pageData.PayloadHeader.PayloadStatus = uint16(dbtypes.PayloadStatusOrphaned)
		default:
			// No payload and nothing builds on it -> missing (status stays 0).
		}
	} else {
		executionPayload = body.ExecutionPayload
	}

	// Gloas payload vote quorum for this slot: same-slot attester balance vs the per-slot quorum
	// base. Shown for every Gloas block; for builder-built blocks it also decides whether the
	// builder's (delayed) payment settles. Resolved after the payload status above so a
	// quorum-met-but-payload-not-included case can be explained. Base is recovered from weight/percent.
	if blockData.Block.Version >= spec.DataVersionGloas {
		beaconIndexer := services.GlobalBeaconService.GetBeaconIndexer()
		var dbSlot *dbtypes.Slot
		if cacheBlock := beaconIndexer.GetBlockByRoot(blockData.Root); cacheBlock != nil {
			dbSlot = cacheBlock.GetDbBlock(beaconIndexer, !blockData.Orphaned)
		} else {
			dbSlot = db.GetSlotByRoot(ctx, blockData.Root[:])
		}
		if dbSlot != nil {
			base := uint64(0)
			if dbSlot.BuilderPaymentPercent > 0 {
				base = uint64(float64(dbSlot.BuilderPaymentWeight) / float64(dbSlot.BuilderPaymentPercent) * 100)
			}
			// A bid at epoch N is settled at the N+1 epoch transition and swept out of the builder
			// in epoch N+2. Bid value / payload status only apply to builder-built blocks.
			settleEpoch := uint64(services.GlobalBeaconService.GetChainState().EpochOfSlot(blockData.Header.Message.Slot)) + 2
			bidValue := uint64(0)
			payloadNotIncluded := false
			if pageData.PayloadHeader != nil {
				bidValue = pageData.PayloadHeader.Value
				payloadNotIncluded = pageData.PayloadHeader.PayloadStatus != uint16(dbtypes.PayloadStatusCanonical)
			}
			pageData.BuilderPayment = &models.SlotPageBuilderPayment{
				Weight:             dbSlot.BuilderPaymentWeight,
				Base:               base,
				Percent:            float64(dbSlot.BuilderPaymentPercent),
				Quorum:             statetransition.BuilderPaymentQuorumPercent,
				MetQuorum:          float64(dbSlot.BuilderPaymentPercent) >= statetransition.BuilderPaymentQuorumPercent,
				PayloadNotIncluded: payloadNotIncluded,
				BidValue:           bidValue,
				WithdrawalEpoch:    settleEpoch,
			}
		}
	}

	if executionPayload != nil {
		pageData.ExecutionData = &models.SlotPageExecutionData{
			ParentHash:   executionPayload.ParentHash[:],
			FeeRecipient: executionPayload.FeeRecipient[:],
			StateRoot:    executionPayload.StateRoot[:],
			ReceiptsRoot: executionPayload.ReceiptsRoot[:],
			LogsBloom:    executionPayload.LogsBloom[:],
			Random:       executionPayload.PrevRandao[:],
			GasLimit:     executionPayload.GasLimit,
			GasUsed:      executionPayload.GasUsed,
			Timestamp:    executionPayload.Timestamp,
			Time:         time.Unix(int64(executionPayload.Timestamp), 0),
			ExtraData:    executionPayload.ExtraData,
			BlockHash:    executionPayload.BlockHash[:],
			BlockNumber:  executionPayload.BlockNumber,
		}

		// BaseFeePerGas: post-Deneb is *uint256.Int, Bellatrix/Capella store the
		// little-endian byte representation in BaseFeePerGasLE.
		if executionPayload.BaseFeePerGas != nil {
			pageData.ExecutionData.BaseFeePerGas = executionPayload.BaseFeePerGas.Uint64()
		} else {
			pageData.ExecutionData.BaseFeePerGas = utils.GetBaseFeeAsUint64(executionPayload.BaseFeePerGasLE)
		}

		if executionPayload.Version >= spec.DataVersionDeneb {
			excessBlobGas := executionPayload.ExcessBlobGas
			pageData.ExecutionData.ExcessBlobGas = &excessBlobGas
			blobGasUsed := executionPayload.BlobGasUsed
			pageData.ExecutionData.BlobGasUsed = &blobGasUsed
		}

		executionChainState := services.GlobalBeaconService.GetExecutionChainState()
		blobSchedule := executionChainState.GetBlobScheduleForTimestamp(time.Unix(int64(pageData.ExecutionData.Timestamp), 0))
		if blobSchedule != nil {
			blobGasLimit := blobSchedule.Max * 131072
			pageData.ExecutionData.BlobGasLimit = &blobGasLimit
			pageData.ExecutionData.BlobLimit = &blobSchedule.Max
		}

		if pageData.ExecutionData.ExcessBlobGas != nil && blobSchedule != nil {
			blobBaseFee := executionChainState.CalcBaseFeePerBlobGas(*pageData.ExecutionData.ExcessBlobGas, blobSchedule.BaseFeeUpdateFraction)
			blobBaseFeeUint64 := blobBaseFee.Uint64()
			pageData.ExecutionData.BlobBaseFee = &blobBaseFeeUint64

			// EIP-7918: Calculate adjusted blob base fee if reserve price mechanism is active
			eip7918BlobBaseFee := executionChainState.CalculateEIP7918BlobBaseFee(pageData.ExecutionData.BaseFeePerGas, blobBaseFeeUint64)
			if eip7918BlobBaseFee > blobBaseFeeUint64 {
				// Store the original blob base fee in BlobBaseFee
				// Store the EIP-7918 adjusted fee in BlobBaseFeeEIP7918
				pageData.ExecutionData.BlobBaseFeeEIP7918 = &eip7918BlobBaseFee
				pageData.ExecutionData.IsEIP7918Active = true
			}
		}

		if len(executionPayload.Transactions) > 0 {
			getSlotPageTransactions(ctx, pageData, executionPayload.Transactions, blockUid)
		}

		// EIP-7778: compute block gas delta = block.gasUsed - sum(receipt.gasUsed).
		// Pre-Amsterdam these were always equal; Amsterdam introduces a 2D gas model:
		//   block.gasUsed = max(sum_regular, sum_state)          [EIP-7778]
		//   receipt.gasUsed per tx = regular + state - refund    [EIP-8037, EIP-3529]
		// Only computed when EL indexing has enriched ALL tx receipts in this block.
		if len(pageData.Transactions) > 0 {
			var sumTxGas uint64
			elDataCount := 0
			for _, tx := range pageData.Transactions {
				if tx.HasElData {
					sumTxGas += tx.GasUsed
					elDataCount++
				}
			}
			if elDataCount == len(pageData.Transactions) {
				blockGas := executionPayload.GasUsed
				pageData.ExecutionData.SumTxGasUsed = &sumTxGas
				if blockGas > sumTxGas {
					delta := blockGas - sumTxGas
					pageData.ExecutionData.BlockGasDelta = &delta
					pageData.ExecutionData.BlockGasDeltaExcess = true
				} else if sumTxGas > blockGas {
					delta := sumTxGas - blockGas
					pageData.ExecutionData.BlockGasDelta = &delta
					pageData.ExecutionData.BlockGasDeltaExcess = false
				}
			}
		}

		// EIP-7928 Block Access List — the chainservice sources the bytes
		// either from the envelope (fresh from the node) or from blockdb
		// (preserved after the node pruned it). Only the summary is part of the
		// page; the entries are loaded lazily via /slot/{slotOrHash}/bal.
		if len(blockData.BlockAccessList) > 0 {
			accesses, err := utils.DecodeBlockAccessList(blockData.BlockAccessList)
			if err != nil {
				logrus.Errorf("error decoding block access list for slot %v: %v", blockData.Header.Message.Slot, err)
			} else {
				pageData.ExecutionData.BALSummary = computeBALSummary(accesses)
			}
		}

		// Receipt downloads need the block's execution data object. Whether it was
		// written is recorded in the block's el_blocks row (data_status), which is
		// reset when the object is cleaned up, so no object store lookup per page.
		if blockdb.GlobalBlockDb != nil && blockdb.GlobalBlockDb.SupportsExecData() {
			if elBlock, err := db.GetElBlock(ctx, blockUid); err == nil {
				pageData.ExecutionData.HasExecData = elBlock.DataStatus != 0
			}
		}
	}

	pageData.Sizes = getSlotPageBlockSizes(blockData, specs.MaxPayloadSize)

	if specs.DenebForkEpoch != nil && uint64(epoch) >= *specs.DenebForkEpoch {
		// Post-Gloas the blob commitments come from the bid, but the blobs themselves only
		// propagate alongside the payload - a missed-payload block carries no blobs.
		// Orphaned payloads were revealed, so their blobs are still shown.
		if blockData.Block.Version >= spec.DataVersionGloas &&
			(pageData.PayloadHeader == nil || pageData.PayloadHeader.PayloadStatus == uint16(dbtypes.PayloadStatusMissing)) {
			blobKzgCommitments = nil
		}

		pageData.BlobsCount = uint64(len(blobKzgCommitments))
		pageData.Blobs = make([]*models.SlotPageBlob, pageData.BlobsCount)
		for i := range blobKzgCommitments {
			blobData := &models.SlotPageBlob{
				Index:         uint64(i),
				KzgCommitment: blobKzgCommitments[i][:],
			}
			pageData.Blobs[i] = blobData
		}
	}

	if specs.ElectraForkEpoch != nil && uint64(epoch) >= *specs.ElectraForkEpoch {
		var requests *all.ExecutionRequests
		if blockData.Block.Version >= spec.DataVersionGloas {
			// In Gloas the execution requests carried by a payload are processed in the next
			// block (as parent_execution_requests), so they are displayed there — consistent
			// with the deposits table and the slot/epoch deposit counts. The withdrawal sweep
			// remains part of this block's own payload.
			requests = body.ParentExecutionRequests
			pageData.RequestsFromParentPayload = true
			if blockData.Payload != nil {
				executionWithdrawals = blockData.Payload.Message.Payload.Withdrawals
			}
		} else {
			requests = body.ExecutionRequests
		}

		if requests != nil {
			getSlotPageDepositRequests(pageData, requests, blockData.Header.Message.Slot)
			getSlotPageWithdrawalRequests(pageData, requests.Withdrawals, blockData.Header.Message.Slot)
			getSlotPageConsolidationRequests(pageData, requests.Consolidations, blockData.Header.Message.Slot)
			if requests.Version == spec.DataVersionIzar {
				getSlotPageIzarBuilderDeposits(ctx, pageData, requests)
			} else {
				getSlotPageBuilderDeposits(ctx, pageData, requests.BuilderDeposits)
			}
			getSlotPageBuilderExits(ctx, pageData, requests.BuilderExits)
			getSlotPageValidatorPQRegistrations(pageData, requests.ValidatorPQRegistrations, blockData.Header.Message.Slot)
			getSlotPageBuilderPQRegistrations(ctx, pageData, requests.BuilderPQRegistrations)
		}
	}

	if specs.CapellaForkEpoch != nil && uint64(epoch) >= *specs.CapellaForkEpoch {
		pageData.BLSChangesCount = uint64(len(blsToExecChanges))
		pageData.BLSChanges = make([]*models.SlotPageBLSChange, pageData.BLSChangesCount)
		for i, blschange := range blsToExecChanges {
			pageData.BLSChanges[i] = &models.SlotPageBLSChange{
				ValidatorIndex: uint64(blschange.Message.ValidatorIndex),
				ValidatorName:  services.GlobalBeaconService.GetValidatorNameAt(uint64(blschange.Message.ValidatorIndex), blockData.Header.Message.Slot),
				BlsPubkey:      []byte(blschange.Message.FromBLSPubkey[:]),
				Address:        []byte(blschange.Message.ToExecutionAddress[:]),
				Signature:      []byte(blschange.Signature[:]),
			}
		}

		pageData.WithdrawalsCount = uint64(len(executionWithdrawals))
		pageData.Withdrawals = make([]*models.SlotPageWithdrawal, pageData.WithdrawalsCount)

		// Try to get enriched withdrawal data (type + ref slot) from the chain service.
		// This works for both cached (unfinalized) and DB (finalized) blocks.
		var enrichedWithdrawals []*dbtypes.Withdrawal
		if cacheBlock := services.GlobalBeaconService.GetBeaconIndexer().GetBlockByRoot(blockData.Root); cacheBlock != nil {
			isCanonical := slices.Contains(services.GlobalBeaconService.GetCanonicalForkKeys(), cacheBlock.GetForkId())
			enrichedWithdrawals = cacheBlock.GetDbWithdrawals(services.GlobalBeaconService.GetBeaconIndexer(), isCanonical)
		}
		if len(enrichedWithdrawals) == 0 {
			dbWithdrawals, _ := db.GetWithdrawalsByBlockUid(ctx, blockUid)
			enrichedWithdrawals = dbWithdrawals
		}

		// Build a lookup map by block index for enrichment
		enrichedMap := make(map[int16]*dbtypes.Withdrawal, len(enrichedWithdrawals))
		for _, ew := range enrichedWithdrawals {
			enrichedMap[ew.BlockIdx] = ew
		}

		// Batch resolve ref slot block roots
		refBlockUids := make([]uint64, 0)
		refBlockUidSet := make(map[uint64]bool)
		for _, ew := range enrichedWithdrawals {
			if ew.RefSlot != nil && !refBlockUidSet[*ew.RefSlot] {
				refBlockUidSet[*ew.RefSlot] = true
				refBlockUids = append(refBlockUids, *ew.RefSlot)
			}
		}
		refBlockMap := make(map[uint64]*dbtypes.AssignedSlot, len(refBlockUids))
		if len(refBlockUids) > 0 {
			refFilter := &dbtypes.BlockFilter{
				BlockUids:    refBlockUids,
				WithOrphaned: 1,
			}
			refBlocks := services.GlobalBeaconService.GetDbBlocksByFilter(ctx, refFilter, 0, uint32(len(refBlockUids)), 0)
			for _, b := range refBlocks {
				if b.Block != nil {
					refBlockMap[b.Block.BlockUid] = b
				}
			}
		}

		for i, withdrawal := range executionWithdrawals {
			validatorIndex := uint64(withdrawal.ValidatorIndex)
			isBuilder := validatorIndex&services.BuilderIndexFlag != 0
			displayIndex := validatorIndex
			if isBuilder {
				displayIndex = validatorIndex &^ services.BuilderIndexFlag
			}
			wd := &models.SlotPageWithdrawal{
				Index:          uint64(withdrawal.Index),
				ValidatorIndex: displayIndex,
				ValidatorName:  services.GlobalBeaconService.GetValidatorName(validatorIndex),
				IsBuilder:      isBuilder,
				Address:        withdrawal.Address[:],
				Amount:         uint64(withdrawal.Amount),
			}

			// Enrich with type and ref slot from chain service data
			if blockData.Block.Version == spec.DataVersionIzar && isBuilder && displayIndex == uint64(statetransition.BuilderIndexDepositRefund) {
				wd.Type = dbtypes.WithdrawalTypeDepositRefund
			} else if enriched, ok := enrichedMap[int16(i)]; ok {
				wd.Type = enriched.Type
				if enriched.RefSlot != nil {
					wd.RefSlot = *enriched.RefSlot >> 16
					if refBlock, ok := refBlockMap[*enriched.RefSlot]; ok && refBlock.Block != nil {
						wd.RefSlotRoot = refBlock.Block.Root
					}
				}
			}

			pageData.Withdrawals[i] = wd
		}
	}

	// Load execution payload bids for ePBS (gloas+) blocks
	if blockData.Block.Version >= spec.DataVersionGloas {
		getSlotPageBids(ctx, pageData, blockData.Header.Message.Slot)
		getSlotPagePtcVotes(pageData, blockData, blockData.Header.Message.Slot)
	}

	return pageData
}

// Transaction type names for display
var slotTxTypeNames = map[uint8]string{
	0: "Legacy",
	1: "EIP-2930",
	2: "EIP-1559",
	3: "Blob",
	4: "EIP-7702",
	6: "Frame",
}

func getSlotPageTransactions(ctx context.Context, pageData *models.SlotPageBlockData, transactions []bellatrix.Transaction, blockUid uint64) {
	pageData.Transactions = make([]*models.SlotPageTransaction, 0)
	sigLookupBytes := []types.TxSignatureBytes{}
	sigLookupMap := map[types.TxSignatureBytes][]*models.SlotPageTransaction{}

	// Build a map of tx hash to tx data for EL enrichment
	txHashMap := make(map[string]*models.SlotPageTransaction, len(transactions))

	sysContracts := services.GlobalBeaconService.GetSystemContractAddresses()

	for idx, txBytes := range transactions {
		tx, err := txtypes.DecodeTx(txBytes)
		if err != nil {
			logrus.Warnf("error decoding transaction 0x%x.%v: %v\n", pageData.BlockRoot, idx, err)
			continue
		}

		txHash := tx.Hash()
		txBigFloat := new(big.Float).SetInt(tx.Value())
		txBigFloat.Quo(txBigFloat, new(big.Float).SetInt(utils.ETH))
		txValue, _ := txBigFloat.Float64()

		txType := uint8(tx.Type())
		typeName := slotTxTypeNames[txType]
		if typeName == "" {
			typeName = fmt.Sprintf("Type %d", txType)
		}

		txData := &models.SlotPageTransaction{
			Index:    uint64(idx),
			Hash:     txHash[:],
			Value:    txValue,
			Data:     tx.Data(),
			Type:     uint64(txType),
			TypeName: typeName,
			GasLimit: tx.Gas(),
		}
		txData.DataLen = uint64(len(txData.Data))

		txFrom, err := tx.From(tx.ChainId())
		if err != nil {
			logrus.Warnf("error decoding transaction sender 0x%x.%v: %v\n", pageData.BlockRoot, idx, err)
		} else {
			txData.From = txFrom.Bytes()
		}

		// A frame transaction addresses each of its frames separately. What To() reports
		// for one is the first SENDER frame's target, which is neither the transaction's
		// recipient nor, when it is absent, a contract creation.
		txTo := tx.To()

		if frameTx, ok := tx.Inner().(*txtypes.FrameTx); ok {
			txData.IsMultiTarget = true
			txData.FrameCount = uint64(len(frameTx.Frames))
			txTo = nil
		} else if txTo != nil {
			txData.To = txTo.Bytes()
		}

		pageData.Transactions = append(pageData.Transactions, txData)
		txHashMap[string(txHash[:])] = txData

		// check call fn signature
		isCreate := txTo == nil && !txData.IsMultiTarget
		if txData.DataLen >= 4 {
			// Skip fn signature lookup for deployments, precompiles, and system contracts
			if skip, altName := utils.ShouldSkipSignatureLookup(txData.To, isCreate, sysContracts); skip {
				txData.FuncSigStatus = 10
				txData.FuncName = altName
			} else {
				sigBytes := types.TxSignatureBytes(txData.Data[0:4])
				if sigLookupMap[sigBytes] == nil {
					sigLookupMap[sigBytes] = []*models.SlotPageTransaction{
						txData,
					}
					sigLookupBytes = append(sigLookupBytes, sigBytes)
				} else {
					sigLookupMap[sigBytes] = append(sigLookupMap[sigBytes], txData)
				}
			}
		} else {
			txData.FuncSigStatus = 10
			txData.FuncName = "transfer"
		}
	}
	pageData.TransactionsCount = uint64(len(transactions))

	if len(sigLookupBytes) > 0 {
		sigLookups := services.GlobalTxSignaturesService.LookupSignatures(ctx, sigLookupBytes)
		for _, sigLookup := range sigLookups {
			for _, txData := range sigLookupMap[sigLookup.Bytes] {
				txData.FuncSigStatus = uint64(sigLookup.Status)
				txData.FuncBytes = fmt.Sprintf("0x%x", sigLookup.Bytes[:])
				if sigLookup.Status == types.TxSigStatusFound {
					txData.FuncSig = sigLookup.Signature
					txData.FuncName = sigLookup.Name
				} else {
					txData.FuncName = "call?"
				}
			}
		}
	}

	// Enrich with EL data if execution indexer is enabled
	if utils.Config.ExecutionIndexer.Enabled && len(pageData.Transactions) > 0 {
		elTxs, err := db.GetElTransactionsByBlockUid(ctx, blockUid)
		if err == nil && len(elTxs) > 0 {
			revertIDMap := map[uint32][]*models.SlotPageTransaction{}
			for _, elTx := range elTxs {
				txData := txHashMap[string(elTx.TxHash)]
				if txData == nil {
					continue
				}

				txData.HasElData = true
				pageData.TransactionsIndexed = true
				txData.Reverted = elTx.RevertID > 0
				if elTx.RevertID > 0 {
					revertIDMap[elTx.RevertID] = append(revertIDMap[elTx.RevertID], txData)
				}
				txData.GasUsed = elTx.GasUsed
				txData.EffGasPrice = elTx.EffGasPrice

				// Calculate tx fee in ETH: gas_used * eff_gas_price (Gwei) / 1e9
				if elTx.GasUsed > 0 && elTx.EffGasPrice > 0 {
					txData.TxFee = float64(elTx.GasUsed) * elTx.EffGasPrice / 1e9
				}
			}

			if len(revertIDMap) > 0 {
				ids := make([]uint32, 0, len(revertIDMap))
				for id := range revertIDMap {
					ids = append(ids, id)
				}
				if reasons, rerr := db.GetElRevertReasonsByIDs(ctx, ids); rerr == nil {
					for id, reason := range reasons {
						for _, txData := range revertIDMap[id] {
							txData.RevertReason = reason
						}
					}
				}
			}
		}
	}
}

func getSlotPageDepositRequests(pageData *models.SlotPageBlockData, requests *all.ExecutionRequests, slot phase0.Slot) {
	pageData.DepositRequests = make([]*models.SlotPageDepositRequest, 0)

	for _, depositRequest := range requests.Deposits {
		receiptData := &models.SlotPageDepositRequest{
			PublicKey:       depositRequest.Pubkey[:],
			WithdrawalCreds: depositRequest.WithdrawalCredentials[:],
			Amount:          uint64(depositRequest.Amount),
			Signature:       depositRequest.Signature[:],
			Index:           depositRequest.Index,
		}

		receiptData.IsLegacyDeposit = requests.Version == spec.DataVersionIzar
		if validatorIdx, found := services.GlobalBeaconService.GetValidatorIndexByDepositPubkey(types.PubKey(depositRequest.Pubkey), depositRequest.WithdrawalCredentials); !receiptData.IsLegacyDeposit && found {
			receiptData.Exists = true
			rawIndex := uint64(validatorIdx)
			if rawIndex&services.BuilderIndexFlag != 0 {
				receiptData.IsBuilder = true
				receiptData.ValidatorIndex = rawIndex &^ services.BuilderIndexFlag
			} else {
				receiptData.ValidatorIndex = rawIndex
			}
			receiptData.ValidatorName = services.GlobalBeaconService.GetValidatorNameAt(rawIndex, slot)
		}

		pageData.DepositRequests = append(pageData.DepositRequests, receiptData)
	}

	for _, deposit := range requests.ValidatorDeposits {
		pubkey := deposit.PublicKey.DepositPubKey()
		data := &models.SlotPageDepositRequest{
			IsIzarDeposit: true, PublicKey: pubkey[:], ExecutionAddress: deposit.ExecutionAddress[:], VRFRoot: deposit.VRFRoot[:],
			Amount: uint64(deposit.Amount), MaxEffectiveBalance: uint64(deposit.MaxEffectiveBalance),
		}
		if index, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(pubkey)); found {
			data.Exists = true
			data.ValidatorIndex = uint64(index)
			data.ValidatorName = services.GlobalBeaconService.GetValidatorNameAt(uint64(index), slot)
		}
		pageData.DepositRequests = append(pageData.DepositRequests, data)
	}
	pageData.DepositRequestsCount = uint64(len(pageData.DepositRequests))
}

func getSlotPageWithdrawalRequests(pageData *models.SlotPageBlockData, withdrawalRequests []*electra.WithdrawalRequest, slot phase0.Slot) {
	pageData.WithdrawalRequests = make([]*models.SlotPageWithdrawalRequest, 0)

	for _, withdrawalRequest := range withdrawalRequests {
		requestData := &models.SlotPageWithdrawalRequest{
			Address:   withdrawalRequest.SourceAddress[:],
			PublicKey: withdrawalRequest.ValidatorPubkey[:],
			Amount:    uint64(withdrawalRequest.Amount),
		}

		if validatorIdx, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(withdrawalRequest.ValidatorPubkey)); found {
			requestData.Exists = true
			fullIndex := uint64(validatorIdx)
			if fullIndex&services.BuilderIndexFlag != 0 {
				requestData.IsBuilder = true
				requestData.ValidatorIndex = fullIndex &^ services.BuilderIndexFlag
			} else {
				requestData.ValidatorIndex = fullIndex
			}
			requestData.ValidatorName = services.GlobalBeaconService.GetValidatorNameAt(fullIndex, slot)
		}

		pageData.WithdrawalRequests = append(pageData.WithdrawalRequests, requestData)
	}

	pageData.WithdrawalRequestsCount = uint64(len(pageData.WithdrawalRequests))
}

func getSlotPageConsolidationRequests(pageData *models.SlotPageBlockData, consolidationRequests []*electra.ConsolidationRequest, slot phase0.Slot) {
	pageData.ConsolidationRequests = make([]*models.SlotPageConsolidationRequest, 0)

	for _, consolidationRequest := range consolidationRequests {
		requestData := &models.SlotPageConsolidationRequest{
			Address:      consolidationRequest.SourceAddress[:],
			SourcePubkey: consolidationRequest.SourcePubkey[:],
			TargetPubkey: consolidationRequest.TargetPubkey[:],
		}

		if sourceValidatorIdx, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(consolidationRequest.SourcePubkey)); found {
			requestData.SourceFound = true
			fullIndex := uint64(sourceValidatorIdx)
			if fullIndex&services.BuilderIndexFlag != 0 {
				requestData.SourceIsBuilder = true
				requestData.SourceIndex = fullIndex &^ services.BuilderIndexFlag
			} else {
				requestData.SourceIndex = fullIndex
			}
			requestData.SourceName = services.GlobalBeaconService.GetValidatorNameAt(fullIndex, slot)
		}

		if targetValidatorIdx, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(consolidationRequest.TargetPubkey)); found {
			requestData.TargetFound = true
			fullIndex := uint64(targetValidatorIdx)
			if fullIndex&services.BuilderIndexFlag != 0 {
				requestData.TargetIsBuilder = true
				requestData.TargetIndex = fullIndex &^ services.BuilderIndexFlag
			} else {
				requestData.TargetIndex = fullIndex
			}
			requestData.TargetName = services.GlobalBeaconService.GetValidatorNameAt(fullIndex, slot)
		}

		pageData.ConsolidationRequests = append(pageData.ConsolidationRequests, requestData)
	}

	pageData.ConsolidationRequestsCount = uint64(len(pageData.ConsolidationRequests))
}

func getSlotPageBuilderDeposits(ctx context.Context, pageData *models.SlotPageBlockData, builderDeposits []*gloas.BuilderDepositRequest) {
	pageData.BuilderDepositRequests = make([]*models.SlotPageBuilderDepositRequest, 0, len(builderDeposits))

	// resolve pubkeys -> builder indexes first, then batch-load the builders for those indexes to
	// tell whether each pubkey still owns its (reusable) index or was superseded.
	resolvedIdx := make([]gloas.BuilderIndex, len(builderDeposits))
	resolvedOk := make([]bool, len(builderDeposits))
	indexes := make([]gloas.BuilderIndex, 0, len(builderDeposits))
	for i, builderDeposit := range builderDeposits {
		if builderIdx, found := services.GlobalBeaconService.GetBuilderIndexByDepositPubkey(types.PubKey(builderDeposit.Pubkey), builderDeposit.WithdrawalCredentials); found {
			resolvedIdx[i] = builderIdx
			resolvedOk[i] = true
			indexes = append(indexes, builderIdx)
		}
	}
	builders := services.GlobalBeaconService.GetActiveBuildersByIndexes(ctx, indexes)

	for i, builderDeposit := range builderDeposits {
		requestData := &models.SlotPageBuilderDepositRequest{
			PublicKey:       builderDeposit.Pubkey[:],
			WithdrawalCreds: builderDeposit.WithdrawalCredentials,
			Amount:          uint64(builderDeposit.Amount),
			Signature:       builderDeposit.Signature[:],
		}

		if resolvedOk[i] {
			if b := builders[resolvedIdx[i]]; b != nil && slices.Contains(services.GlobalBeaconService.GetBeaconIndexer().DepositPubkeys(types.PubKey(builderDeposit.Pubkey), builderDeposit.WithdrawalCredentials), types.BuilderKey(b)) {
				requestData.HasBuilderIndex = true
				requestData.BuilderIndex = uint64(resolvedIdx[i])
			} else {
				requestData.IsInactiveBuilder = true
			}
		}

		pageData.BuilderDepositRequests = append(pageData.BuilderDepositRequests, requestData)
	}

	pageData.BuilderDepositRequestsCount = uint64(len(pageData.BuilderDepositRequests))
}

func getSlotPageIzarBuilderDeposits(ctx context.Context, pageData *models.SlotPageBlockData, requests *all.ExecutionRequests) {
	deposits := make([]*models.SlotPageBuilderDepositRequest, 0, len(requests.LegacyBuilderDeposits)+len(requests.IzarBuilderDeposits))
	for _, deposit := range requests.LegacyBuilderDeposits {
		deposits = append(deposits, &models.SlotPageBuilderDepositRequest{
			PublicKey: deposit.Pubkey[:], WithdrawalCreds: deposit.WithdrawalCredentials,
			Amount: uint64(deposit.Amount), Signature: deposit.Signature[:], IsLegacyDeposit: true,
		})
	}
	indexes := make([]gloas.BuilderIndex, 0, len(requests.IzarBuilderDeposits))
	for _, deposit := range requests.IzarBuilderDeposits {
		pubkey := deposit.PublicKey.DepositPubKey()
		data := &models.SlotPageBuilderDepositRequest{
			IsIzarDeposit: true, PublicKey: pubkey[:], ExecutionAddress: deposit.ExecutionAddress[:], Amount: uint64(deposit.Amount),
		}
		if index, found := services.GlobalBeaconService.GetBuilderIndexByPubkey(types.PubKey(pubkey)); found {
			data.HasBuilderIndex = true
			data.BuilderIndex = uint64(index)
			indexes = append(indexes, index)
		}
		deposits = append(deposits, data)
	}
	builders := services.GlobalBeaconService.GetActiveBuildersByIndexes(ctx, indexes)
	for _, data := range deposits[len(requests.LegacyBuilderDeposits):] {
		if data.HasBuilderIndex {
			builder := builders[gloas.BuilderIndex(data.BuilderIndex)]
			if builder == nil || types.BuilderKey(builder) != types.PubKey(data.PublicKey) {
				data.HasBuilderIndex = false
				data.IsInactiveBuilder = true
			}
		}
	}
	pageData.BuilderDepositRequests = deposits
	pageData.BuilderDepositRequestsCount = uint64(len(deposits))
}

func getSlotPageBuilderExits(ctx context.Context, pageData *models.SlotPageBlockData, builderExits []*gloas.BuilderExitRequest) {
	pageData.BuilderExitRequests = make([]*models.SlotPageBuilderExitRequest, 0, len(builderExits))

	resolvedIdx := make([]gloas.BuilderIndex, len(builderExits))
	resolvedOk := make([]bool, len(builderExits))
	indexes := make([]gloas.BuilderIndex, 0, len(builderExits))

	for i, builderExit := range builderExits {
		if builderIdx, found := services.GlobalBeaconService.GetBuilderIndexByPubkey(types.PubKey(builderExit.Pubkey)); found {
			resolvedIdx[i] = builderIdx
			resolvedOk[i] = true
			indexes = append(indexes, builderIdx)
		}
	}
	builders := services.GlobalBeaconService.GetActiveBuildersByIndexes(ctx, indexes)

	for i, builderExit := range builderExits {
		requestData := &models.SlotPageBuilderExitRequest{
			SourceAddress: builderExit.SourceAddress[:],
			PublicKey:     builderExit.Pubkey[:],
		}

		if resolvedOk[i] {
			if b := builders[resolvedIdx[i]]; b != nil && types.BuilderKey(b) == types.PubKey(builderExit.Pubkey) {
				requestData.HasBuilderIndex = true
				requestData.BuilderIndex = uint64(resolvedIdx[i])
			} else {
				requestData.IsInactiveBuilder = true
			}
		}

		pageData.BuilderExitRequests = append(pageData.BuilderExitRequests, requestData)
	}

	pageData.BuilderExitRequestsCount = uint64(len(pageData.BuilderExitRequests))
}

func getSlotPageValidatorPQRegistrations(pageData *models.SlotPageBlockData, registrations []*heze.ValidatorPQRegistrationRequest, slot phase0.Slot) {
	pageData.ValidatorPQRegistrationRequests = make([]*models.SlotPageValidatorPQRegistrationRequest, 0, len(registrations))

	for _, reg := range registrations {
		if reg == nil {
			continue
		}

		requestData := &models.SlotPageValidatorPQRegistrationRequest{
			SourceAddress:  reg.SourceAddress[:],
			PublicKey:      reg.ValidatorPubkey[:],
			PQData:         reg.PQData[:],
			SweepThreshold: uint64(reg.SweepThreshold),
		}

		// a request whose first 32 PQ data bytes are zero consolidates into the validator
		// named by the remaining 48 bytes
		if [32]byte(reg.PQData[:32]) == [32]byte{} {
			requestData.IsConsolidation = true
			requestData.TargetPublicKey = reg.PQData[32:]

			if targetIdx, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(reg.PQData[32:])); found && uint64(targetIdx)&services.BuilderIndexFlag == 0 {
				requestData.TargetExists = true
				requestData.TargetIndex = uint64(targetIdx)
				requestData.TargetName = services.GlobalBeaconService.GetValidatorNameAt(uint64(targetIdx), slot)
			}
		}

		if validatorIdx, found := services.GlobalBeaconService.GetValidatorIndexByPubkey(types.PubKey(reg.ValidatorPubkey)); found {
			fullIndex := uint64(validatorIdx)
			if fullIndex&services.BuilderIndexFlag == 0 {
				requestData.Exists = true
				requestData.ValidatorIndex = fullIndex
				requestData.ValidatorName = services.GlobalBeaconService.GetValidatorNameAt(fullIndex, slot)
			}
		}

		pageData.ValidatorPQRegistrationRequests = append(pageData.ValidatorPQRegistrationRequests, requestData)
	}

	pageData.ValidatorPQRegistrationRequestsCount = uint64(len(pageData.ValidatorPQRegistrationRequests))
}

func getSlotPageBuilderPQRegistrations(ctx context.Context, pageData *models.SlotPageBlockData, registrations []*heze.BuilderPQRegistrationRequest) {
	pageData.BuilderPQRegistrationRequests = make([]*models.SlotPageBuilderPQRegistrationRequest, 0, len(registrations))

	resolvedIdx := make([]gloas.BuilderIndex, len(registrations))
	resolvedOk := make([]bool, len(registrations))
	indexes := make([]gloas.BuilderIndex, 0, len(registrations))
	for i, reg := range registrations {
		if reg == nil {
			continue
		}
		if builderIdx, found := services.GlobalBeaconService.GetBuilderIndexByPubkey(types.PubKey(reg.BuilderPubkey)); found {
			resolvedIdx[i] = builderIdx
			resolvedOk[i] = true
			indexes = append(indexes, builderIdx)
		}
	}
	builders := services.GlobalBeaconService.GetActiveBuildersByIndexes(ctx, indexes)

	for i, reg := range registrations {
		if reg == nil {
			continue
		}

		requestData := &models.SlotPageBuilderPQRegistrationRequest{
			SourceAddress: reg.SourceAddress[:],
			PublicKey:     reg.BuilderPubkey[:],
			PQData:        reg.PQData[:],
		}

		if resolvedOk[i] {
			if b := builders[resolvedIdx[i]]; b != nil && bytes.Equal(b.PublicKey[:], reg.BuilderPubkey[:]) {
				requestData.HasBuilderIndex = true
				requestData.BuilderIndex = uint64(resolvedIdx[i])
				requestData.BuilderName = services.GlobalBeaconService.GetBuilderName(uint64(resolvedIdx[i]))
			} else {
				requestData.IsInactiveBuilder = true
			}
		}

		pageData.BuilderPQRegistrationRequests = append(pageData.BuilderPQRegistrationRequests, requestData)
	}

	pageData.BuilderPQRegistrationRequestsCount = uint64(len(pageData.BuilderPQRegistrationRequests))
}

func getSlotPageBids(ctx context.Context, pageData *models.SlotPageBlockData, blockSlot phase0.Slot) {
	bids := services.GlobalBeaconService.GetSlotBidsClassified(ctx, blockSlot, phase0.Root(pageData.ParentRoot))

	pageData.Bids = make([]*models.SlotPageBid, 0, len(bids))

	// The winner is the exact bid committed in the block (payload header): several builders
	// may bid the same block hash, so the builder index and parent tuple must match too.
	winningBid := pageData.PayloadHeader
	isWinningBid := func(bid *services.ClassifiedBlockBid) bool {
		if winningBid == nil {
			return false
		}
		return uint64(bid.BuilderIndex) == winningBid.BuilderIndex &&
			bytes.Equal(bid.BlockHash, winningBid.BlockHash) &&
			bytes.Equal(bid.ParentRoot, winningBid.ParentBlockRoot) &&
			bytes.Equal(bid.ParentHash, winningBid.ParentBlockHash)
	}

	for _, bid := range bids {
		bidData := &models.SlotPageBid{
			ParentRoot:   bid.ParentRoot,
			ParentHash:   bid.ParentHash,
			BlockHash:    bid.BlockHash,
			FeeRecipient: bid.FeeRecipient,
			GasLimit:     bid.GasLimit,
			BuilderIndex: uint64(bid.BuilderIndex),
			BuilderName:  services.GlobalBeaconService.GetValidatorName(uint64(bid.BuilderIndex) | services.BuilderIndexFlag),
			BuilderURL:   services.GlobalBeaconService.GetBuilderURL(uint64(bid.BuilderIndex)),
			IsSelfBuilt:  bid.BuilderIndex < 0,
			Slot:         bid.Slot,
			Value:        bid.Value,
			ElPayment:    bid.ElPayment,
			TotalValue:   bid.Value + bid.ElPayment,
			IsWinning:    isWinningBid(bid),

			ElPaymentUnknown: bid.ElPaymentUnknown,
			ParentSlot:       bid.ParentSlot,
			ParentKnown:      bid.ParentKnown,
			IsParentBid:      bid.ParentClass == services.BidParentClassParent,
			SeenCount:        bid.SeenCount,
			SeenTotal:        bid.SeenTotal,
		}
		bidData.ClassLabel, bidData.ClassColor, bidData.ClassTitle = describeBidClass(bid)
		bidData.SeenColor = seenBadgeColor(bid.SeenCount, bid.SeenTotal)
		if !bidData.IsSelfBuilt {
			pageData.HasGossipBids = true
		}

		pageData.Bids = append(pageData.Bids, bidData)
	}

	// Bids for the block's actual parent root first, then bids targeting other parents
	// (reorg/fork bids); within each group sorted by total value (value + el_payment) descending.
	sort.SliceStable(pageData.Bids, func(i, j int) bool {
		if pageData.Bids[i].IsParentBid != pageData.Bids[j].IsParentBid {
			return pageData.Bids[i].IsParentBid
		}
		return pageData.Bids[i].TotalValue > pageData.Bids[j].TotalValue
	})

	pageData.BidsCount = uint64(len(pageData.Bids))
}

// seenBadgeColor derives the badge color for a bid's gossip visibility:
// green = all connected clients saw it, yellow = majority, red = minority.
func seenBadgeColor(seenCount, seenTotal uint32) string {
	switch {
	case seenTotal == 0:
		return "secondary"
	case seenCount >= seenTotal:
		return "success"
	case seenCount*2 >= seenTotal:
		return "warning"
	default:
		return "danger"
	}
}

// describeBidClass derives the display label, badge color and tooltip for a classified bid.
func describeBidClass(bid *services.ClassifiedBlockBid) (label, color, title string) {
	fullness := "empty"
	if bid.ParentFull {
		fullness = "full"
	}

	switch bid.ParentClass {
	case services.BidParentClassParent:
		label = fmt.Sprintf("parent (%s)", fullness)
		if bid.ParentFull {
			color = "success"
			title = fmt.Sprintf("Builds on the block's actual parent (slot %v) and its payload", bid.ParentSlot)
		} else {
			color = "warning"
			title = fmt.Sprintf("Builds on the block's actual parent (slot %v), treating its payload as withheld", bid.ParentSlot)
		}
	case services.BidParentClassReorg:
		if bid.ReorgDepth == 1 {
			label = fmt.Sprintf("grandparent (%s)", fullness)
		} else {
			label = fmt.Sprintf("reorg -%v (%s)", bid.ReorgDepth+1, fullness)
		}
		if bid.ParentFull {
			color = "purple"
		} else {
			color = "secondary"
		}
		title = fmt.Sprintf("Reorg bid: builds on the ancestor at slot %v, orphaning %v block(s)", bid.ParentSlot, bid.ReorgDepth)
	case services.BidParentClassOrphaned:
		label = fmt.Sprintf("orphaned fork (%s)", fullness)
		color = "dark"
		title = fmt.Sprintf("Builds on a block at slot %v that is not part of this block's chain", bid.ParentSlot)
	default:
		label = "unknown parent"
		color = "danger"
		title = "The bid's parent block root does not match any known block in the preceding slots"
	}

	if !bid.ParentFull && bid.ParentClass != services.BidParentClassUnknown {
		if bid.ElParentKnown {
			title += fmt.Sprintf("; EL head: payload of slot %v", bid.ElParentSlot)
			if bid.ElParentUnrevealed {
				title += " (never revealed - invalid parent hash)"
			}
		} else {
			title += "; EL head: unknown payload"
		}
	}

	return label, color, title
}

// getSlotPagePtcVotes extracts PTC (Payload Timeliness Committee) votes from a Gloas block.
// PTC votes are included in blocks as payload attestations for the PREVIOUS slot.
func getSlotPagePtcVotes(pageData *models.SlotPageBlockData, blockData *services.CombinedBlockResponse, blockSlot phase0.Slot) {
	// Only Gloas+ blocks have payload attestations
	if blockData.Block.Version < spec.DataVersionGloas {
		return
	}

	if blockData.Block.Message == nil || blockData.Block.Message.Body == nil {
		return
	}

	payloadAttestations := blockData.Block.Message.Body.PayloadAttestations
	if len(payloadAttestations) == 0 {
		return
	}

	chainState := services.GlobalBeaconService.GetChainState()
	specs := chainState.GetSpecs()

	// PTC votes are for the previous slot. ptcDuties (resolved by the caller via
	// the chain service) holds the PTC members for votedSlot.
	votedSlot := blockSlot - 1

	// PTC_SIZE is a spec constant (512). The Bitvector is always PTC_SIZE bits.
	// On small validator sets, validators appear multiple times in PTC duties
	// via weighted selection, but voting is tracked by bit position.
	ptcSize := specs.PtcSizeAt(chainState.EpochOfSlot(votedSlot))

	// Build PTC votes structure
	ptcVotes := &models.SlotPagePtcVotes{
		VotedSlot:    uint64(votedSlot),
		TotalPtcSize: ptcSize,
		Aggregates:   make([]*models.SlotPagePtcAggregate, 0, len(payloadAttestations)),
	}

	// Track voted bit positions across all aggregates
	votedPositions := make(map[uint64]bool, ptcSize)
	totalVotes := uint64(0)

	for _, pa := range payloadAttestations {
		if pa == nil || pa.Data == nil {
			continue
		}

		// Set voted block root from first attestation
		if ptcVotes.VotedBlockRoot == nil {
			ptcVotes.VotedBlockRoot = pa.Data.BeaconBlockRoot[:]
		}

		aggregate := &models.SlotPagePtcAggregate{
			PayloadPresent:    pa.Data.PayloadPresent,
			BlobDataAvailable: pa.Data.BlobDataAvailable,
			AggregationBits:   pa.AggregationBits,
			Signature:         pa.Signature[:],
			Validators:        []types.NamedValidator{},
		}

		// Vote count comes from the raw aggregation bits; the member list is
		// loaded on demand via /slot/{votedSlot}/duties?ptc=1.
		bitCount := min(uint64(len(pa.AggregationBits))*8, ptcSize)
		bitVoteCount := uint64(0)
		for i := uint64(0); i < bitCount; i++ {
			if (pa.AggregationBits[i/8]>>(i%8))&1 != 1 {
				continue
			}
			votedPositions[i] = true
			bitVoteCount++
		}

		aggregate.VoteCount = bitVoteCount
		totalVotes += aggregate.VoteCount

		ptcVotes.Aggregates = append(ptcVotes.Aggregates, aggregate)
	}

	// Participation is seat-based: voted positions over the full PTC size. On
	// small validator sets the same validator holds multiple seats, so the seat
	// count (not the unique-validator count) is the correct denominator and keeps
	// the percentage within 0-100%.
	if ptcSize > 0 {
		totalVoted := uint64(len(votedPositions))
		ptcVotes.NonVoterCount = ptcSize - totalVoted
		ptcVotes.Participation = float64(totalVoted) / float64(ptcSize)
		ptcVotes.NonVoterPercent = float64(ptcVotes.NonVoterCount) / float64(ptcSize) * 100

		for _, agg := range ptcVotes.Aggregates {
			agg.VotePercent = float64(agg.VoteCount) / float64(ptcSize) * 100
		}
	}

	pageData.PtcVotes = ptcVotes
	pageData.PtcVotesCount = totalVotes
}

// handleSlotParseAccessList accepts RLP-encoded BAL bytes and returns the
// decoded, UI-ready representation as JSON. Used by the BAL inspector UI
// to preview arbitrary access lists pasted by the user.
func handleSlotParseAccessList(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		return fmt.Errorf("method not allowed")
	}

	rlpHex := r.PostFormValue("rlp")
	if rlpHex == "" {
		return fmt.Errorf("missing rlp parameter")
	}

	rlpHex = strings.TrimPrefix(rlpHex, "0x")

	rlpBytes, err := hex.DecodeString(rlpHex)
	if err != nil {
		return fmt.Errorf("invalid hex: %v", err)
	}

	accesses, err := utils.DecodeBlockAccessList(rlpBytes)
	if err != nil {
		return fmt.Errorf("invalid access list RLP: %v", err)
	}

	return json.NewEncoder(w).Encode(convertBALToModel(accesses))
}

// convertBALToModel converts decoded EIP-7928 BAL entries to the UI model.
func convertBALToModel(accesses []utils.BALAccountAccess) []*models.SlotPageBlockAccessListEntry {
	result := make([]*models.SlotPageBlockAccessListEntry, len(accesses))
	for i, entry := range accesses {
		balEntry := &models.SlotPageBlockAccessListEntry{
			Address: entry.Address[:],
		}

		if len(entry.StorageWrites) > 0 {
			balEntry.StorageChanges = make([]*models.SlotPageBlockBALStorageChange, len(entry.StorageWrites))
			for j, storageChange := range entry.StorageWrites {
				changes := make([]*models.SlotPageBlockBALStorageSlotChange, len(storageChange.Accesses))
				for k, write := range storageChange.Accesses {
					changes[k] = &models.SlotPageBlockBALStorageSlotChange{
						BlockAccessIndex: write.TxIdx,
						Value:            write.ValueAfter,
					}
				}
				balEntry.StorageChanges[j] = &models.SlotPageBlockBALStorageChange{
					Slot:    storageChange.Slot,
					Changes: changes,
				}
			}
		}

		if len(entry.StorageReads) > 0 {
			balEntry.StorageReads = make([][]byte, len(entry.StorageReads))
			copy(balEntry.StorageReads, entry.StorageReads)
		}

		if len(entry.BalanceChanges) > 0 {
			balEntry.BalanceChanges = make([]*models.SlotPageBlockBALBalanceChange, len(entry.BalanceChanges))
			for j, balanceChange := range entry.BalanceChanges {
				balEntry.BalanceChanges[j] = &models.SlotPageBlockBALBalanceChange{
					BlockAccessIndex: balanceChange.TxIdx,
					Balance:          balanceChange.Balance,
				}
			}
		}

		if len(entry.NonceChanges) > 0 {
			balEntry.NonceChanges = make([]*models.SlotPageBlockBALNonceChange, len(entry.NonceChanges))
			for j, nonceChange := range entry.NonceChanges {
				balEntry.NonceChanges[j] = &models.SlotPageBlockBALNonceChange{
					BlockAccessIndex: nonceChange.TxIdx,
					Nonce:            nonceChange.Nonce,
				}
			}
		}

		if len(entry.CodeChanges) > 0 {
			balEntry.CodeChanges = make([]*models.SlotPageBlockBALCodeChange, len(entry.CodeChanges))
			for j, codeChange := range entry.CodeChanges {
				balEntry.CodeChanges[j] = &models.SlotPageBlockBALCodeChange{
					BlockAccessIndex: codeChange.TxIndex,
					Code:             codeChange.Code,
				}
			}
		}

		result[i] = balEntry
	}

	return result
}

// computeBALSummary aggregates block-level BAL statistics for EIP-8038 visibility.
func computeBALSummary(accesses []utils.BALAccountAccess) *models.SlotPageBALSummary {
	if len(accesses) == 0 {
		return nil
	}
	s := &models.SlotPageBALSummary{
		UniqueAddresses: uint64(len(accesses)),
	}
	for i := range accesses {
		e := &accesses[i]
		s.StorageSlotWrites += uint64(len(e.StorageWrites))
		for _, sw := range e.StorageWrites {
			s.StorageWriteOps += uint64(len(sw.Accesses))
		}
		s.ColdStorageReads += uint64(len(e.StorageReads))
		s.BalanceChanges += uint64(len(e.BalanceChanges))
		s.CodeChanges += uint64(len(e.CodeChanges))
		s.NonceChanges += uint64(len(e.NonceChanges))
	}
	return s
}

// getSlotPageBlockSizes measures the SSZ sizes of the beacon block and (Gloas+) the
// payload envelope against the gossip MAX_PAYLOAD_SIZE, and the EIP-7934 RLP size of
// the reconstructed EL block.
func getSlotPageBlockSizes(blockData *services.CombinedBlockResponse, maxPayloadSize uint64) *models.SlotPageBlockSizes {
	if maxPayloadSize == 0 {
		maxPayloadSize = utils.MaxGossipPayloadSize // MAX_PAYLOAD_SIZE missing from the chain config
	}
	slot := blockData.Header.Message.Slot
	ds := services.GlobalBeaconService.GetBeaconIndexer().GetDynSSZ()
	sizes := &models.SlotPageBlockSizes{GossipLimit: maxPayloadSize, BAL: uint64(len(blockData.BlockAccessList))}

	if size, err := ds.SizeSSZ(blockData.Block); err != nil {
		logrus.Warnf("error computing beacon block ssz size for slot %v: %v", slot, err)
	} else {
		sizes.BeaconBlock = uint64(size)
		sizes.BeaconBlockPct = utils.CalculatePercentage(sizes.BeaconBlock, maxPayloadSize)
	}

	if blockData.Payload != nil {
		if size, err := utils.EnvelopeSSZSize(ds, blockData.Payload, blockData.BlockAccessList); err != nil {
			logrus.Warnf("error computing envelope ssz size for slot %v: %v", slot, err)
		} else {
			sizes.Envelope = size
			sizes.EnvelopePct = utils.CalculatePercentage(size, maxPayloadSize)
		}
	}

	payload, execBlock, err := resolveExecutionBlock(blockData)
	if err != nil || payload.BlockHash == (phase0.Hash32{}) {
		return sizes // no (or a pre-merge empty) execution payload
	}
	if err := verifyExecutionBlock(blockData, payload, execBlock); err != nil {
		sizes.BlockDownloadError = err.Error()
	} else {
		sizes.BlockDownload = true
	}
	if execBlock.Size == 0 {
		logrus.Debugf("no rlp block size for slot %v: %v", slot, execBlock.TxError)
		return sizes
	}
	sizes.RlpBlock = execBlock.Size
	sizes.RlpBlockPct = utils.CalculatePercentage(sizes.RlpBlock, utils.MaxRlpBlockSize)
	sizes.RlpBlockExact = execBlock.HashMatch
	return sizes
}
