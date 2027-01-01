package services

import (
	"bytes"
	"context"
	"math"
	"sort"
	"time"

	"github.com/ethpandaops/dora/types"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon/depositsig"
)

// builderWithdrawalCredType is BUILDER_WITHDRAWAL_PREFIX (Gloas/EIP-8282): the 0xB0 withdrawal
// credential prefix that marks a deposit as a builder deposit, onboarded as a builder at the Gloas
// fork transition (onboard_builders_from_pending_deposits).
const builderWithdrawalCredType uint8 = 0xB0

// isBuilderCredential reports whether the withdrawal credentials use the builder prefix (0xB0).
func isBuilderCredential(wc []byte) bool {
	return len(wc) > 0 && wc[0] == builderWithdrawalCredType
}

// projectionFetchCap bounds how many builder-credential deposits the projection enumerates.
//
// The onboarding simulation is sequential and only produces the right new-builder/top-up
// classification if it starts at the very first builder deposit, so the window is anchored at
// the OLDEST deposit and the newest ones are dropped when the cap is hit (which sets
// Truncated). Anchoring at the newest instead starts the simulation mid-stream and shifts the
// whole list by one on every new deposit.
const projectionFetchCap = 100000

// ProjectedBuilderDeposit is one builder-credential (0xB0) deposit on chain together with its
// projected fate at the upcoming Gloas fork transition. When none of the fate flags is set the
// deposit is projected to be onboarded as a builder (Result distinguishes new vs top-up).
type ProjectedBuilderDeposit struct {
	Deposit *dbtypes.DepositWithTx

	// Result is the onboarding outcome (dbtypes.BuilderDepositRequestResult*): NewBuilder, TopUp, or
	// InvalidSignature. Left Unknown for deposits that never reach onboarding (too early / kept).
	Result uint8

	// EstimateEpoch is the projected epoch the deposit is processed (0 = unknown).
	EstimateEpoch phase0.Epoch

	// ProjectedBuilderIndex is the builder index this deposit registers or tops up at the fork.
	// Onboarding assigns indexes in queue order starting at 0, before the builder deposit
	// contract queue is dequeued, so these are the lowest indexes on the chain. Unset for
	// deposits that never become a builder.
	ProjectedBuilderIndex    uint64
	HasProjectedBuilderIndex bool

	// Fate flags (at most one set; none set => onboarded as a builder):
	TooEarly         bool // processed before the fork -> becomes a regular validator, not a builder
	AlreadyProcessed bool // refinement of TooEarly: already applied (vs projected to apply before fork)
	KeptAsValidator  bool // invalid signature, pubkey is a validator -> applied as a validator top-up
	InvalidSignature bool // invalid proof-of-possession, no such validator -> dropped at onboarding

	// Queue cross-check (the queue lags up to an epoch, so recent deposits may be unqueued).
	IsQueued bool
	QueuePos uint64
}

// Onboarded reports whether the deposit is projected to be onboarded as a builder at the fork.
func (d *ProjectedBuilderDeposit) Onboarded() bool {
	return !d.TooEarly && !d.KeptAsValidator && !d.InvalidSignature
}

// BuilderOnboardingProjection is the projected outcome, computed pre-Gloas, of the one-time builder
// onboarding at the Gloas fork transition. Its primary data source is the on-chain builder-credential
// deposits (so deposits made in the epoch before the fork — not yet reflected in the once-per-epoch
// queue snapshot — and already-applied deposits are both covered); the pending deposit queue is used
// only to cross-check queue position and the churn-based processing estimate. It is an estimate: a
// snapshot of current deposits and churn that does not model future deposits.
type BuilderOnboardingProjection struct {
	GloasForkEpoch phase0.Epoch
	GloasForkTime  time.Time

	// Deposits holds every (canonical) builder-credential deposit on chain, in deposit-index order,
	// each annotated with its projected fate.
	Deposits []*ProjectedBuilderDeposit

	OnboardedNewCount   uint64
	OnboardedTopUpCount uint64

	// NextBuilderIndex is the first builder index that onboarding does NOT take, i.e. where the
	// builder deposit contract queue continues once it starts dequeuing after the fork.
	NextBuilderIndex uint64

	TooEarlyCount         uint64
	InvalidSignatureCount uint64
	KeptAsValidatorCount  uint64

	// QueueEstimation is the epoch the current queue fully drains (0 = unknown / empty); and a
	// secondary stat: all queued deposits (any credentials) processed before the fork epoch.
	QueueEstimation               phase0.Epoch
	TotalQueueProcessedBeforeFork uint64

	// HasSafetyEstimate / DepositSafe answer "is it safe to deposit right now". DepositSafe is true
	// when a deposit submitted now would still be queued at the fork (and so onboarded as a builder);
	// when false the queue is too short and it would be processed as a validator before the fork.
	HasSafetyEstimate       bool
	DepositSafe             bool
	NewDepositEstimateEpoch phase0.Epoch
	NewDepositEstimateTime  time.Time

	// Truncated reports that the deposit enumeration hit projectionFetchCap (some deposits omitted).
	Truncated bool
}

// GetBuilderOnboardingProjection projects the builders that would be onboarded at the Gloas fork
// transition from the builder-credential deposits made before the fork. It returns nil when Gloas is
// not scheduled (no finite fork epoch) or the chain head/queue cannot be resolved. It is meant for
// the builder deposits page before the fork, where the real builder_deposits table is still empty.
//
// It enumerates every 0xB0-credential deposit and classifies each: deposits already applied or that
// the churn queue would process before the fork become regular validators ("too early"); the rest
// register builders (or top up earlier ones); one with an invalid proof-of-possession stays as a
// validator top-up when its pubkey is a validator and is dropped otherwise — mirroring
// onboard_builders_from_pending_deposits over the deposits that survive to the fork.
func (bs *ChainService) GetBuilderOnboardingProjection(ctx context.Context) *BuilderOnboardingProjection {
	chainState := bs.consensusPool.GetChainState()
	specs := chainState.GetSpecs()
	if specs == nil || specs.GloasForkEpoch == nil || *specs.GloasForkEpoch == math.MaxUint64 {
		return nil
	}
	gloasForkEpoch := phase0.Epoch(*specs.GloasForkEpoch)

	canonicalHead := bs.beaconIndexer.GetCanonicalHead(nil)
	if canonicalHead == nil {
		return nil
	}
	indexedQueue := bs.GetIndexedDepositQueue(ctx, canonicalHead)
	if indexedQueue == nil {
		return nil
	}

	proj := &BuilderOnboardingProjection{
		GloasForkEpoch:  gloasForkEpoch,
		GloasForkTime:   chainState.EpochToTime(gloasForkEpoch),
		QueueEstimation: indexedQueue.QueueEstimation,
	}

	// remainsAtFork reports whether a queue entry survives process_pending_deposits up to the fork
	// epoch (EpochEstimate == 0 means unknown — postponed without estimate or no active balance —
	// and is treated as remaining, sitting at the back of the queue).
	remainsAtFork := func(epoch phase0.Epoch) bool {
		return epoch == 0 || epoch >= gloasForkEpoch
	}

	pendingByIndex := make(map[uint64]*IndexedDepositQueueEntry, len(indexedQueue.Queue))
	for _, entry := range indexedQueue.Queue {
		if entry.DepositIndex != nil {
			pendingByIndex[*entry.DepositIndex] = entry
		}
		if !remainsAtFork(entry.EpochEstimate) {
			proj.TotalQueueProcessedBeforeFork++
		}
	}

	anchorIndex, hasAnchor := uint64(0), indexedQueue.LastIncludedDepositIndex != nil
	if hasAnchor {
		anchorIndex = *indexedQueue.LastIncludedDepositIndex
	}

	// tailEstimate is the projected processing epoch of a deposit appended to the tail right now —
	// used both for deposits made after the queue snapshot and for the deposit-safety indicator.
	depositAmount := phase0.Gwei(specs.MinActivationBalance)
	if depositAmount == 0 {
		depositAmount = phase0.Gwei(specs.MaxEffectiveBalance)
	}
	tailEstimate := indexedQueue.EstimateAppendedDepositEpoch(depositAmount)

	// Primary source: every builder-credential (0xB0) deposit on chain (cache + DB merge). The
	// credential-type filter lives on the tx filter (both the cache and DB paths apply it there).
	depositFilter := &dbtypes.DepositFilter{
		WithOrphaned: 1,
	}
	txFilter := &dbtypes.DepositTxFilter{
		WithValid:           1, // no signature-validity filter — invalid sigs are a classified outcome
		WithdrawalCredTypes: []uint8{builderWithdrawalCredType},
	}
	// The result set is ordered newest-first, so the oldest deposits sit at the end: resolve the
	// total first and page to the tail, keeping the simulation anchored at the first deposit.
	_, totalDeposits := bs.GetDepositOperationsByFilter(ctx, depositFilter, txFilter, 0, 1)
	fetchOffset := uint64(0)
	if totalDeposits > projectionFetchCap {
		fetchOffset = totalDeposits - projectionFetchCap
		proj.Truncated = true
		bs.logger.Warnf("builder onboarding projection truncated: %v of %v builder deposits enumerated", projectionFetchCap, totalDeposits)
	}

	deposits, _ := bs.GetDepositOperationsByFilter(ctx, depositFilter, txFilter, fetchOffset, projectionFetchCap)

	// Process in deposit-index order (= queue / processing order); unresolved-index deposits (very
	// recent) sort last.
	sort.SliceStable(deposits, func(i, j int) bool {
		return depositIndexOrMax(deposits[i]) < depositIndexOrMax(deposits[j])
	})

	// The validator deposits that keep a same-pubkey builder deposit out of the registry can only
	// be judged once the builder pubkeys are known, since resolving whether a pre-fork deposit
	// actually registers a validator needs a signature lookup (see validatorDepositsInQueue).
	validatorDeposits := bs.collectValidatorDepositsInQueue(ctx, indexedQueue, deposits, remainsAtFork, specs.GenesisForkVersion)

	isExistingValidator := func(pubkey types.PubKey) bool {
		idx, found := bs.beaconIndexer.GetValidatorIndexByPubkey(pubkey)
		return found && !bs.IsProjectedValidatorIndex(idx)
	}

	// pubkeys onboarded as new builders so far, mapped to the builder index they took
	acceptedBuilderIndexes := make(map[types.PubKey]uint64)
	nextBuilderIndex := uint64(0)
	validatorFromDeposit := make(map[types.PubKey]bool) // pubkeys turned into validators by an earlier too-early deposit
	for _, dep := range deposits {
		if dep.Orphaned || !isBuilderCredential(dep.WithdrawalCredentials) {
			continue
		}

		var pubkey types.PubKey
		copy(pubkey[:], dep.PublicKey)

		pd := &ProjectedBuilderDeposit{Deposit: dep}

		var queueEntry *IndexedDepositQueueEntry
		if dep.Index != nil {
			if qe, ok := pendingByIndex[*dep.Index]; ok {
				queueEntry = qe
				pd.IsQueued = true
				pd.QueuePos = qe.QueuePos
			}
		}

		// Determine the processing fate: still pending at the fork, already applied, or processed
		// before the fork by the churn queue.
		var remains, afterSnapshot bool
		switch {
		case queueEntry != nil:
			pd.EstimateEpoch = queueEntry.EpochEstimate
			remains = remainsAtFork(queueEntry.EpochEstimate)
		case dep.Index == nil || !hasAnchor || *dep.Index > anchorIndex:
			// included after the queue snapshot (recent) — still pending; estimate via the tail.
			pd.EstimateEpoch = tailEstimate
			remains = remainsAtFork(tailEstimate)
			afterSnapshot = true
		default:
			// included by the snapshot but absent from the queue — already applied as a validator.
			pd.AlreadyProcessed = true
			remains = false
		}

		validSig := bs.builderDepositSignatureIsValid(ctx, dep, queueEntry, afterSnapshot, specs.GenesisForkVersion)

		if !remains {
			pd.TooEarly = true
			proj.TooEarlyCount++
			// only a deposit with a valid proof-of-possession, or a top-up of one, registers
			// the validator
			if validSig || isTopUpDeposit(dep) {
				validatorFromDeposit[pubkey] = true
			}
			proj.Deposits = append(proj.Deposits, pd)
			continue
		}

		// Remains at the fork — onboarding selection (sequential, mirrors onboarding).
		builderIndex, isAcceptedBuilder := acceptedBuilderIndexes[pubkey]

		switch {
		case isAcceptedBuilder:
			pd.Result = dbtypes.BuilderDepositRequestResultTopUp
			pd.ProjectedBuilderIndex = builderIndex
			pd.HasProjectedBuilderIndex = true
			proj.OnboardedTopUpCount++
		case validSig:
			pd.Result = dbtypes.BuilderDepositRequestResultNewBuilder
			pd.ProjectedBuilderIndex = nextBuilderIndex
			pd.HasProjectedBuilderIndex = true
			acceptedBuilderIndexes[pubkey] = nextBuilderIndex
			nextBuilderIndex++
			proj.OnboardedNewCount++
		case isExistingValidator(pubkey) || validatorFromDeposit[pubkey] || validatorDeposits.keeps(pd):
			pd.KeptAsValidator = true
			proj.KeptAsValidatorCount++
		default:
			pd.InvalidSignature = true
			pd.Result = dbtypes.BuilderDepositRequestResultInvalidSignature
			proj.InvalidSignatureCount++
		}

		proj.Deposits = append(proj.Deposits, pd)
	}

	proj.NextBuilderIndex = nextBuilderIndex

	if tailEstimate > 0 {
		proj.HasSafetyEstimate = true
		proj.NewDepositEstimateEpoch = tailEstimate
		proj.NewDepositEstimateTime = chainState.EpochToTime(tailEstimate)
		proj.DepositSafe = tailEstimate >= gloasForkEpoch
	}

	return proj
}

// depositIndexOrMax returns the deposit's EL index, or MaxUint64 when it is unresolved (so such
// deposits sort to the end).
func depositIndexOrMax(dep *dbtypes.DepositWithTx) uint64 {
	if dep.Index != nil {
		return *dep.Index
	}
	return math.MaxUint64
}

// validatorDepositsInQueue tracks the pending validator (non-builder) deposits that keep a
// same-pubkey builder deposit with an invalid signature queued as a validator top-up.
// Mirrors the validator checks of onboard_builders_from_pending_deposits.
type validatorDepositsInQueue struct {
	// appliedBeforeFork are pubkeys that become validators before the fork.
	appliedBeforeFork map[types.PubKey]bool

	// firstKeptPos is the queue position of the earliest validly signed validator deposit that
	// is still queued at the fork, per pubkey.
	firstKeptPos map[types.PubKey]uint64
}

func newValidatorDepositsInQueue() *validatorDepositsInQueue {
	return &validatorDepositsInQueue{
		appliedBeforeFork: make(map[types.PubKey]bool),
		firstKeptPos:      make(map[types.PubKey]uint64),
	}
}

// add records a queue entry. remains says whether it is still queued at the fork, validSignature
// whether its proof-of-possession is valid. Builder-credential deposits are ignored.
func (v *validatorDepositsInQueue) add(entry *IndexedDepositQueueEntry, remains, validSignature bool) {
	if entry.PendingDeposit == nil || isBuilderCredential(entry.PendingDeposit.WithdrawalCredentials) || !validSignature {
		return
	}

	pubkey := entry.PendingDeposit.Pubkey

	if !remains {
		v.appliedBeforeFork[types.PubKey(pubkey)] = true
		return
	}

	if pos, seen := v.firstKeptPos[types.PubKey(pubkey)]; !seen || entry.QueuePos < pos {
		v.firstKeptPos[types.PubKey(pubkey)] = entry.QueuePos
	}
}

// depositSignatureIsValid reads the indexer's proof-of-possession verdict: 1 is a verified
// signature and 2 a top-up of a pubkey that already had one.
func depositSignatureIsValid(validSignature *uint8) bool {
	return validSignature != nil && (*validSignature == 1 || *validSignature == 2)
}

// isTopUpDeposit reports whether the indexer marked the deposit as a top-up, whose own
// signature it did not verify.
func isTopUpDeposit(dep *dbtypes.DepositWithTx) bool {
	return dep.ValidSignature != nil && *dep.ValidSignature == 2
}

// builderDepositSignatureIsValid reports whether the deposit's own proof-of-possession is valid.
// The indexer's verdict is used when it verified the signature; a top-up or an unindexed deposit
// is verified directly. A deposit whose signature cannot be found counts as invalid.
func (bs *ChainService) builderDepositSignatureIsValid(
	ctx context.Context,
	dep *dbtypes.DepositWithTx,
	queueEntry *IndexedDepositQueueEntry,
	afterSnapshot bool,
	genesisForkVersion phase0.Version,
) bool {
	if dep.ValidSignature != nil && !isTopUpDeposit(dep) {
		return *dep.ValidSignature == 1
	}

	// The pending deposit queue carries the signature of every deposit that is still queued,
	// however long ago it was made.
	if queueEntry != nil && queueEntry.PendingDeposit != nil {
		return verifyDepositSignature(dep, queueEntry.PendingDeposit.Signature, genesisForkVersion)
	}

	// A deposit included after the queue snapshot is not in the queue yet; it sits in a block of
	// the current epoch, which the block cache still holds.
	if afterSnapshot {
		if signature, found := bs.getRecentDepositSignature(ctx, dep); found {
			return verifyDepositSignature(dep, signature, genesisForkVersion)
		}
	}

	return false
}

// verifyDepositSignature checks the deposit's proof-of-possession under DOMAIN_DEPOSIT.
func verifyDepositSignature(
	dep *dbtypes.DepositWithTx,
	signature phase0.BLSSignature,
	genesisForkVersion phase0.Version,
) bool {
	if len(dep.PublicKey) != len(types.PubKey{}) || len(dep.WithdrawalCredentials) != 32 {
		return false
	}

	return depositsig.Valid(
		phase0.BLSPubKey(dep.PublicKey),
		dep.WithdrawalCredentials,
		phase0.Gwei(dep.Amount),
		signature,
		depositsig.Domain(genesisForkVersion),
	)
}

// getRecentDepositSignature reads the signature of a deposit that is not in the pending queue
// snapshot yet from the deposit request in the cached block that included it. It only consults
// the in-memory block cache, so it finds nothing for blocks that have left it.
func (bs *ChainService) getRecentDepositSignature(
	ctx context.Context,
	dep *dbtypes.DepositWithTx,
) (phase0.BLSSignature, bool) {
	if len(dep.SlotRoot) != len(phase0.Root{}) {
		return phase0.BLSSignature{}, false
	}

	block := bs.beaconIndexer.GetBlockByRoot(phase0.Root(dep.SlotRoot))
	if block == nil {
		return phase0.BLSSignature{}, false
	}

	blockBody := block.GetBlock(ctx)
	if blockBody == nil || blockBody.Message == nil || blockBody.Message.Body == nil {
		return phase0.BLSSignature{}, false
	}

	requests := blockBody.Message.Body.ExecutionRequests
	if requests == nil || dep.SlotIndex >= uint64(len(requests.Deposits)) {
		return phase0.BLSSignature{}, false
	}

	request := requests.Deposits[dep.SlotIndex]
	if request == nil || !bytes.Equal(request.Pubkey[:], dep.PublicKey) {
		return phase0.BLSSignature{}, false
	}

	return request.Signature, true
}

// collectValidatorDepositsInQueue builds the tracker for a projection run, restricted to the
// pubkeys that have a builder deposit. A deposit applied before the fork takes the indexer's
// verdict; one still queued at the fork has its signature verified directly.
func (bs *ChainService) collectValidatorDepositsInQueue(
	ctx context.Context,
	indexedQueue *IndexedDepositQueue,
	builderDeposits []*dbtypes.DepositWithTx,
	remainsAtFork func(phase0.Epoch) bool,
	genesisForkVersion phase0.Version,
) *validatorDepositsInQueue {
	builderPubkeys := make(map[types.PubKey]bool, len(builderDeposits))
	for _, dep := range builderDeposits {
		pubkey := types.PubKey{}
		copy(pubkey[:], dep.PublicKey)
		builderPubkeys[pubkey] = true
	}

	lookup := make([]uint64, 0)
	for _, entry := range indexedQueue.Queue {
		if entry.DepositIndex == nil || remainsAtFork(entry.EpochEstimate) {
			continue
		}
		if entry.PendingDeposit == nil || isBuilderCredential(entry.PendingDeposit.WithdrawalCredentials) {
			continue
		}
		if builderPubkeys[types.PubKey(entry.PendingDeposit.Pubkey)] {
			lookup = append(lookup, *entry.DepositIndex)
		}
	}

	validity := make(map[uint64]bool, len(lookup))
	for _, depositTx := range db.GetDepositTxsByIndexes(ctx, lookup) {
		validSignature := depositTx.ValidSignature
		validity[depositTx.Index] = depositSignatureIsValid(&validSignature)
	}

	depositDomain := depositsig.Domain(genesisForkVersion)

	validatorDeposits := newValidatorDepositsInQueue()
	for _, entry := range indexedQueue.Queue {
		deposit := entry.PendingDeposit
		if isBuilderCredential(deposit.WithdrawalCredentials) || !builderPubkeys[types.PubKey(deposit.Pubkey)] {
			continue
		}

		remains := remainsAtFork(entry.EpochEstimate)

		validSignature := false
		if remains {
			validSignature = depositsig.Valid(deposit.Pubkey, deposit.WithdrawalCredentials, deposit.Amount, deposit.Signature, depositDomain)
		} else if entry.DepositIndex != nil {
			validSignature = validity[*entry.DepositIndex]
		}

		validatorDeposits.add(entry, remains, validSignature)
	}

	return validatorDeposits
}

// keeps reports whether a validator deposit keeps this builder deposit in the pending queue
// when its own signature is invalid.
func (v *validatorDepositsInQueue) keeps(deposit *ProjectedBuilderDeposit) bool {
	pubkey := types.PubKey{}
	copy(pubkey[:], deposit.Deposit.PublicKey)

	if v.appliedBeforeFork[pubkey] {
		return true
	}

	pos, queued := v.firstKeptPos[pubkey]
	if !queued {
		return false
	}

	// a deposit that is not in the queue snapshot was included after it, so it sits behind
	// everything the snapshot holds
	return !deposit.IsQueued || pos < deposit.QueuePos
}
