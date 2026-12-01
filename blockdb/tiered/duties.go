package tiered

import (
	"context"

	"github.com/ethpandaops/dora/blockdb/types"
)

// AddEpochDuties stores duties write-through to S3 (primary) and the Pebble cache.
func (e *TieredEngine) AddEpochDuties(ctx context.Context, duties *types.EpochDuties) (int64, error) {
	size, err := e.primary.AddEpochDuties(ctx, duties)
	if err != nil {
		return 0, err
	}

	if _, cerr := e.cache.AddEpochDuties(ctx, duties); cerr != nil {
		e.logger.Debugf("failed to cache duties: %v", cerr)
	} else {
		e.cleanup.RecordDutiesAccess(duties.FirstSlot)
	}

	return size, nil
}

// AddDivergingEpochDuties stores diverging-fork duties write-through to S3
// (primary) and the Pebble cache.
func (e *TieredEngine) AddDivergingEpochDuties(ctx context.Context, duties *types.EpochDuties) (int64, error) {
	size, err := e.primary.AddDivergingEpochDuties(ctx, duties)
	if err != nil {
		return 0, err
	}

	if _, cerr := e.cache.AddDivergingEpochDuties(ctx, duties); cerr != nil {
		e.logger.Debugf("failed to cache diverging duties: %v", cerr)
	} else {
		e.cleanup.RecordDutiesAccess(duties.FirstSlot)
	}

	return size, nil
}

// GetEpochDutiesForRoot retrieves diverging-fork duties, checking the cache first.
func (e *TieredEngine) GetEpochDutiesForRoot(ctx context.Context, firstSlot uint64, depRoot [32]byte) (*types.EpochDuties, error) {
	if d, err := e.cache.GetEpochDutiesForRoot(ctx, firstSlot, depRoot); err == nil && d != nil {
		e.recordTierRead(true)
		return d, nil
	}
	e.recordTierRead(false)

	d, err := e.primary.GetEpochDutiesForRoot(ctx, firstSlot, depRoot)
	if err != nil {
		return nil, err
	}
	if d != nil {
		if _, cerr := e.cache.AddDivergingEpochDuties(ctx, d); cerr != nil {
			e.logger.Debugf("failed to cache diverging duties: %v", cerr)
		}
	}
	return d, nil
}

// GetSlotCommitteesForRoot reads a diverging fork's slot committees, checking
// the cache first and populating it from S3 on a miss.
func (e *TieredEngine) GetSlotCommitteesForRoot(ctx context.Context, firstSlot uint64, slot uint64, depRoot [32]byte) ([][]uint64, error) {
	if c, err := e.cache.GetSlotCommitteesForRoot(ctx, firstSlot, slot, depRoot); err == nil && c != nil {
		return c, nil
	}

	c, err := e.primary.GetSlotCommitteesForRoot(ctx, firstSlot, slot, depRoot)
	if err != nil {
		return nil, err
	}
	if c != nil {
		e.populateDivergingCache(ctx, firstSlot, depRoot)
	}
	return c, nil
}

// GetSlotPtcForRoot reads a diverging fork's slot PTC, checking the cache first.
func (e *TieredEngine) GetSlotPtcForRoot(ctx context.Context, firstSlot uint64, slot uint64, depRoot [32]byte) ([]uint64, error) {
	if p, err := e.cache.GetSlotPtcForRoot(ctx, firstSlot, slot, depRoot); err == nil && p != nil {
		return p, nil
	}
	return e.primary.GetSlotPtcForRoot(ctx, firstSlot, slot, depRoot)
}

// populateDivergingCache fetches the full diverging duties from S3 and stores
// them in the cache so subsequent per-slot reads are served locally.
func (e *TieredEngine) populateDivergingCache(ctx context.Context, firstSlot uint64, depRoot [32]byte) {
	d, err := e.primary.GetEpochDutiesForRoot(ctx, firstSlot, depRoot)
	if err != nil || d == nil {
		return
	}
	if _, cerr := e.cache.AddDivergingEpochDuties(ctx, d); cerr != nil {
		e.logger.Debugf("failed to cache diverging duties: %v", cerr)
	}
}

// GetEpochDuties retrieves the full duties, checking the cache first.
func (e *TieredEngine) GetEpochDuties(ctx context.Context, firstSlot uint64) (*types.EpochDuties, error) {
	if d, err := e.cache.GetEpochDuties(ctx, firstSlot); err == nil && d != nil {
		e.recordTierRead(true)
		e.cleanup.RecordDutiesAccess(firstSlot)
		return d, nil
	}
	e.recordTierRead(false)

	d, err := e.primary.GetEpochDuties(ctx, firstSlot)
	if err != nil {
		return nil, err
	}
	if d != nil {
		if _, cerr := e.cache.AddEpochDuties(ctx, d); cerr != nil {
			e.logger.Debugf("failed to cache duties: %v", cerr)
		} else {
			e.cleanup.RecordDutiesAccess(firstSlot)
		}
	}
	return d, nil
}

// GetSlotCommittees reads a slot's committees, checking the cache first and
// populating it from S3 on a miss.
func (e *TieredEngine) GetSlotCommittees(ctx context.Context, firstSlot uint64, slot uint64) ([][]uint64, error) {
	if c, err := e.cache.GetSlotCommittees(ctx, firstSlot, slot); err == nil && c != nil {
		return c, nil
	}

	c, err := e.primary.GetSlotCommittees(ctx, firstSlot, slot)
	if err != nil {
		return nil, err
	}
	if c != nil {
		e.populateCache(ctx, firstSlot)
	}
	return c, nil
}

// GetSlotPtc reads a slot's PTC, checking the cache first.
func (e *TieredEngine) GetSlotPtc(ctx context.Context, firstSlot uint64, slot uint64) ([]uint64, error) {
	if p, err := e.cache.GetSlotPtc(ctx, firstSlot, slot); err == nil && p != nil {
		return p, nil
	}
	return e.primary.GetSlotPtc(ctx, firstSlot, slot)
}

// GetSlotAggregators checks the cache first, then S3.
func (e *TieredEngine) GetSlotAggregators(ctx context.Context, firstSlot uint64, slot uint64) ([][]uint64, error) {
	if a, err := e.cache.GetSlotAggregators(ctx, firstSlot, slot); err == nil && a != nil {
		return a, nil
	}
	return e.primary.GetSlotAggregators(ctx, firstSlot, slot)
}

// populateCache fetches the full epoch duties from S3 and stores them in the
// cache so subsequent per-slot reads are served locally.
func (e *TieredEngine) populateCache(ctx context.Context, firstSlot uint64) {
	if ok, _ := e.cache.HasEpochDuties(ctx, firstSlot); ok {
		return
	}
	d, err := e.primary.GetEpochDuties(ctx, firstSlot)
	if err != nil || d == nil {
		return
	}
	if _, cerr := e.cache.AddEpochDuties(ctx, d); cerr != nil {
		e.logger.Debugf("failed to cache duties: %v", cerr)
	} else {
		e.cleanup.RecordDutiesAccess(firstSlot)
	}
}

// HasEpochDuties checks the cache first, then S3.
func (e *TieredEngine) HasEpochDuties(ctx context.Context, firstSlot uint64) (bool, error) {
	if ok, err := e.cache.HasEpochDuties(ctx, firstSlot); err == nil && ok {
		return true, nil
	}
	return e.primary.HasEpochDuties(ctx, firstSlot)
}

// PruneEpochDutiesBefore prunes duties from both tiers.
func (e *TieredEngine) PruneEpochDutiesBefore(ctx context.Context, maxFirstSlot uint64) (int64, error) {
	count, err := e.primary.PruneEpochDutiesBefore(ctx, maxFirstSlot)
	if _, cerr := e.cache.PruneEpochDutiesBefore(ctx, maxFirstSlot); cerr != nil {
		e.logger.Debugf("failed to prune cached duties: %v", cerr)
	}
	return count, err
}
