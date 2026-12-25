package services

import (
	"bytes"
	"context"
	"slices"
	"strings"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/sirupsen/logrus"
)

// CombinedPQRegistration pairs a consensus-layer EIP-8483 PQ registration request with its
// execution-layer request tx (either may be nil when only one side is known).
type CombinedPQRegistration struct {
	Request             *dbtypes.PQRegistration
	RequestOrphaned     bool
	Transaction         *dbtypes.PQRegistrationTx
	TransactionOrphaned bool
}

func (bs *ChainService) pqRegistrationMatchesFilter(registration *dbtypes.PQRegistration, filter *dbtypes.PQRegistrationFilter) bool {
	if filter.MinIndex > 0 && (registration.OwnerIndex == nil || *registration.OwnerIndex < filter.MinIndex) {
		return false
	}
	if filter.MaxIndex > 0 && (registration.OwnerIndex == nil || *registration.OwnerIndex > filter.MaxIndex) {
		return false
	}
	if len(filter.SourceAddress) > 0 && !bytes.Equal(registration.SourceAddress, filter.SourceAddress) {
		return false
	}
	if filter.OwnerIndex != nil && (registration.OwnerIndex == nil || *registration.OwnerIndex != *filter.OwnerIndex) {
		return false
	}
	if filter.TargetIndex != nil && (registration.TargetIndex == nil || *registration.TargetIndex != *filter.TargetIndex) {
		return false
	}
	if len(filter.PQData) > 0 && !bytes.Equal(registration.PQData, filter.PQData) {
		return false
	}
	if len(filter.PublicKey) > 0 && !bytes.Equal(registration.PublicKey, filter.PublicKey) {
		return false
	}
	if len(filter.Results) > 0 && !slices.Contains(filter.Results, registration.Result) {
		return false
	}
	if filter.OwnerName != "" && !filter.Builder {
		if registration.OwnerIndex == nil {
			return false
		}
		validatorName := bs.validatorNames.GetValidatorNameAt(*registration.OwnerIndex, phase0.Slot(registration.SlotNumber))
		if !strings.Contains(strings.ToLower(validatorName), strings.ToLower(filter.OwnerName)) {
			return false
		}
	}

	return true
}

func (bs *ChainService) getCachedPQRegistrations(filter *dbtypes.PQRegistrationFilter, canonicalForkIds []uint64) []*dbtypes.PQRegistration {
	chainState := bs.consensusPool.GetChainState()
	_, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	idxMinSlot := chainState.EpochToSlot(prunedEpoch)
	currentSlot := chainState.CurrentSlot()

	cachedMatches := make([]*dbtypes.PQRegistration, 0)
	for slotIdx := int64(currentSlot); slotIdx >= int64(idxMinSlot); slotIdx-- {
		slot := uint64(slotIdx)
		if filter.MinSlot > 0 && slot < filter.MinSlot {
			continue
		}
		if filter.MaxSlot > 0 && slot > filter.MaxSlot {
			continue
		}

		for _, block := range bs.beaconIndexer.GetBlocksBySlot(phase0.Slot(slot)) {
			isCanonical := bs.isCanonicalForkId(uint64(block.GetForkId()), canonicalForkIds)
			if !includeByOrphanedFilter(filter.WithOrphaned, isCanonical) {
				continue
			}

			registrations := block.GetDbPQRegistrations(bs.beaconIndexer, isCanonical)
			for idx := len(registrations) - 1; idx >= 0; idx-- {
				registration := registrations[idx]
				if registration.Builder != filter.Builder || !bs.pqRegistrationMatchesFilter(registration, filter) {
					continue
				}

				cachedMatches = append(cachedMatches, registration)
			}
		}
	}

	return cachedMatches
}

// GetPQRegistrationsByFilter returns the included PQ registration requests (cache + DB),
// each paired with its request tx where it is known.
func (bs *ChainService) GetPQRegistrationsByFilter(ctx context.Context, filter *dbtypes.PQRegistrationFilter, pageOffset uint64, pageSize uint32) ([]*CombinedPQRegistration, uint64) {
	canonicalForkIds := bs.GetCanonicalForkIds()
	cachedMatches := bs.getCachedPQRegistrations(filter, canonicalForkIds)

	resObjs := make([]*dbtypes.PQRegistration, 0)
	cachedStart := pageOffset
	cachedEnd := cachedStart + uint64(pageSize)
	cachedMatchesLen := uint64(len(cachedMatches))

	if cachedEnd <= cachedMatchesLen {
		resObjs = append(resObjs, cachedMatches[cachedStart:cachedEnd]...)
	} else if cachedStart < cachedMatchesLen {
		resObjs = append(resObjs, cachedMatches[cachedStart:]...)
	}

	var dbObjects []*dbtypes.PQRegistration
	var dbCount uint64
	var err error

	if cachedEnd <= cachedMatchesLen {
		_, dbCount, err = db.GetPQRegistrationsFiltered(ctx, 0, 1, canonicalForkIds, filter)
	} else {
		dbSliceStart := uint64(0)
		if cachedStart > cachedMatchesLen {
			dbSliceStart = cachedStart - cachedMatchesLen
		}

		dbObjects, dbCount, err = db.GetPQRegistrationsFiltered(ctx, dbSliceStart, pageSize-uint32(len(resObjs)), canonicalForkIds, filter)
	}

	if err != nil {
		logrus.Warnf("ChainService.GetPQRegistrationsByFilter error: %v", err)
	} else {
		for _, dbObject := range dbObjects {
			dbObject.Orphaned = !bs.isCanonicalForkId(dbObject.ForkId, canonicalForkIds)
			if !includeByOrphanedFilter(filter.WithOrphaned, !dbObject.Orphaned) {
				continue
			}
			resObjs = append(resObjs, dbObject)
		}
	}

	results := make([]*CombinedPQRegistration, len(resObjs))
	txHashes := [][]byte{}
	matcherHeight := bs.GetPQRegistrationIndexer(filter.Builder).GetMatcherHeight()

	for idx, registration := range resObjs {
		result := &CombinedPQRegistration{
			Request:         registration,
			RequestOrphaned: !bs.isCanonicalForkId(registration.ForkId, canonicalForkIds),
		}
		results[idx] = result

		if len(registration.TxHash) > 0 {
			txHashes = append(txHashes, registration.TxHash)
		} else if registration.BlockNumber > matcherHeight {
			if tx := bs.matchPQRegistrationTxOnTheFly(ctx, registration); tx != nil {
				result.Transaction = tx
				result.TransactionOrphaned = !bs.isCanonicalForkId(tx.ForkId, canonicalForkIds)
			}
		}
	}

	if len(txHashes) > 0 {
		for _, tx := range db.GetPQRegistrationTxsByTxHashes(ctx, txHashes) {
			for _, result := range results {
				if result.Transaction == nil && bytes.Equal(result.Request.TxHash, tx.TxHash) {
					result.Transaction = tx
					result.TransactionOrphaned = !bs.isCanonicalForkId(tx.ForkId, canonicalForkIds)
				}
			}
		}
	}

	return results, cachedMatchesLen + dbCount
}

func (bs *ChainService) dequeuedPQRegistrationTxs(ctx context.Context, builder bool, blockNumber uint64, forkId uint64) []*dbtypes.PQRegistrationTx {
	requestTxs := db.GetPQRegistrationTxsByDequeueRange(ctx, builder, blockNumber, blockNumber)
	if len(requestTxs) <= 1 {
		return requestTxs
	}

	parentForkIds := bs.GetParentForkIds(beacon.ForkKey(forkId))
	matchingTxs := []*dbtypes.PQRegistrationTx{}
	for _, tx := range requestTxs {
		if tx.ForkId == forkId || slices.Contains(parentForkIds, beacon.ForkKey(tx.ForkId)) {
			matchingTxs = append(matchingTxs, tx)
		}
	}

	if len(matchingTxs) == 0 {
		return requestTxs
	}

	return matchingTxs
}

func (bs *ChainService) matchPQRegistrationTxOnTheFly(ctx context.Context, registration *dbtypes.PQRegistration) *dbtypes.PQRegistrationTx {
	requestTxs := bs.dequeuedPQRegistrationTxs(ctx, registration.Builder, registration.BlockNumber, registration.ForkId)
	if len(requestTxs) < int(registration.SlotIndex)+1 {
		return nil
	}

	return requestTxs[registration.SlotIndex]
}

// GetPQRegistrationTxsByFilter returns the PQ registration request txs of the registration
// contract, each paired with the consensus-layer request that processed it where it is known.
func (bs *ChainService) GetPQRegistrationTxsByFilter(ctx context.Context, filter *dbtypes.PQRegistrationTxFilter, pageOffset uint64, pageSize uint32) ([]*CombinedPQRegistration, uint64) {
	canonicalForkIds := bs.GetCanonicalForkIds()

	dbTxs, totalTxs, err := db.GetPQRegistrationTxsFiltered(ctx, pageOffset, pageSize, canonicalForkIds, filter)
	if err != nil {
		logrus.Warnf("ChainService.GetPQRegistrationTxsByFilter error: %v", err)
		return nil, 0
	}

	results := make([]*CombinedPQRegistration, len(dbTxs))
	txHashes := make([][]byte, 0, len(dbTxs))
	for idx, tx := range dbTxs {
		results[idx] = &CombinedPQRegistration{
			Transaction:         tx,
			TransactionOrphaned: !bs.isCanonicalForkId(tx.ForkId, canonicalForkIds),
		}
		txHashes = append(txHashes, tx.TxHash)
	}

	// a request tx is paired by its position among the txs dequeued in the block of the request
	dequeuedTxs := map[[2]uint64][]*dbtypes.PQRegistrationTx{}
	isPair := func(tx *dbtypes.PQRegistrationTx, registration *dbtypes.PQRegistration) bool {
		if tx.DequeueBlock == 0 {
			return len(registration.TxHash) > 0 && bytes.Equal(tx.TxHash, registration.TxHash)
		}
		if registration.BlockNumber != tx.DequeueBlock {
			return false
		}

		key := [2]uint64{tx.DequeueBlock, registration.ForkId}
		requestTxs, loaded := dequeuedTxs[key]
		if !loaded {
			requestTxs = bs.dequeuedPQRegistrationTxs(ctx, filter.Builder, tx.DequeueBlock, registration.ForkId)
			dequeuedTxs[key] = requestTxs
		}
		if int(registration.SlotIndex) >= len(requestTxs) {
			return false
		}

		requestTx := requestTxs[registration.SlotIndex]

		return requestTx.BlockIndex == tx.BlockIndex && bytes.Equal(requestTx.BlockRoot, tx.BlockRoot)
	}
	pair := func(registrations []*dbtypes.PQRegistration) {
		for _, registration := range registrations {
			if registration.Builder != filter.Builder {
				continue
			}

			isCanonical := bs.isCanonicalForkId(registration.ForkId, canonicalForkIds)
			for _, result := range results {
				if result.Request != nil && (!isCanonical || !result.RequestOrphaned) {
					continue
				}
				if isPair(result.Transaction, registration) {
					result.Request = registration
					result.RequestOrphaned = !isCanonical
				}
			}
		}
	}

	pair(db.GetPQRegistrationsByTxHashes(ctx, txHashes))

	// requests the matcher has not linked yet are found by their block
	highestBlock := bs.GetHighestElBlockNumber(ctx, nil)
	unpairedBlocks := []uint64{}
	for _, result := range results {
		tx := result.Transaction
		if result.Request == nil && tx.DequeueBlock > 0 && tx.DequeueBlock <= highestBlock && !slices.Contains(unpairedBlocks, tx.DequeueBlock) {
			unpairedBlocks = append(unpairedBlocks, tx.DequeueBlock)
		}
	}

	if len(unpairedBlocks) > 0 {
		pair(bs.getCachedPQRegistrations(&dbtypes.PQRegistrationFilter{Builder: filter.Builder, WithOrphaned: 1}, canonicalForkIds))
		for _, blockNumber := range unpairedBlocks {
			pair(db.GetPQRegistrationsByElBlockRange(ctx, filter.Builder, blockNumber, blockNumber))
		}
	}

	return results, totalTxs
}
