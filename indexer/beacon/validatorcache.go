package beacon

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc64"
	"math"
	"sync"
	"time"

	"github.com/ethpandaops/dora/types"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/utils"
	v1 "github.com/ethpandaops/go-eth2-client/api/v1"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
)

var crc64Table = crc64.MakeTable(crc64.ISO)

// Validator status flag constants representing different validator states
const (
	ValidatorStatusEligible    uint16 = 1 << iota // Validator is eligible for activation
	ValidatorStatusPending                        // Validator is pending activation
	ValidatorStatusExited                         // Validator has exited
	ValidatorStatusSlashed                        // Validator has been slashed
	ValidatorStatusHasAddress                     // Validator has withdrawal credentials set to 0x01 or 0x02
	ValidatorStatusCompounding                    // Validator is set to compound rewards (0x02)
)

// validatorCache manages the in-memory cache of validator states and handles updates
type validatorCache struct {
	indexer                  *Indexer
	valsetCache              []*validatorEntry // cache for validators
	cacheMutex               sync.RWMutex      // mutex to protect valsetCache for concurrent access
	lastFinalized            phase0.Epoch      // last finalized epoch
	lastFinalizedActiveCount uint64
	triggerDbUpdate          chan bool

	// projectedPubkeys maps the pubkeys of the validators projected from the pending_deposits
	// queue to their estimated index. It is replaced wholesale on every set update, so a
	// projection that disappears (or moves) can never leave a stale mapping behind — unlike
	// the persistent pubkeyCache, which projections must never be written to.
	projectedPubkeys map[types.PubKey]phase0.ValidatorIndex
}

// validatorEntryProjected marks an entry whose finalValidator is a placeholder for a validator
// the chain has not created yet, derived from the pending_deposits queue. Such entries
// deliberately carry no diffs, must never be promoted by setFinalizedEpoch and must never reach
// the validators table: their index is an estimate that shifts as the queue drains.
//
// The flag rides in the padding after statusFlags rather than in a second validator pointer -
// the cache holds one entry per validator, so an extra word costs megabytes on a large chain.
const validatorEntryProjected uint8 = 1 << 0

// validatorEntry represents a single validator's state in the cache
type validatorEntry struct {
	validatorDiffs []*validatorDiff
	finalChecksum  uint64
	finalValidator *all.Validator
	activeData     *ValidatorData
	statusFlags    uint16
	entryFlags     uint8
}

// isProjected reports whether finalValidator holds a projection rather than a finalized
// on-chain validator.
func (e *validatorEntry) isProjected() bool {
	return e.entryFlags&validatorEntryProjected != 0
}

// latestPubkey returns the pubkey of the most recently known state for this entry
// (finalized value if present, otherwise the newest diff). Returns false if the entry
// has no known validator value yet.
func (e *validatorEntry) latestPubkey() (types.PubKey, bool) {
	if n := len(e.validatorDiffs); n > 0 {
		return types.ValidatorKey(e.validatorDiffs[n-1].validator), true
	}
	if e.finalValidator != nil {
		return types.ValidatorKey(e.finalValidator), true
	}
	return types.PubKey{}, false
}

// ValidatorData contains the essential validator state information for active validators
type ValidatorData struct {
	ActivationEligibilityEpoch phase0.Epoch
	ActivationEpoch            phase0.Epoch
	ExitEpoch                  phase0.Epoch
	EffectiveBalanceEth        uint32
}

// validatorDiff represents an updated validator entry in the validator set cache.
type validatorDiff struct {
	epoch         phase0.Epoch
	dependentRoot phase0.Root
	validator     *all.Validator
}

// newValidatorCache initializes a new validator cache instance and starts the persist loop
func newValidatorCache(indexer *Indexer) *validatorCache {
	cache := &validatorCache{
		indexer:         indexer,
		triggerDbUpdate: make(chan bool, 1),
	}

	go cache.runPersistLoop()

	return cache
}

// EffectiveBalance returns the effective balance of the validator.
func (v *ValidatorData) EffectiveBalance() phase0.Gwei {
	return phase0.Gwei(v.EffectiveBalanceEth) * EtherGweiFactor
}

// updateValidatorSet processes validator set updates and maintains the cache state
// Parameters:
//   - slot: The slot number for this update
//   - dependentRoot: The dependent root hash for this update
//   - validators: Full validator set for this epoch, optionally extended with
//     validators projected from the pending_deposits queue (those carry a zero
//     effective balance and unset activation-eligibility epoch)
//   - realCount: number of entries in validators that are actually on chain; everything
//     from this index on is a projection and is cached separately (never diffed, never
//     finalized, never persisted, never written to the pubkey cache)
func (cache *validatorCache) updateValidatorSet(slot phase0.Slot, dependentRoot phase0.Root, validators []*all.Validator, realCount int) {
	chainState := cache.indexer.consensusPool.GetChainState()
	epoch := chainState.EpochOfSlot(slot)
	currentEpoch := chainState.CurrentEpoch()
	finalizedEpoch, finalizedRoot := chainState.GetFinalizedCheckpoint()
	cutOffEpoch := phase0.Epoch(0)
	if currentEpoch > phase0.Epoch(cache.indexer.inMemoryEpochs) {
		cutOffEpoch = currentEpoch - phase0.Epoch(cache.indexer.inMemoryEpochs)
	}
	if cutOffEpoch > finalizedEpoch {
		cutOffEpoch = finalizedEpoch
	}

	if epoch < cutOffEpoch {
		// ignore old validator set
		cache.indexer.logger.Infof("ignoring old validator set update for epoch %d", epoch)
		return
	}

	isFinalizedValidatorSet := false
	if slot == 0 {
		isFinalizedValidatorSet = true // genesis
	} else if epoch <= finalizedEpoch {
		finalizedBlock := cache.indexer.blockCache.getBlockByRoot(finalizedRoot)
		if finalizedBlock != nil {
			finalizedDependentBlock := cache.indexer.blockCache.getDependentBlock(chainState, finalizedBlock, nil)
			if finalizedDependentBlock != nil && bytes.Equal(finalizedDependentBlock.Root[:], dependentRoot[:]) {
				isFinalizedValidatorSet = true
			}
		}
	}

	cache.cacheMutex.Lock()
	defer cache.cacheMutex.Unlock()

	t1 := time.Now()

	if len(cache.valsetCache) < len(validators) {
		if len(validators) > cap(cache.valsetCache) {
			newCache := make([]*validatorEntry, len(validators), len(validators)+1000)
			copy(newCache, cache.valsetCache)
			cache.valsetCache = newCache
		} else {
			cache.valsetCache = cache.valsetCache[:len(validators)]
		}
	} else if len(cache.valsetCache) > len(validators) {
		// The validator set shrank. Real validators only ever grow, so every entry beyond
		// the new length is a projected (pending-deposit) validator that is no longer
		// projected — e.g. builder deposits that get onboarded as builders at the Gloas
		// fork, or a projection that simply produced fewer entries than a previous one.
		// Drop the excess so stale projected validators don't linger in the set (and point
		// past the balances array); their pubkey mappings live in projectedPubkeys, which
		// is replaced below, so nothing dangles.
		for i := len(validators); i < len(cache.valsetCache); i++ {
			cache.valsetCache[i] = nil
		}
		cache.valsetCache = cache.valsetCache[:len(validators)]
	}

	// Rebuilt from scratch on every update: a projected index is an estimate that shifts as
	// the queue ahead of it drains, so a mapping must never outlive the update that made it.
	projectedPubkeys := make(map[types.PubKey]phase0.ValidatorIndex, len(validators)-min(realCount, len(validators)))

	isParentMap := map[phase0.Root]bool{}
	isAheadMap := map[phase0.Root]bool{}
	updatedCount := uint64(0)

	for i := range validators {
		if i >= realCount {
			// Projected validator: cached for display only, kept out of the diff/finalization
			// machinery entirely.
			cachedValidator := cache.valsetCache[i]
			if cachedValidator == nil {
				cachedValidator = &validatorEntry{}
				cache.valsetCache[i] = cachedValidator
			}

			cachedValidator.finalValidator = validators[i]
			cachedValidator.entryFlags |= validatorEntryProjected
			cachedValidator.statusFlags = GetValidatorStatusFlags(validators[i])
			projectedPubkeys[types.ValidatorKey(validators[i])] = phase0.ValidatorIndex(i)

			continue
		}

		var parentChecksum uint64
		var parentValidator *all.Validator
		parentEpoch := phase0.Epoch(0)

		aheadDiffIdx := 0
		foundAhead := false
		aheadEpoch := phase0.Epoch(math.MaxInt64)

		cachedValidator := cache.valsetCache[i]
		if cachedValidator == nil {
			cachedValidator = &validatorEntry{}
			cache.valsetCache[i] = cachedValidator

			cache.indexer.pubkeyCache.Add(types.ValidatorKey(validators[i]), phase0.ValidatorIndex(i))
		} else {
			if cachedValidator.isProjected() {
				// The chain caught up with a projection: this index is now occupied by a real
				// validator, so the placeholder goes away (and with it the checksum derived from
				// it, which must not be mistaken for a finalized parent state) and the pubkey
				// becomes a permanent mapping. Losing that mapping here would leave the validator
				// unresolvable by pubkey until the next restart, so the failure is worth reporting.
				cachedValidator.entryFlags &^= validatorEntryProjected
				cachedValidator.finalValidator = nil
				cachedValidator.finalChecksum = 0
				if err := cache.indexer.pubkeyCache.Add(types.ValidatorKey(validators[i]), phase0.ValidatorIndex(i)); err != nil {
					cache.indexer.logger.WithError(err).Warnf("could not add pubkey cache entry for validator %v", i)
				}
			}

			parentValidator = cachedValidator.finalValidator
			parentChecksum = cachedValidator.finalChecksum

			// Reconcile the pubkey→index map when the pubkey occupying this index changes.
			// Real validators never change pubkey, so this only guards against a cache entry
			// left over from an earlier, differently-shaped set.
			if existingPubkey, ok := cachedValidator.latestPubkey(); ok && existingPubkey != types.ValidatorKey(validators[i]) {
				cache.indexer.pubkeyCache.Add(types.ValidatorKey(validators[i]), phase0.ValidatorIndex(i))
			}
		}

		deleteKeys := []int{}

		if !isFinalizedValidatorSet {
			// search for parent diffs that this update depends on
			for diffkey, diff := range cachedValidator.validatorDiffs {
				if diff.epoch < cutOffEpoch {
					deleteKeys = append(deleteKeys, diffkey)
					continue
				}

				if diff.epoch < epoch {
					isParent, checkedParent := isParentMap[diff.dependentRoot]
					if !checkedParent {
						isParent = cache.indexer.blockCache.isCanonicalBlock(diff.dependentRoot, dependentRoot)
						isParentMap[diff.dependentRoot] = isParent
					}

					if isParent && diff.epoch > parentEpoch {
						parentValidator = diff.validator
						parentEpoch = diff.epoch
					}
				}

				if diff.epoch > epoch {
					isAhead, checkedAhead := isAheadMap[diff.dependentRoot]
					if !checkedAhead {
						isAhead = cache.indexer.blockCache.isCanonicalBlock(dependentRoot, diff.dependentRoot)
						isAheadMap[diff.dependentRoot] = isAhead
					}

					if isAhead && diff.epoch < aheadEpoch {
						aheadDiffIdx = diffkey
						aheadEpoch = diff.epoch
						foundAhead = true
					}
				}
			}

			if parentValidator != nil {
				parentChecksum = calculateValidatorChecksum(parentValidator)
			}
		}

		checksum := calculateValidatorChecksum(validators[i])
		if checksum == parentChecksum {
			// no change
			continue
		}

		if isFinalizedValidatorSet {
			cachedValidator.finalValidator = validators[i]
			cachedValidator.finalChecksum = checksum
			cachedValidator.statusFlags = GetValidatorStatusFlags(validators[i])
			updatedCount++

			activeData := &ValidatorData{
				ActivationEligibilityEpoch: validators[i].ActivationEligibilityEpoch,
				ActivationEpoch:            validators[i].ActivationEpoch,
				ExitEpoch:                  validators[i].ExitEpoch,
				EffectiveBalanceEth:        uint32(validators[i].EffectiveBalance / EtherGweiFactor),
			}
			if cache.isActiveValidator(activeData) {
				cachedValidator.activeData = activeData
			}
		}

		if foundAhead && cache.checkValidatorEqual(cachedValidator.validatorDiffs[aheadDiffIdx].validator, validators[i]) {
			if isFinalizedValidatorSet {
				deleteKeys = append(deleteKeys, aheadDiffIdx)
			} else {
				diff := cachedValidator.validatorDiffs[aheadDiffIdx]
				diff.epoch = epoch
				diff.dependentRoot = dependentRoot
				cachedValidator.validatorDiffs[aheadDiffIdx] = diff
			}
		} else if isFinalizedValidatorSet {
		} else if len(deleteKeys) == 0 {
			cachedValidator.validatorDiffs = append(cachedValidator.validatorDiffs, &validatorDiff{
				epoch:         epoch,
				dependentRoot: dependentRoot,
				validator:     validators[i],
			})
		} else {
			cachedValidator.validatorDiffs[deleteKeys[0]] = &validatorDiff{
				epoch:         epoch,
				dependentRoot: dependentRoot,
				validator:     validators[i],
			}
			deleteKeys = deleteKeys[1:]
		}

		if len(deleteKeys) > 0 {
			lastIdx := len(cachedValidator.validatorDiffs) - 1
			delLen := len(deleteKeys)
			for delIdx := 0; delIdx < delLen; delIdx++ {
				for delLen > 0 && deleteKeys[delLen-1] == lastIdx {
					lastIdx--
					delLen--
				}
				if delLen == 0 {
					break
				}
				cachedValidator.validatorDiffs[deleteKeys[delIdx]] = cachedValidator.validatorDiffs[lastIdx]
				lastIdx--
			}

			cachedValidator.validatorDiffs = cachedValidator.validatorDiffs[:lastIdx+1]
		}
	}

	cache.projectedPubkeys = projectedPubkeys

	if updatedCount > 0 {
		select {
		case cache.triggerDbUpdate <- true:
		default:
		}
	}

	isFinalizedStr := ""
	if isFinalizedValidatorSet {
		isFinalizedStr = "finalized "
	}
	cache.indexer.logger.Infof("processed %vvalidator set update for epoch %d in %v", isFinalizedStr, epoch, time.Since(t1))
}

// checkValidatorEqual compares two validator states for equality
// Returns true if both validators are nil or if all fields match
func (cache *validatorCache) checkValidatorEqual(validator1 *all.Validator, validator2 *all.Validator) bool {
	if validator1 == nil && validator2 == nil {
		return true
	}
	if validator1 == nil || validator2 == nil {
		return false
	}
	return bytes.Equal(validator1.PublicKey[:], validator2.PublicKey[:]) &&
		validator1.VRFRoot == validator2.VRFRoot &&
		bytes.Equal(validator1.WithdrawalCredentials, validator2.WithdrawalCredentials) &&
		validator1.ExecutionAddress == validator2.ExecutionAddress &&
		validator1.MaxEffectiveBalance == validator2.MaxEffectiveBalance &&
		validator1.EffectiveBalance == validator2.EffectiveBalance &&
		validator1.Slashed == validator2.Slashed &&
		validator1.ActivationEligibilityEpoch == validator2.ActivationEligibilityEpoch &&
		validator1.ActivationEpoch == validator2.ActivationEpoch &&
		validator1.ExitEpoch == validator2.ExitEpoch &&
		validator1.WithdrawableEpoch == validator2.WithdrawableEpoch
}

// GetValidatorStatusFlags calculates the status flags for a validator
// Returns a bitmask of flags representing the validator's state
func GetValidatorStatusFlags(validator *all.Validator) uint16 {
	flags := uint16(0)
	if validator.ActivationEligibilityEpoch != FarFutureEpoch {
		flags |= ValidatorStatusEligible
	}
	if validator.ActivationEpoch == FarFutureEpoch {
		flags |= ValidatorStatusPending
	}
	if validator.ExitEpoch != FarFutureEpoch {
		flags |= ValidatorStatusExited
	}
	if validator.Slashed {
		flags |= ValidatorStatusSlashed
	}
	switch types.ValidatorCredType(validator) {
	case types.CredTypeExecution:
		flags |= ValidatorStatusHasAddress
	case types.CredTypeCompounding:
		flags |= ValidatorStatusHasAddress | ValidatorStatusCompounding
	}
	return flags
}

// getValidatorSetSize returns the current number of validators in the validator set
func (cache *validatorCache) getValidatorSetSize() uint64 {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	return uint64(len(cache.valsetCache))
}

// getProjectedIndexByPubkey resolves a pubkey to the index its validator is projected to
// get once the chain processes its pending deposit.
func (cache *validatorCache) getProjectedIndexByPubkey(pubkey types.PubKey) (phase0.ValidatorIndex, bool) {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	index, found := cache.projectedPubkeys[pubkey]

	return index, found
}

// getValidatorFlags returns the status flags for a specific validator
// Returns 0 if validator index is invalid or not found
func (cache *validatorCache) getValidatorFlags(validatorIndex phase0.ValidatorIndex) uint16 {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	if validatorIndex >= phase0.ValidatorIndex(len(cache.valsetCache)) || cache.valsetCache[validatorIndex] == nil {
		return 0
	}

	return cache.valsetCache[validatorIndex].statusFlags
}

// setFinalizedEpoch sets the last finalized epoch and updates the validator set.
// dependentRoot is the dependent root of the finalized epoch (last block of the parent epoch).
func (cache *validatorCache) setFinalizedEpoch(epoch phase0.Epoch, dependentRoot phase0.Root) {
	cache.cacheMutex.Lock()
	defer cache.cacheMutex.Unlock()

	cache.lastFinalized = epoch
	activeCount := uint64(0)
	updatedCount := uint64(0)

	for _, cachedValidator := range cache.valsetCache {
		if cachedValidator == nil {
			continue
		}

		if cachedValidator.isProjected() {
			// A projection has no on-chain state to finalize; promoting a diff onto it would
			// turn the placeholder into a row persistValidators writes to the db.
			continue
		}

		// Find the finalized validator state
		for _, diff := range cachedValidator.validatorDiffs {
			if diff.dependentRoot == dependentRoot {
				cachedValidator.finalValidator = diff.validator
				cachedValidator.finalChecksum = calculateValidatorChecksum(diff.validator)
				cachedValidator.statusFlags = GetValidatorStatusFlags(diff.validator)
				updatedCount++

				cachedValidator.activeData = &ValidatorData{
					ActivationEligibilityEpoch: diff.validator.ActivationEligibilityEpoch,
					ActivationEpoch:            diff.validator.ActivationEpoch,
					ExitEpoch:                  diff.validator.ExitEpoch,
					EffectiveBalanceEth:        uint32(diff.validator.EffectiveBalance / EtherGweiFactor),
				}
				break
			}
		}

		// Clean up old diffs
		newDiffs := make([]*validatorDiff, 0)
		for _, diff := range cachedValidator.validatorDiffs {
			if diff.epoch > epoch {
				newDiffs = append(newDiffs, diff)
			}
		}
		cachedValidator.validatorDiffs = newDiffs

		// clear old active data
		if cachedValidator.activeData != nil {
			if !cache.isActiveValidator(cachedValidator.activeData) {
				cachedValidator.activeData = nil
			} else {
				activeCount++
			}
		}
	}

	cache.lastFinalizedActiveCount = activeCount

	cache.indexer.logger.Infof("finalized validator set for epoch %v (dependent root: %v, updated: %v, total: %v)",
		epoch, dependentRoot.String(), updatedCount, len(cache.valsetCache))

	if updatedCount > 0 {
		select {
		case cache.triggerDbUpdate <- true:
		default:
		}
	}
}

type ValidatorSetStreamer func(index phase0.ValidatorIndex, flags uint16, activeData *ValidatorData, validator *all.Validator) error

// streamValidatorSetForRoot streams the validator set for a given blockRoot
// Parameters:
//   - blockRoot: Get the latest validator set that's based on a chain that includes this blockRoot
//   - onlyActive: If true, only active validators are streamed
//   - epoch: Pointer to the epoch to make the onlyActive filter more accurate (can be nil)
//   - cb: Callback function to process each validator (activeData/validator might be nil based on activation/caching state)
//
// Returns:
//   - error: Any error that occurred during streaming
func (cache *validatorCache) streamValidatorSetForRoot(blockRoot phase0.Root, onlyActive bool, epoch *phase0.Epoch, cb ValidatorSetStreamer) error {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	isParentMap := map[phase0.Root]bool{}
	isAheadMap := map[phase0.Root]bool{}

	for index, cachedValidator := range cache.valsetCache {
		if cachedValidator == nil {
			continue
		}

		if cachedValidator.isProjected() {
			projected := cachedValidator.finalValidator
			// Projected entries carry no diffs and no finalized state; stream the placeholder
			// itself so the validator set stays contiguous.
			projectedData := &ValidatorData{
				ActivationEligibilityEpoch: projected.ActivationEligibilityEpoch,
				ActivationEpoch:            projected.ActivationEpoch,
				ExitEpoch:                  projected.ExitEpoch,
				EffectiveBalanceEth:        uint32(projected.EffectiveBalance / EtherGweiFactor),
			}
			if onlyActive && (epoch != nil && (projectedData.ActivationEpoch > *epoch || projectedData.ExitEpoch < *epoch)) {
				continue
			}
			if err := cb(phase0.ValidatorIndex(index), GetValidatorStatusFlags(projected), projectedData, projected); err != nil {
				return err
			}

			continue
		}

		latestValidator := cachedValidator.finalValidator
		validatorData := cachedValidator.activeData
		validatorEpoch := cache.lastFinalized

		var aheadValidator *all.Validator
		aheadEpoch := phase0.Epoch(math.MaxInt64)

		for _, diff := range cachedValidator.validatorDiffs {
			isParent, checkedParent := isParentMap[diff.dependentRoot]
			if !checkedParent {
				isParent = cache.indexer.blockCache.isCanonicalBlock(diff.dependentRoot, blockRoot)
				isParentMap[diff.dependentRoot] = isParent
			}

			if isParent && diff.epoch >= validatorEpoch {
				validatorData = &ValidatorData{
					ActivationEligibilityEpoch: diff.validator.ActivationEligibilityEpoch,
					ActivationEpoch:            diff.validator.ActivationEpoch,
					ExitEpoch:                  diff.validator.ExitEpoch,
					EffectiveBalanceEth:        uint32(diff.validator.EffectiveBalance / EtherGweiFactor),
				}
				validatorEpoch = diff.epoch
				latestValidator = diff.validator
			}

			if !isParent && validatorData == nil {
				isAhead, checkedAhead := isAheadMap[diff.dependentRoot]
				if !checkedAhead {
					isAhead = cache.indexer.blockCache.isCanonicalBlock(blockRoot, diff.dependentRoot)
					isAheadMap[diff.dependentRoot] = isAhead
				}

				if isAhead && diff.epoch < aheadEpoch {
					aheadValidator = diff.validator
					aheadEpoch = diff.epoch
				}
			}
		}

		if validatorData == nil && aheadValidator != nil {
			validatorData = &ValidatorData{
				ActivationEligibilityEpoch: aheadValidator.ActivationEligibilityEpoch,
				ActivationEpoch:            aheadValidator.ActivationEpoch,
				ExitEpoch:                  aheadValidator.ExitEpoch,
				EffectiveBalanceEth:        uint32(aheadValidator.EffectiveBalance / EtherGweiFactor),
			}
			latestValidator = aheadValidator
		}

		if onlyActive && (validatorData == nil || (epoch != nil && (validatorData.ActivationEpoch > *epoch || validatorData.ExitEpoch < *epoch))) {
			continue
		}

		validatorFlags := cachedValidator.statusFlags
		if latestValidator != nil {
			validatorFlags = GetValidatorStatusFlags(latestValidator)
		}

		err := cb(phase0.ValidatorIndex(index), validatorFlags, validatorData, latestValidator)
		if err != nil {
			return err
		}
	}

	return nil
}

// getActivationExitQueueLengths returns the activation and exit queue lengths.
func (cache *validatorCache) getActivationExitQueueLengths(epoch phase0.Epoch, blockRoot phase0.Root) (uint64, uint64) {
	activationQueueLength := uint64(0)
	exitQueueLength := uint64(0)
	cache.streamValidatorSetForRoot(blockRoot, true, &epoch, func(index phase0.ValidatorIndex, flags uint16, activeData *ValidatorData, validator *all.Validator) error {
		if activeData == nil {
			return nil
		}

		if activeData.ActivationEligibilityEpoch < FarFutureEpoch && activeData.ActivationEligibilityEpoch > epoch {
			activationQueueLength++
		}
		if activeData.ExitEpoch < FarFutureEpoch && activeData.ExitEpoch > epoch {
			exitQueueLength++
		}

		return nil
	})

	return activationQueueLength, exitQueueLength
}

// getValidatorStatusMap returns a map of validator statuses
func (cache *validatorCache) getValidatorStatusMap(epoch phase0.Epoch, blockRoot phase0.Root) map[v1.ValidatorState]uint64 {
	statusMap := map[v1.ValidatorState]uint64{}

	cache.streamValidatorSetForRoot(blockRoot, false, &epoch, func(index phase0.ValidatorIndex, statusFlags uint16, activeData *ValidatorData, validator *all.Validator) error {
		validatorStatus := v1.ValidatorStateUnknown

		if statusFlags&ValidatorStatusEligible == 0 {
			validatorStatus = v1.ValidatorStatePendingInitialized
		} else if activeData != nil {

			if activeData.ActivationEpoch > epoch {
				validatorStatus = v1.ValidatorStatePendingQueued
			} else if statusFlags&ValidatorStatusSlashed != 0 {
				if activeData.ExitEpoch != FarFutureEpoch && activeData.ExitEpoch > epoch {
					validatorStatus = v1.ValidatorStateActiveSlashed
				} else {
					validatorStatus = v1.ValidatorStateExitedSlashed
				}
			} else if activeData.ExitEpoch != FarFutureEpoch && activeData.ExitEpoch > epoch {
				validatorStatus = v1.ValidatorStateActiveExiting
			} else {
				validatorStatus = v1.ValidatorStateActiveOngoing
			}
		} else if statusFlags&ValidatorStatusSlashed != 0 {
			validatorStatus = v1.ValidatorStateExitedSlashed
		} else {
			validatorStatus = v1.ValidatorStateExitedUnslashed
		}

		statusMap[validatorStatus]++

		return nil
	})

	return statusMap
}

// UnwrapDbValidator unwraps a dbtypes.Validator to an all.Validator
func UnwrapDbValidator(dbValidator *dbtypes.Validator) *all.Validator {
	pubkey := types.PubKey(dbValidator.Pubkey)

	validator := &all.Validator{
		Version:                    spec.DataVersionPhase0,
		PublicKey:                  pubkey.StateKey(),
		WithdrawalCredentials:      dbValidator.WithdrawalCredentials,
		EffectiveBalance:           phase0.Gwei(dbValidator.EffectiveBalance),
		Slashed:                    dbValidator.Slashed,
		ActivationEligibilityEpoch: phase0.Epoch(db.ConvertInt64ToUint64(dbValidator.ActivationEligibilityEpoch)),
		ActivationEpoch:            phase0.Epoch(db.ConvertInt64ToUint64(dbValidator.ActivationEpoch)),
		ExitEpoch:                  phase0.Epoch(db.ConvertInt64ToUint64(dbValidator.ExitEpoch)),
		WithdrawableEpoch:          phase0.Epoch(db.ConvertInt64ToUint64(dbValidator.WithdrawableEpoch)),
	}

	if pubkey.IsXMSS() {
		validator.Version = spec.DataVersionIzar
		copy(validator.VRFRoot[:], dbValidator.VrfRoot)

		// Izar validators carry an execution address instead of withdrawal credentials
		if len(dbValidator.WithdrawalCredentials) == 32 {
			copy(validator.ExecutionAddress[:], dbValidator.WithdrawalCredentials[12:])
		}
		validator.WithdrawalCredentials = nil

		if dbValidator.MaxEffectiveBalance != nil {
			validator.MaxEffectiveBalance = phase0.Gwei(*dbValidator.MaxEffectiveBalance)
		}
	}

	return validator
}

// isActiveValidator determines if a validator is currently active based on epochs
// Takes into account activation and exit epochs relative to current state
func (cache *validatorCache) isActiveValidator(validator *ValidatorData) bool {
	currentEpoch := cache.indexer.consensusPool.GetChainState().CurrentEpoch()
	cutOffEpoch := phase0.Epoch(0)
	if currentEpoch > 10 {
		cutOffEpoch = currentEpoch - 10
	}

	return validator.ActivationEligibilityEpoch < FarFutureEpoch && validator.ExitEpoch > cutOffEpoch
}

// getValidatorByIndex returns the validator by index for a given forkId.
func (cache *validatorCache) getValidatorByIndex(index phase0.ValidatorIndex, overrideForkId *ForkKey) *all.Validator {
	canonicalHead := cache.indexer.GetCanonicalHead(overrideForkId)
	if canonicalHead == nil {
		return nil
	}

	return cache.getValidatorByIndexAndRoot(index, canonicalHead.Root)
}

// getValidatorByIndexAndRoot returns the validator by index for a given blockRoot.
func (cache *validatorCache) getValidatorByIndexAndRoot(index phase0.ValidatorIndex, blockRoot phase0.Root) *all.Validator {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	if index >= phase0.ValidatorIndex(len(cache.valsetCache)) {
		return nil
	}

	cachedValidator := cache.valsetCache[index]
	if cachedValidator == nil {
		return nil
	}

	if cachedValidator.isProjected() {
		// copied like the cached values below, so callers can't mutate the cache entry
		projectedCopy := *cachedValidator.finalValidator
		return &projectedCopy
	}

	validator := cachedValidator.finalValidator
	validatorEpoch := cache.lastFinalized

	// Find the latest valid diff
	for _, diff := range cachedValidator.validatorDiffs {
		if cache.indexer.blockCache.isCanonicalBlock(diff.dependentRoot, blockRoot) && diff.epoch >= validatorEpoch {
			validator = diff.validator
			validatorEpoch = diff.epoch
		}
	}

	// fallback to db if validator is not found in cache
	if validator == nil {
		if dbValidator := db.GetValidatorByIndex(cache.indexer.ctx, index); dbValidator != nil {
			validator = UnwrapDbValidator(dbValidator)
		}
	} else {
		validatorCopy := *validator
		validator = &validatorCopy
	}

	return validator
}

// calculateValidatorChecksum generates a CRC64 checksum of all validator fields
// Used to efficiently detect changes in validator state
func calculateValidatorChecksum(v *all.Validator) uint64 {
	if v == nil {
		return 0
	}

	// Create a byte slice containing all validator fields
	data := make([]byte, 0)
	data = append(data, v.PublicKey[:]...)
	if v.VRFRoot != (izar.VRFRoot{}) {
		data = append(data, v.VRFRoot[:]...)
	}
	data = append(data, v.WithdrawalCredentials[:]...)
	if v.Version == spec.DataVersionIzar {
		data = append(data, v.ExecutionAddress[:]...)
		data = append(data, uint64ToBytes(uint64(v.MaxEffectiveBalance))...)
	}
	data = append(data, uint64ToBytes(uint64(v.EffectiveBalance))...)
	if v.Slashed {
		data = append(data, 1)
	} else {
		data = append(data, 0)
	}
	data = append(data, uint64ToBytes(uint64(v.ActivationEligibilityEpoch))...)
	data = append(data, uint64ToBytes(uint64(v.ActivationEpoch))...)
	data = append(data, uint64ToBytes(uint64(v.ExitEpoch))...)
	data = append(data, uint64ToBytes(uint64(v.WithdrawableEpoch))...)

	return crc64.Checksum(data, crc64Table)
}

func uint64ToBytes(val uint64) []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, val)
	return b
}

// prepopulateFromDB pre-populates the validator set cache from the database
// Returns the number of validators restored and any error that occurred
func (cache *validatorCache) prepopulateFromDB() (uint64, error) {
	cache.cacheMutex.Lock()
	defer cache.cacheMutex.Unlock()

	// Get max validator index to pre-allocate slice
	maxIndex, err := db.GetMaxValidatorIndex(cache.indexer.ctx)
	if err != nil {
		return 0, fmt.Errorf("error getting max validator index: %v", err)
	}

	// Pre-allocate slice
	cache.valsetCache = make([]*validatorEntry, maxIndex+1, maxIndex+1+1000)

	activeCount := uint64(0)
	restoreCount := uint64(0)

	// Projected validators were persisted by earlier versions (setFinalizedEpoch promoted their
	// cache diffs like any other). Restoring them would recreate a validator that does not exist
	// on chain and re-register its pubkey in the persistent cache, so they are dropped here and
	// removed from the db instead.
	staleProjections := make([]uint64, 0)
	staleProjectionPubkeys := make([]types.PubKey, 0)

	// Load validators in batches. The range query is inclusive on both ends, so the end index
	// must stop one short of the next batch's start.
	batchSize := uint64(10000)
	for start := uint64(0); start <= maxIndex; start += batchSize {
		end := start + batchSize - 1
		if end > maxIndex {
			end = maxIndex
		}

		validators := db.GetValidatorRange(cache.indexer.ctx, start, end)
		for _, dbVal := range validators {
			// Convert db validator to all.Validator
			val := UnwrapDbValidator(dbVal)
			if IsProjectedValidator(val) {
				staleProjections = append(staleProjections, dbVal.ValidatorIndex)
				staleProjectionPubkeys = append(staleProjectionPubkeys, types.ValidatorKey(val))

				continue
			}

			valEntry := &validatorEntry{
				finalChecksum: calculateValidatorChecksum(val),
			}
			valData := &ValidatorData{
				ActivationEligibilityEpoch: phase0.Epoch(db.ConvertInt64ToUint64(dbVal.ActivationEligibilityEpoch)),
				ActivationEpoch:            phase0.Epoch(db.ConvertInt64ToUint64(dbVal.ActivationEpoch)),
				ExitEpoch:                  phase0.Epoch(db.ConvertInt64ToUint64(dbVal.ExitEpoch)),
				EffectiveBalanceEth:        uint32(val.EffectiveBalance / EtherGweiFactor),
			}
			if cache.isActiveValidator(valData) {
				valEntry.activeData = valData
				activeCount++
			}
			valEntry.statusFlags = GetValidatorStatusFlags(val)

			// Create cache entry with checksum
			cache.valsetCache[dbVal.ValidatorIndex] = valEntry

			// Update pubkey cache
			cache.indexer.pubkeyCache.Add(types.PubKey(dbVal.Pubkey), phase0.ValidatorIndex(dbVal.ValidatorIndex))

			restoreCount++
		}
	}

	cache.lastFinalizedActiveCount = activeCount

	if len(staleProjections) > 0 {
		for _, pubkey := range staleProjectionPubkeys {
			if err := cache.indexer.pubkeyCache.Remove(pubkey); err != nil {
				cache.indexer.logger.WithError(err).Warnf("could not drop pubkey cache entry of stale projected validator")
			}
		}

		err := db.RunDBTransaction(func(tx *sqlx.Tx) error {
			return db.DeleteValidators(cache.indexer.ctx, tx, staleProjections)
		})
		if err != nil {
			cache.indexer.logger.WithError(err).Errorf("error deleting %v stale projected validators from db", len(staleProjections))
		} else {
			cache.indexer.logger.Infof("dropped %v stale projected validators from db (indexes %v-%v)", len(staleProjections), staleProjections[0], staleProjections[len(staleProjections)-1])
		}
	}

	return restoreCount, nil
}

// runPersistLoop handles the background persistence of validator states to the database
// Runs in a separate goroutine and recovers from panics
func (cache *validatorCache) runPersistLoop() {
	defer utils.HandleSubroutinePanic("indexer.beacon.validatorCache.runPersistLoop", func() {
		cache.runPersistLoop()
	})

	for range cache.triggerDbUpdate {
		time.Sleep(2 * time.Second)
		err := db.RunDBTransaction(func(tx *sqlx.Tx) error {
			hasMore, err := cache.persistValidators(tx)
			if hasMore {
				select {
				case cache.triggerDbUpdate <- true:
				default:
				}
			}
			return err
		})
		if err != nil {
			cache.indexer.logger.WithError(err).Errorf("error persisting validators")
		}
	}
}

// persistValidators writes a batch of validator states to the database
// Parameters:
//   - tx: Database transaction to use for the writes
//
// Returns:
//   - bool: true if there are more validators to persist
//   - error: any error that occurred during persistence
func (cache *validatorCache) persistValidators(tx *sqlx.Tx) (bool, error) {
	cache.cacheMutex.RLock()
	defer cache.cacheMutex.RUnlock()

	batch := make([]*dbtypes.Validator, 0, 1000)
	persisted := 0
	firstIndex := uint64(0)
	lastIndex := uint64(0)
	hasMore := false

	for index, entry := range cache.valsetCache {
		if entry == nil || entry.finalValidator == nil || entry.isProjected() {
			continue
		}

		if persisted == 0 && len(batch) == 0 {
			firstIndex = uint64(index)
		}
		lastIndex = uint64(index)

		// Convert to db type
		pubkey := types.ValidatorKey(entry.finalValidator)
		dbVal := &dbtypes.Validator{
			ValidatorIndex:             uint64(index),
			Pubkey:                     pubkey[:],
			WithdrawalCredentials:      types.ValidatorCredentials(entry.finalValidator),
			EffectiveBalance:           uint64(entry.finalValidator.EffectiveBalance),
			Slashed:                    entry.finalValidator.Slashed,
			ActivationEligibilityEpoch: db.ConvertUint64ToInt64(uint64(entry.finalValidator.ActivationEligibilityEpoch)),
			ActivationEpoch:            db.ConvertUint64ToInt64(uint64(entry.finalValidator.ActivationEpoch)),
			ExitEpoch:                  db.ConvertUint64ToInt64(uint64(entry.finalValidator.ExitEpoch)),
			WithdrawableEpoch:          db.ConvertUint64ToInt64(uint64(entry.finalValidator.WithdrawableEpoch)),
			CredType:                   types.ValidatorCredType(entry.finalValidator),
		}
		if pubkey.IsXMSS() {
			dbVal.VrfRoot = entry.finalValidator.VRFRoot[:]
			maxEffectiveBalance := int64(entry.finalValidator.MaxEffectiveBalance)
			dbVal.MaxEffectiveBalance = &maxEffectiveBalance
		}

		batch = append(batch, dbVal)
		entry.finalValidator = nil

		if len(batch) >= 1000 {
			err := db.InsertValidatorBatch(cache.indexer.ctx, tx, batch)
			if err != nil {
				return false, fmt.Errorf("error persisting validator batch: %v", err)
			}
			batch = batch[:0]
			persisted += 1000

			if persisted >= 10000 {
				hasMore = true
				break // Max 10k validators per run
			}
		}
	}

	// Insert remaining batch
	if len(batch) > 0 {
		err := db.InsertValidatorBatch(cache.indexer.ctx, tx, batch)
		if err != nil {
			return false, fmt.Errorf("error persisting final validator batch: %v", err)
		}

		persisted += len(batch)
	}

	if persisted > 0 {
		cache.indexer.logger.Infof("persisted %d validators to db [%d-%d]", persisted, firstIndex, lastIndex)
	}

	return hasMore, nil
}
