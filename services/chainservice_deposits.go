package services

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/ethpandaops/dora/types"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/go-eth2-client/spec/electra"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/prysmaticlabs/prysm/v5/container/slice"
	"github.com/sirupsen/logrus"
)

type CombinedDepositRequest struct {
	Request             *dbtypes.Deposit
	RequestOrphaned     bool
	Transaction         *dbtypes.DepositTx
	TransactionOrphaned bool
	IsQueued            bool
	QueueEntry          *IndexedDepositQueueEntry
}

type CombinedDepositRequestFilter struct {
	Filter *dbtypes.DepositTxFilter
}

func (ccr *CombinedDepositRequest) SourceAddress() []byte {
	if ccr.Transaction != nil {
		return ccr.Transaction.TxSender
	}
	return nil
}

func (ccr *CombinedDepositRequest) DepositIndex() uint64 {
	if ccr.Request != nil && ccr.Request.Index != nil {
		return *ccr.Request.Index
	}
	if ccr.Transaction != nil {
		return ccr.Transaction.Index
	}
	return math.MaxUint64
}

// ResolveValidatorName returns the display name for the deposit's validator, resolved
// at the deposit's inclusion slot (or the deposit transaction's EL block time while the
// deposit is not included yet).
func (ccr *CombinedDepositRequest) ResolveValidatorName(bs *ChainService, index uint64) string {
	if ccr.Request != nil {
		return bs.GetValidatorNameAt(index, phase0.Slot(ccr.Request.SlotNumber))
	}
	if ccr.Transaction != nil {
		return bs.GetValidatorNameAtTime(index, int64(ccr.Transaction.BlockTime))
	}
	return bs.GetValidatorName(index)
}

func (ccr *CombinedDepositRequest) PublicKey() []byte {
	if ccr.Request != nil {
		return ccr.Request.PublicKey
	}
	if ccr.Transaction != nil {
		return ccr.Transaction.PublicKey
	}
	return nil
}

func (ccr *CombinedDepositRequest) WithdrawalCredentials() []byte {
	if ccr.Request != nil {
		return ccr.Request.WithdrawalCredentials
	}
	if ccr.Transaction != nil {
		return ccr.Transaction.WithdrawalCredentials
	}
	return nil
}

func (ccr *CombinedDepositRequest) Amount() uint64 {
	if ccr.Request != nil {
		return ccr.Request.Amount
	}
	if ccr.Transaction != nil {
		return ccr.Transaction.Amount
	}
	return 0
}

func (bs *ChainService) GetDepositRequestsByFilter(ctx context.Context, filter *CombinedDepositRequestFilter, pageOffset uint64, pageSize uint32) ([]*CombinedDepositRequest, uint64) {
	combinedResults := make([]*CombinedDepositRequest, 0)
	canonicalForkIds := bs.GetCanonicalForkIds()

	pendingDepositPositions := map[uint64]*IndexedDepositQueueEntry{}

	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead != nil {
		indexedQueue := bs.GetIndexedDepositQueue(ctx, canonicalHead)
		if indexedQueue != nil {
			for _, queueEntry := range indexedQueue.Queue {
				depositIndex := queueEntry.DepositIndex
				if depositIndex != nil {
					pendingDepositPositions[*depositIndex] = queueEntry
				}
			}
		}
	}

	/*
		if filter.Request != 2 {
			dbTransactions, totalDbTransactions, _ := db.GetDepositTxsFiltered(pageOffset, pageSize, canonicalForkIds, filter.Filter)
			totalPendingTxResults = totalDbTransactions

			for _, consolidation := range dbTransactions {
				combinedResults = append(combinedResults, &CombinedDepositRequest{
					Transaction:         consolidation,
					TransactionOrphaned: !bs.isCanonicalForkId(consolidation.ForkId, canonicalForkIds),
				})
			}
		}
	*/

	operationFilter := &dbtypes.DepositFilter{
		MinIndex:      filter.Filter.MinIndex,
		MaxIndex:      filter.Filter.MaxIndex,
		PublicKey:     filter.Filter.PublicKey,
		ValidatorName: filter.Filter.ValidatorName,
		MinAmount:     filter.Filter.MinAmount,
		MaxAmount:     filter.Filter.MaxAmount,
		WithOrphaned:  filter.Filter.WithOrphaned,
	}

	txFilter := &dbtypes.DepositTxFilter{
		Address:             filter.Filter.Address,
		TargetAddress:       filter.Filter.TargetAddress,
		WithValid:           filter.Filter.WithValid,
		WithdrawalCredTypes: filter.Filter.WithdrawalCredTypes,
	}

	dbOperations, totalReqResults := bs.GetDepositOperationsByFilter(ctx, operationFilter, txFilter, pageOffset, pageSize)

	for _, dbOperation := range dbOperations {
		if len(combinedResults) >= int(pageSize) {
			break
		}

		combinedResult := &CombinedDepositRequest{
			Request:         &dbOperation.Deposit,
			RequestOrphaned: !bs.isCanonicalForkId(dbOperation.ForkId, canonicalForkIds),
		}

		if dbOperation.BlockNumber != nil {
			combinedResult.Transaction = &dbtypes.DepositTx{
				BlockNumber:           *dbOperation.BlockNumber,
				BlockTime:             *dbOperation.BlockTime,
				BlockRoot:             dbOperation.BlockRoot,
				PublicKey:             dbOperation.PublicKey,
				WithdrawalCredentials: dbOperation.WithdrawalCredentials,
				Amount:                dbOperation.Amount,
				ForkId:                dbOperation.ForkId,
				ValidSignature:        *dbOperation.ValidSignature,
				TxHash:                dbOperation.TxHash,
				TxSender:              dbOperation.TxSender,
				TxTarget:              dbOperation.TxTarget,
			}
			combinedResult.TransactionOrphaned = combinedResult.RequestOrphaned
		}

		if dbOperation.BlockNumber != nil && dbOperation.Index != nil {
			combinedResult.Transaction.Index = *dbOperation.Index
			if queueEntry, ok := pendingDepositPositions[*dbOperation.Index]; ok {
				combinedResult.IsQueued = true
				combinedResult.QueueEntry = queueEntry
			}
		}

		combinedResults = append(combinedResults, combinedResult)
	}

	return combinedResults, totalReqResults
}

func (bs *ChainService) GetDepositOperationsByFilter(ctx context.Context, filter *dbtypes.DepositFilter, txFilter *dbtypes.DepositTxFilter, pageOffset uint64, pageSize uint32) ([]*dbtypes.DepositWithTx, uint64) {
	chainState := bs.consensusPool.GetChainState()
	_, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	idxMinSlot := chainState.EpochToSlot(prunedEpoch)
	currentSlot := chainState.CurrentSlot()

	canonicalForkIds := bs.GetCanonicalForkIds()

	// load most recent objects from indexer cache
	cachedMatches := make([]*dbtypes.DepositWithTx, 0)
	depositIndexCache := make(map[phase0.Root]uint64)
	for slotIdx := idxMinSlot; slotIdx <= currentSlot; slotIdx++ {
		slot := uint64(slotIdx)
		blocks := bs.beaconIndexer.GetBlocksBySlot(phase0.Slot(slot))
		if blocks != nil {
			for bidx := 0; bidx < len(blocks); bidx++ {
				block := blocks[bidx]
				isCanonical := bs.isCanonicalForkId(uint64(block.GetForkId()), canonicalForkIds)
				if filter.WithOrphaned != 1 {
					if filter.WithOrphaned == 0 && !isCanonical {
						continue
					}
					if filter.WithOrphaned == 2 && isCanonical {
						continue
					}
				}

				// get deposit index
				var firstDepositIndex uint64
				var hasFirstDepositIndex bool

				parentRoot := block.GetParentRoot()
				if parentRoot != nil {
					firstDepositIndex, hasFirstDepositIndex = depositIndexCache[*parentRoot]
					if !hasFirstDepositIndex {
						epochStats := bs.beaconIndexer.GetEpochStatsByBlockRoot(chainState.EpochOfSlot(block.Slot), *parentRoot)
						if epochStats != nil {
							epochStatsParentRoot := epochStats.GetDependentRoot()
							if bytes.Equal(epochStatsParentRoot[:], parentRoot[:]) {
								values := epochStats.GetValues(false)
								if values != nil {
									firstDepositIndex = values.FirstDepositIndex
								}
							}
						}
					}
				}

				var deposits []*dbtypes.Deposit
				if hasFirstDepositIndex {
					depositIndex := firstDepositIndex
					deposits = block.GetDbDeposits(bs.beaconIndexer, &depositIndex, isCanonical)
					depositIndexCache[block.Root] = depositIndex
				} else {
					deposits = block.GetDbDeposits(bs.beaconIndexer, nil, isCanonical)
				}

				for _, deposit := range deposits {
					if filter.MinIndex > 0 && (deposit.Index == nil || *deposit.Index < filter.MinIndex) {
						continue
					}
					if filter.MaxIndex > 0 && (deposit.Index == nil || *deposit.Index > filter.MaxIndex) {
						continue
					}
					if len(filter.PublicKey) > 0 {
						if !bytes.Equal(deposit.PublicKey[:], filter.PublicKey) {
							continue
						}
					}
					if filter.ValidatorName != "" {
						validatorIndex, validatorFound := bs.beaconIndexer.GetValidatorIndexByDepositPubkey(types.PubKey(deposit.PublicKey), deposit.WithdrawalCredentials)
						if !validatorFound {
							continue
						}
						validatorName := bs.validatorNames.GetValidatorName(uint64(validatorIndex))
						if !strings.Contains(validatorName, filter.ValidatorName) {
							continue
						}
					}

					if filter.MinAmount > 0 && deposit.Amount < filter.MinAmount {
						continue
					}
					if filter.MaxAmount > 0 && deposit.Amount > filter.MaxAmount {
						continue
					}

					depositWithTx := &dbtypes.DepositWithTx{
						Deposit: *deposit,
					}

					cachedMatches = append(cachedMatches, depositWithTx)
				}
			}
		}
	}

	if txFilter != nil {
		detailsForIndex := make([]uint64, 0)
		for _, depositWithTx := range cachedMatches {
			if depositWithTx.Index != nil {
				detailsForIndex = append(detailsForIndex, *depositWithTx.Index)
			}
		}

		for _, txDetail := range db.GetDepositTxsByIndexes(ctx, detailsForIndex) {
			for _, depositWithTx := range cachedMatches {
				if depositWithTx.Index != nil && *depositWithTx.Index == txDetail.Index && bytes.Equal(depositWithTx.PublicKey[:], txDetail.PublicKey[:]) {
					depositWithTx.BlockNumber = &txDetail.BlockNumber
					depositWithTx.BlockTime = &txDetail.BlockTime
					depositWithTx.BlockRoot = txDetail.BlockRoot
					depositWithTx.ValidSignature = &txDetail.ValidSignature
					depositWithTx.TxHash = txDetail.TxHash
					depositWithTx.TxSender = txDetail.TxSender
					depositWithTx.TxTarget = txDetail.TxTarget
				}
			}
		}

		filteredMatches := make([]*dbtypes.DepositWithTx, 0, len(cachedMatches))
		for _, depositWithTx := range cachedMatches {
			if txFilter.WithValid == 0 && (depositWithTx.ValidSignature == nil || (*depositWithTx.ValidSignature != 1 && *depositWithTx.ValidSignature != 2)) {
				continue
			} else if txFilter.WithValid == 2 && (depositWithTx.ValidSignature == nil || (*depositWithTx.ValidSignature != 0)) {
				continue
			}

			if len(txFilter.Address) > 0 && (len(depositWithTx.TxSender) == 0 || !bytes.Equal(depositWithTx.TxSender[:], txFilter.Address)) {
				continue
			}

			if len(txFilter.TargetAddress) > 0 && (len(depositWithTx.TxTarget) == 0 || !bytes.Equal(depositWithTx.TxTarget[:], txFilter.TargetAddress)) {
				continue
			}

			if len(txFilter.WithdrawalAddress) > 0 {
				wdcreds := depositWithTx.WithdrawalCredentials
				// 0x01 = ETH1, 0x02 = compounding, 0xB0 = builder deposit
				if wdcreds[0] != 0x01 && wdcreds[0] != 0x02 && wdcreds[0] != 0xB0 {
					continue
				}

				if !bytes.Equal(wdcreds[12:], txFilter.WithdrawalAddress) {
					continue
				}
			}

			if len(txFilter.WithdrawalCredTypes) > 0 {
				wdcreds := depositWithTx.WithdrawalCredentials
				if len(wdcreds) == 0 || !slices.Contains(txFilter.WithdrawalCredTypes, wdcreds[0]) {
					continue
				}
			}

			filteredMatches = append(filteredMatches, depositWithTx)
		}

		cachedMatches = filteredMatches
	}

	slice.Reverse(cachedMatches) // reverse as other datasources are ordered by descending block index too

	resObjs := make([]*dbtypes.DepositWithTx, 0)
	resIdx := 0

	cachedStart := pageOffset
	cachedEnd := cachedStart + uint64(pageSize)
	cachedMatchesLen := uint64(len(cachedMatches))

	if cachedEnd <= cachedMatchesLen {
		resObjs = append(resObjs, cachedMatches[cachedStart:cachedEnd]...)
		resIdx += int(cachedEnd - cachedStart)
	} else if cachedStart < cachedMatchesLen {
		resObjs = append(resObjs, cachedMatches[cachedStart:]...)
		resIdx += len(cachedMatches) - int(cachedStart)
	}

	// load older objects from db
	var dbObjects []*dbtypes.DepositWithTx
	var dbCount uint64
	var err error

	if cachedEnd <= cachedMatchesLen {
		// all results from cache, just get result count from db
		_, dbCount, err = db.GetDepositsFiltered(ctx, 0, 1, canonicalForkIds, filter, txFilter)
	} else {
		dbSliceStart := uint64(0)
		if cachedStart > cachedMatchesLen {
			dbSliceStart = cachedStart - cachedMatchesLen
		}

		dbSliceLimit := pageSize - uint32(resIdx)
		dbObjects, dbCount, err = db.GetDepositsFiltered(ctx, dbSliceStart, dbSliceLimit, canonicalForkIds, filter, txFilter)
	}

	if err != nil {
		logrus.Warnf("ChainService.GetDepositOperationsByFilter error: %v", err)
	} else {
		for idx, dbObject := range dbObjects {
			dbObjects[idx].Orphaned = !bs.isCanonicalForkId(dbObject.ForkId, canonicalForkIds)

			if filter.WithOrphaned != 1 {
				if filter.WithOrphaned == 0 && dbObjects[idx].Orphaned {
					continue
				}
				if filter.WithOrphaned == 2 && !dbObjects[idx].Orphaned {
					continue
				}
			}

			resObjs = append(resObjs, dbObjects[idx])
		}
	}

	return resObjs, cachedMatchesLen + dbCount
}

type IndexedDepositQueueEntry struct {
	QueuePos         uint64
	DepositIndex     *uint64
	EpochEstimate    phase0.Epoch
	PendingDeposit   *electra.PendingDeposit
	ValidatorDeposit *izar.PendingValidatorDeposit
	// Postponed marks a deposit that process_pending_deposits reorders to the back of
	// the queue (its validator is exiting), so it no longer follows the queue's
	// slot<->index order and is resolved by slot rather than by position. Its
	// EpochEstimate is left unset as it does not flow through the normal churn queue.
	Postponed bool
}

// PublicKey returns the queued deposit's lookup key (with the request prefix for XMSS).
func (e *IndexedDepositQueueEntry) PublicKey() types.PubKey {
	if e.ValidatorDeposit != nil {
		return types.PubKey(e.ValidatorDeposit.PublicKey.DepositPubKey())
	}
	return types.PubKey(e.PendingDeposit.Pubkey)
}

// WithdrawalCredentials returns the legacy credentials, if present.
func (e *IndexedDepositQueueEntry) WithdrawalCredentials() []byte {
	if e.PendingDeposit == nil {
		return nil
	}
	return e.PendingDeposit.WithdrawalCredentials
}

// Amount returns the amount deposited by either request version.
func (e *IndexedDepositQueueEntry) Amount() phase0.Gwei {
	if e.ValidatorDeposit != nil {
		return e.ValidatorDeposit.Amount
	}
	return e.PendingDeposit.Amount
}

// ActivationChurnPerEpoch returns the estimated queue processing budget in gwei.
func (q *IndexedDepositQueue) ActivationChurnPerEpoch() uint64 {
	return uint64(q.activationExitChurnLimit)
}

type IndexedDepositQueue struct {
	Queue           []*IndexedDepositQueueEntry
	TotalNew        uint64
	TotalGwei       phase0.Gwei
	QueueEstimation phase0.Epoch

	// LastIncludedDepositIndex is the EL index of the most recent deposit included on chain as of
	// the queue snapshot (nil if unknown). Deposits with a higher index were included after the
	// snapshot (e.g. in the current epoch) and are not yet reflected in the queue; deposits with a
	// lower index that are absent from the queue have already been applied.
	LastIncludedDepositIndex *uint64

	// churn-simulation residual, captured after estimating every queued deposit, so a
	// hypothetical deposit appended to the tail can be projected (see EstimateAppendedDepositEpoch).
	churnEpoch                 phase0.Epoch
	churnBalance               phase0.Gwei
	churnEpochCount            uint64
	activationExitChurnLimit   phase0.Gwei
	maxPendingDepositsPerEpoch uint64
	totalActiveBalance         phase0.Gwei
}

// EstimateAppendedDepositEpoch projects the epoch in which a deposit of the given amount would be
// processed by process_pending_deposits if it were appended to the tail of the queue right now. It
// continues the same churn simulation used for the existing entries from its residual state. It
// returns 0 (unknown) when the churn parameters are unavailable (e.g. no active balance yet).
func (q *IndexedDepositQueue) EstimateAppendedDepositEpoch(amount phase0.Gwei) phase0.Epoch {
	if q.totalActiveBalance == 0 || q.activationExitChurnLimit == 0 {
		return 0
	}

	queueEpoch := q.churnEpoch
	queueBalance := q.churnBalance

	if q.maxPendingDepositsPerEpoch > 0 && q.churnEpochCount >= q.maxPendingDepositsPerEpoch {
		queueEpoch++
		queueBalance = q.activationExitChurnLimit
	}
	for queueBalance < amount {
		queueEpoch++
		queueBalance += q.activationExitChurnLimit
	}

	return queueEpoch
}

// depositQueueCache memoizes per-snapshot results of the pending-deposit queue resolution
// (the EL deposit indexes and the anchor deposit), keyed by the block root the snapshot was
// taken at. Resolving costs db round trips, while the snapshot itself only changes once per
// epoch — without the cache every page render (and every page of a paginated render) would
// repeat them. It also keeps a paginated walk consistent, as all pages then resolve against
// the same snapshot.
type depositQueueCache[T any] struct {
	mutex   sync.Mutex
	entries map[phase0.Root]*T
	order   []phase0.Root
}

// resolvedDepositQueueIndexes is one snapshot's resolution result.
type resolvedDepositQueueIndexes struct {
	queueLen  int
	indexes   []*uint64
	postponed []bool
}

// depositQueueCacheSize is the number of queue snapshots kept. A handful covers the
// canonical chain plus the sibling forks that are live at any moment.
const depositQueueCacheSize = 4

func (c *depositQueueCache[T]) get(root phase0.Root) *T {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	return c.entries[root]
}

func (c *depositQueueCache[T]) put(root phase0.Root, value *T) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	if c.entries == nil {
		c.entries = make(map[phase0.Root]*T, depositQueueCacheSize)
	}

	if _, exists := c.entries[root]; !exists {
		c.order = append(c.order, root)
		for len(c.order) > depositQueueCacheSize {
			delete(c.entries, c.order[0])
			c.order = c.order[1:]
		}
	}

	c.entries[root] = value
}

func (bs *ChainService) GetIndexedDepositQueue(ctx context.Context, headBlock *beacon.Block) *IndexedDepositQueue {
	if headBlock == nil {
		return nil
	}

	forkId := headBlock.GetForkId()
	queueBlockRoot, queueSlot, queueBalance, queue := bs.beaconIndexer.GetLatestDepositQueueByBlockRoot(headBlock.Root)
	chainState := bs.consensusPool.GetChainState()
	specs := chainState.GetSpecs()
	queueEpoch := chainState.EpochOfSlot(queueSlot)
	isIzar := specs.IsIzarActive(queueEpoch)
	var izarQueue []*izar.PendingValidatorDeposit
	var coreBalance uint64
	if isIzar {
		izarQueue, coreBalance = bs.beaconIndexer.GetLatestIzarDepositQueueByBlockRoot(headBlock.Root)
	}

	indexedQueue := &IndexedDepositQueue{
		Queue: make([]*IndexedDepositQueueEntry, len(queue)+len(izarQueue)),
	}
	for idx := range queue {
		indexedQueue.Queue[idx] = &IndexedDepositQueueEntry{
			PendingDeposit: queue[idx],
		}
	}
	for idx, deposit := range izarQueue {
		key := types.PubKey(deposit.PublicKey.DepositPubKey())
		var postponed bool
		if validatorIndex, found := bs.beaconIndexer.GetValidatorIndexByPubkey(key); found {
			validator := bs.GetValidatorByIndex(validatorIndex, false)
			postponed = validator != nil && validator.Validator != nil && validator.Validator.ExitEpoch < beacon.FarFutureEpoch
		}
		indexedQueue.Queue[len(queue)+idx] = &IndexedDepositQueueEntry{ValidatorDeposit: deposit, Postponed: postponed}
	}
	// The anchor (most recent included deposit) is resolved unconditionally — even for an empty
	// queue — so callers can tell already-applied deposits from deposits included after the snapshot.
	// It is fixed for a given snapshot root, so it is cached per root; without the cache every
	// caller re-runs the block cache walk and, when no deposit is in the cache, a db query.
	lastIncludedDeposit := bs.depositQueueAnchors.get(queueBlockRoot)
	if lastIncludedDeposit == nil && !isIzar {
		lastIncludedDeposit = bs.getRecentIncludedDeposits(ctx, queueBlockRoot)
		if lastIncludedDeposit != nil && lastIncludedDeposit.Index != nil {
			bs.depositQueueAnchors.put(queueBlockRoot, lastIncludedDeposit)
		}
	}
	if lastIncludedDeposit != nil && lastIncludedDeposit.Index != nil {
		anchorIndex := *lastIncludedDeposit.Index
		indexedQueue.LastIncludedDepositIndex = &anchorIndex
	}

	// The churn-simulation residual below is still populated for an empty queue (so the
	// safety estimate for a newly appended deposit works), hence no early return here.
	if len(queue) > 0 {
		resolved := bs.depositQueueIndexes.get(queueBlockRoot)
		if resolved != nil && resolved.queueLen != len(queue) {
			// A different length means the snapshot advanced under the same root; recompute.
			resolved = nil
		}
		if resolved == nil {
			// The positional (anchor + backward count) shortcut is only valid while the queue is
			// a contiguous suffix of the deposit stream. Gloas breaks that for good, so from the
			// fork onwards every entry is resolved by slot.
			chainState := bs.consensusPool.GetChainState()
			allowPositional := !chainState.IsEip7732Enabled(chainState.EpochOfSlot(queueSlot))

			indexes, postponed, resolveBySlot := resolveQueueDepositIndexes(queue, lastIncludedDeposit, allowPositional)

			// Resolve the remaining entries by slot (one batched query).
			for idx, depositIndex := range bs.resolveDepositIndexesBySlot(ctx, queue, resolveBySlot) {
				if depositIndex != nil {
					indexes[idx] = depositIndex
				}
			}

			resolved = &resolvedDepositQueueIndexes{queueLen: len(queue), indexes: indexes, postponed: postponed}
			bs.depositQueueIndexes.put(queueBlockRoot, resolved)
		}

		for idx := range indexedQueue.Queue {
			indexedQueue.Queue[idx].DepositIndex = resolved.indexes[idx]
			indexedQueue.Queue[idx].Postponed = resolved.postponed[idx]
		}
	}

	epochStatsValues, _ := bs.GetRecentEpochStats(&forkId)
	totalActiveBalance := phase0.Gwei(0)
	if epochStatsValues != nil {
		totalActiveBalance = epochStatsValues.ActiveBalance
	}

	queueLen := len(indexedQueue.Queue)
	newValidators := make(map[types.PubKey]interface{})

	var newValidatorsMutex sync.Mutex

	type workItem struct {
		idx   int
		entry *IndexedDepositQueueEntry
	}

	workChan := make(chan workItem, queueLen)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for work := range workChan {
				// A pubkey counts as a new validator unless it already maps to a real
				// on-chain validator. A projected validator (derived from this very
				// queue) resolves via GetValidatorIndexByPubkey too, so it must still
				// be counted as new — otherwise TotalNew undercounts.
				idx, found := bs.beaconIndexer.GetValidatorIndexByDepositPubkey(work.entry.PublicKey(), work.entry.WithdrawalCredentials())
				if !found || bs.IsProjectedValidatorIndex(idx) {
					newValidatorsMutex.Lock()
					_, isNew := newValidators[work.entry.PublicKey()]
					if !isNew {
						newValidators[work.entry.PublicKey()] = nil
						indexedQueue.TotalNew++
					}
					newValidatorsMutex.Unlock()
				}
			}
		}()
	}

	for idx, entry := range indexedQueue.Queue {
		workChan <- workItem{idx: idx, entry: entry}
	}
	close(workChan)

	wg.Wait()

	// Deposits consume the activation-only churn budget from Gloas on (EIP-8061).
	activationExitChurnLimit := phase0.Gwei(chainState.GetActivationChurnLimit(queueEpoch, uint64(totalActiveBalance)))

	maxPendingDepositsPerEpoch := specs.MaxPendingDepositsPerEpoch
	if isIzar {
		activationExitChurnLimit = phase0.Gwei(specs.IzarActivationChurnLimit(coreBalance))
		maxPendingDepositsPerEpoch = specs.MaxPendingDepositsPerEpochIzar
	}
	if maxPendingDepositsPerEpoch == 0 {
		maxPendingDepositsPerEpoch = 16
	}

	queueEpoch++
	queueBalance += activationExitChurnLimit
	currentEpochCount := uint64(0)
	hasChurnDeposit := false

	for idx, queueEntry := range indexedQueue.Queue {
		queueEntry.QueuePos = uint64(idx)

		if queueEntry.Postponed {
			// A postponed deposit is processed at the later of when the churn queue reaches
			// its position (queueEpoch — postponed deposits sit at the back) and when its
			// validator becomes withdrawable. If the queue would only reach it after the
			// validator is already withdrawable, it is processed like a normal queued deposit
			// and is no longer flagged postponed; otherwise the exit is the bottleneck and it
			// keeps waiting. Postponed deposits are applied without consuming churn.
			exitEpoch := bs.postponedDepositEpoch(queueEntry.PublicKey(), queueEntry.WithdrawalCredentials())
			switch {
			case exitEpoch == 0:
				// validator/exit unknown: keep flagged, no estimate
			case exitEpoch > queueEpoch:
				queueEntry.EpochEstimate = exitEpoch
			default:
				queueEntry.EpochEstimate = queueEpoch
				queueEntry.Postponed = false
				hasChurnDeposit = true
			}
		} else if totalActiveBalance > 0 {
			if currentEpochCount >= maxPendingDepositsPerEpoch {
				queueEpoch++
				queueBalance = activationExitChurnLimit
				currentEpochCount = 0
			}

			for queueBalance < queueEntry.Amount() {
				queueEpoch++
				queueBalance += activationExitChurnLimit
				currentEpochCount = 0
			}

			queueEntry.EpochEstimate = queueEpoch
			currentEpochCount++
			queueBalance -= queueEntry.Amount()
			hasChurnDeposit = true
		}

		indexedQueue.TotalGwei += queueEntry.Amount()
	}

	// Only deposits flowing through the churn queue contribute to the overall processing
	// estimate; an empty or all-postponed queue leaves QueueEstimation at 0 (rendered as
	// "--").
	if hasChurnDeposit {
		indexedQueue.QueueEstimation = queueEpoch
	}

	// Retain the churn-simulation residual so a hypothetical deposit appended to the tail can be
	// projected (EstimateAppendedDepositEpoch) — used by the pre-Gloas builder onboarding safety check.
	indexedQueue.churnEpoch = queueEpoch
	indexedQueue.churnBalance = queueBalance
	indexedQueue.churnEpochCount = currentEpochCount
	indexedQueue.activationExitChurnLimit = activationExitChurnLimit
	indexedQueue.maxPendingDepositsPerEpoch = maxPendingDepositsPerEpoch
	indexedQueue.totalActiveBalance = totalActiveBalance

	return indexedQueue
}

// postponedDepositEpoch estimates when a postponed deposit will be applied: the epoch its
// validator becomes withdrawable. Returns 0 (unknown) if the validator can't be resolved or
// has no concrete withdrawable epoch yet.
func (bs *ChainService) postponedDepositEpoch(pubkey types.PubKey, withdrawalCredentials []byte) phase0.Epoch {
	validatorIdx, found := bs.beaconIndexer.GetValidatorIndexByDepositPubkey(pubkey, withdrawalCredentials)
	if !found {
		return 0
	}
	validator := bs.GetValidatorByIndex(validatorIdx, false)
	if validator == nil || validator.Validator == nil {
		return 0
	}
	if validator.Validator.WithdrawableEpoch >= beacon.FarFutureEpoch {
		return 0
	}
	return validator.Validator.WithdrawableEpoch
}

// resolveQueueDepositIndexes assigns an EL deposit index to each queue entry and reports,
// per entry, the resolved index (nil where it must be resolved by slot), whether the entry
// is postponed, and whether it needs slot-based resolution.
//
// pending_deposits comes verbatim from the beacon state but carries no EL deposit index.
// Before Gloas the queue is a contiguous suffix of the deposit stream, so indexes can be
// derived by anchoring the tail to the last included deposit and counting backwards; this
// is what allowPositional enables.
//
// Gloas breaks that assumption permanently, so allowPositional must be false once the fork
// is active: onboard_builders_from_pending_deposits drops entries out of the middle of the
// queue at the fork, and process_deposit_request applies builder deposits straight to the
// builder registry without ever queueing them. Both leave gaps in the index sequence and
// make the last included deposit an unreliable anchor.
//
// process_pending_deposits additionally moves deposits of an exiting validator to the back
// of the queue. Such postponed entries surface as a slot that dips below the running
// maximum. Being postponed is a chain fact (it changes how the deposit is processed and is
// rendered as such), which is why it is reported separately from needing slot-based
// resolution — a failed anchor check means only the latter.
//
// 0x01->0x02 compounding-switch deposits are synthesized in the queue with no EL deposit at
// all; they are skipped entirely.
func resolveQueueDepositIndexes(queue []*electra.PendingDeposit, anchor *dbtypes.Deposit, allowPositional bool) (indexes []*uint64, postponed, resolveBySlot []bool) {
	indexes = make([]*uint64, len(queue))
	postponed = make([]bool, len(queue))
	resolveBySlot = make([]bool, len(queue))

	// Forward pass: flag entries whose slot dips below the running maximum. Postponed entries
	// no longer follow the queue's slot<->index order, so they always need slot resolution.
	prevRegularSlot := phase0.Slot(0)
	for idx, deposit := range queue {
		if isSyntheticPendingDeposit(deposit) {
			continue
		}
		if deposit.Slot < prevRegularSlot {
			postponed[idx] = true
			resolveBySlot[idx] = true
			continue
		}
		prevRegularSlot = deposit.Slot
	}

	if !allowPositional {
		for idx, deposit := range queue {
			if isSyntheticPendingDeposit(deposit) {
				continue
			}
			resolveBySlot[idx] = true
		}

		return indexes, postponed, resolveBySlot
	}

	// Backward pass: assign indexes to the regular (in-order) entries.
	tailRegularIdx := -1
	if anchor != nil && anchor.Index != nil {
		candidate := int64(*anchor.Index)
		for idx := len(queue) - 1; idx >= 0; idx-- {
			deposit := queue[idx]
			if isSyntheticPendingDeposit(deposit) || postponed[idx] {
				continue
			}
			if candidate < 0 {
				break // ran out of indexes; leave earlier entries unindexed
			}
			if tailRegularIdx < 0 {
				tailRegularIdx = idx
			}
			depositIndexCopy := uint64(candidate)
			indexes[idx] = &depositIndexCopy
			candidate--
		}
	}

	// Anchor verification. The tail-most regular entry must align with the anchor's slot.
	// If it doesn't (a degenerate queue whose most recent deposits are all postponed, so the
	// anchor is not the real tail), the positional assignment cannot be trusted and every
	// non-synthetic entry is resolved by slot instead. This recovers the "queue is nothing
	// but postponed deposits" case, which has no slot dip.
	anchorVerified := tailRegularIdx >= 0 && anchor != nil &&
		queue[tailRegularIdx].Slot == phase0.Slot(anchor.SlotNumber)
	if !anchorVerified {
		for idx, deposit := range queue {
			if isSyntheticPendingDeposit(deposit) {
				continue
			}
			resolveBySlot[idx] = true
			indexes[idx] = nil
		}
	}

	return indexes, postponed, resolveBySlot
}

// resolveDepositIndexesBySlot resolves the EL deposit index of the queue entries that cannot
// be aligned by position (postponed entries, and every entry once Gloas is active) with a
// single batched query over the slots they were included in, and returns the indexes per
// queue position (nil where nothing was resolved).
func (bs *ChainService) resolveDepositIndexesBySlot(ctx context.Context, queue []*electra.PendingDeposit, resolveBySlot []bool) []*uint64 {
	slotSet := make(map[uint64]struct{})
	for idx, needsSlot := range resolveBySlot {
		if needsSlot {
			slotSet[uint64(queue[idx].Slot)] = struct{}{}
		}
	}
	if len(slotSet) == 0 {
		return nil
	}

	slots := make([]uint64, 0, len(slotSet))
	for slot := range slotSet {
		slots = append(slots, slot)
	}

	rows, err := db.GetDepositRequestsBySlots(ctx, slots, bs.GetCanonicalForkIds())
	if err != nil {
		logrus.Warnf("ChainService.resolveDepositIndexesBySlot error: %v", err)
		return nil
	}

	return assignDepositIndexesBySlot(queue, resolveBySlot, rows)
}

// assignDepositIndexesBySlot pairs the flagged queue entries with the deposits included in
// their slot, matched on (slot, pubkey, amount, withdrawal_credentials). rows must be ordered
// by (slot_number, slot_index), i.e. in inclusion order. Entries that are not flagged, or have
// no matching deposit, get a nil index.
func assignDepositIndexesBySlot(queue []*electra.PendingDeposit, resolveBySlot []bool, rows []*dbtypes.Deposit) []*uint64 {
	indexes := make([]*uint64, len(queue))

	depositKey := func(slot, amount uint64, pubkey, wdcreds []byte) string {
		return fmt.Sprintf("%d-%x-%d-%x", slot, pubkey, amount, wdcreds)
	}

	indexesByKey := make(map[string][]uint64, len(rows))
	for _, row := range rows {
		if row.Index == nil {
			continue
		}
		key := depositKey(row.SlotNumber, row.Amount, row.PublicKey, row.WithdrawalCredentials)
		indexesByKey[key] = append(indexesByKey[key], *row.Index)
	}

	// Walk back to front and hand out the highest index first: the chain drains the queue from
	// the front in index order, so what a slot still has queued is its tail. Front-to-back
	// assignment would give the queue's head slot - the only partially drained one - the
	// indexes of deposits that were already applied, and with them the wrong transactions.
	for idx := len(resolveBySlot) - 1; idx >= 0; idx-- {
		if !resolveBySlot[idx] {
			continue
		}

		deposit := queue[idx]
		key := depositKey(uint64(deposit.Slot), uint64(deposit.Amount), deposit.Pubkey[:], deposit.WithdrawalCredentials)
		candidates := indexesByKey[key]
		if len(candidates) == 0 {
			continue
		}

		depositIndexCopy := candidates[len(candidates)-1]
		indexesByKey[key] = candidates[:len(candidates)-1]
		indexes[idx] = &depositIndexCopy
	}

	return indexes
}

// isSyntheticPendingDeposit reports whether a pending deposit was synthesized during
// state transition (queue_excess_active_balance, e.g. a 0x01->0x02 compounding switch)
// rather than created from an EL deposit. Such deposits have no corresponding EL deposit
// index.
//
// The spec uses two markers together: the G2 point-at-infinity signature as a placeholder
// "and GENESIS_SLOT to distinguish from a pending deposit request"
// (specs/electra/beacon-chain.md, queue_excess_active_balance). Both are required — the
// deposit contract happily accepts a real deposit carrying the point-at-infinity signature,
// and treating those as synthetic would drop their EL index and transaction link.
func isSyntheticPendingDeposit(deposit *electra.PendingDeposit) bool {
	if deposit.Slot != 0 {
		return false
	}
	if deposit.Signature[0] != 0xc0 {
		return false
	}
	for _, b := range deposit.Signature[1:] {
		if b != 0 {
			return false
		}
	}
	return true
}

// getRecentIncludedDeposits returns the most recent included deposit — the anchor used to
// align EL deposit indexes to the pending_deposits queue.
//
// Post-Gloas (EIP-8282) builder deposits arrive via the dedicated builder deposit contract
// and never appear in the regular deposit stream, so every included regular deposit (any
// credential type, including 0xB0) enters the pending_deposits queue and is a valid anchor;
// the EL deposit index sequence stays contiguous with the queue.
func (bs *ChainService) getRecentIncludedDeposits(ctx context.Context, headRoot phase0.Root) *dbtypes.Deposit {
	headBlock := bs.beaconIndexer.GetBlockByRoot(headRoot)
	if headBlock == nil {
		return nil
	}

	canonicalForkIds := bs.beaconIndexer.GetParentForkIds(headBlock.GetForkId())
	canonicalForkIdsUint64 := make([]uint64, len(canonicalForkIds))
	for idx, forkId := range canonicalForkIds {
		canonicalForkIdsUint64[idx] = uint64(forkId)
	}

	chainState := bs.consensusPool.GetChainState()
	_, prunedEpoch := bs.beaconIndexer.GetBlockCacheState()
	idxMinSlot := chainState.EpochToSlot(prunedEpoch)

	// load most recent objects from indexer cache
	var lastQueued *dbtypes.Deposit
	depositIndexCache := make(map[phase0.Root]uint64)
	for slotIdx := idxMinSlot; slotIdx <= headBlock.Slot; slotIdx++ {
		blocks := bs.beaconIndexer.GetBlocksBySlot(phase0.Slot(uint64(slotIdx)))
		for bidx := 0; bidx < len(blocks); bidx++ {
			block := blocks[bidx]
			isCanonical := slices.Contains(canonicalForkIds, block.GetForkId())
			if !isCanonical {
				continue
			}

			// resolve the first deposit index of this block from its parent epoch stats
			var firstDepositIndex uint64
			var hasFirstDepositIndex bool
			parentRoot := block.GetParentRoot()
			if parentRoot != nil {
				firstDepositIndex, hasFirstDepositIndex = depositIndexCache[*parentRoot]
				if !hasFirstDepositIndex {
					epochStats := bs.beaconIndexer.GetEpochStatsByBlockRoot(chainState.EpochOfSlot(block.Slot), *parentRoot)
					if epochStats != nil {
						epochStatsParentRoot := epochStats.GetDependentRoot()
						if bytes.Equal(epochStatsParentRoot[:], parentRoot[:]) {
							if values := epochStats.GetValues(false); values != nil {
								hasFirstDepositIndex = true
								firstDepositIndex = values.FirstDepositIndex
							}
						}
					}
				}
			}

			var deposits []*dbtypes.Deposit
			if hasFirstDepositIndex {
				depositIndex := firstDepositIndex
				deposits = block.GetDbDeposits(bs.beaconIndexer, &depositIndex, isCanonical)
				depositIndexCache[block.Root] = depositIndex
			} else {
				deposits = block.GetDbDeposits(bs.beaconIndexer, nil, isCanonical)
			}

			// Every included regular deposit enters the queue and is a valid anchor; the
			// most recent one wins.
			for _, deposit := range deposits {
				lastQueued = deposit
			}
		}
	}

	if lastQueued == nil {
		// no included deposit in cache, fall back to the last canonical one in the db
		dbDeposits, _, err := db.GetDepositsFiltered(ctx, 0, 1, canonicalForkIdsUint64, &dbtypes.DepositFilter{
			WithOrphaned: 0,
		}, nil)
		if err != nil {
			logrus.Warnf("ChainService.getRecentIncludedDeposits error: %v", err)
		} else if len(dbDeposits) > 0 {
			lastQueued = &dbDeposits[0].Deposit
		}
	}

	return lastQueued
}

type QueuedDepositFilter struct {
	MinIndex          uint64
	MaxIndex          uint64
	NoIndex           bool
	PublicKey         []byte
	WithdrawalAddress []byte
	WithdrawalCreds   []byte
	MinAmount         uint64
	MaxAmount         uint64
}

func (bs *ChainService) GetFilteredQueuedDeposits(ctx context.Context, filter *QueuedDepositFilter) []*IndexedDepositQueueEntry {
	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return nil
	}

	queue := bs.GetIndexedDepositQueue(ctx, canonicalHead)
	if queue == nil {
		return nil
	}

	// Filter queue entries based on criteria
	filteredQueue := make([]*IndexedDepositQueueEntry, 0)
	for _, entry := range queue.Queue {
		publicKey := entry.PublicKey()
		if filter.MinIndex > 0 && (entry.DepositIndex == nil || *entry.DepositIndex < filter.MinIndex) {
			continue
		}
		if filter.MaxIndex > 0 && (entry.DepositIndex == nil || *entry.DepositIndex > filter.MaxIndex) {
			continue
		}
		if filter.NoIndex && entry.DepositIndex != nil {
			continue
		}
		if len(filter.PublicKey) > 0 && !bytes.Equal(filter.PublicKey, publicKey[:]) {
			continue
		}
		if len(filter.WithdrawalAddress) > 0 {
			if entry.ValidatorDeposit != nil {
				if !bytes.Equal(entry.ValidatorDeposit.ExecutionAddress[:], filter.WithdrawalAddress) {
					continue
				}
			} else {
				creds := entry.WithdrawalCredentials()
				if len(creds) != 32 || (creds[0] != 0x01 && creds[0] != 0x02) || !bytes.Equal(creds[12:], filter.WithdrawalAddress) {
					continue
				}
			}
		}
		if len(filter.WithdrawalCreds) > 0 && !bytes.Equal(entry.WithdrawalCredentials(), filter.WithdrawalCreds) {
			continue
		}
		if filter.MinAmount > 0 && uint64(entry.Amount()) < filter.MinAmount {
			continue
		}
		if filter.MaxAmount > 0 && uint64(entry.Amount()) > filter.MaxAmount {
			continue
		}

		filteredQueue = append(filteredQueue, entry)
	}

	return filteredQueue
}
