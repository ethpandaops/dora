package types

import "context"

// BlockData contains all data components for a block.
type BlockData struct {
	// Header data
	HeaderVersion uint64
	HeaderData    []byte

	// Body data
	BodyVersion uint64
	BodyData    []byte
	Body        any // Parsed body (optional)

	// Execution payload data (ePBS)
	PayloadVersion uint64
	PayloadData    []byte
	Payload        any // Parsed payload (optional)

	// Block access list data
	BalVersion uint64
	BalData    []byte
}

// ExecDataTxSections holds all compressed section data for a single
// transaction. Returned by GetExecDataTxSections so callers get everything
// in one call (backed by a single range read for S3, single key lookup
// for Pebble).
type ExecDataTxSections struct {
	ReceiptMetaData []byte // snappy-compressed, nil if section not present
	EventsData      []byte // snappy-compressed, nil if section not present
	CallTraceData   []byte // snappy-compressed, nil if section not present
	StateChangeData []byte // snappy-compressed, nil if section not present
}

// BlockDbEngine defines the interface for block database engines.
type BlockDbEngine interface {
	// Close closes the database engine.
	Close() error

	// GetBlock retrieves block data with selective loading based on flags.
	// If parseBlock is nil, raw body data is stored in BlockData.BodyData.
	// If parsePayload is nil, raw payload data is stored in BlockData.PayloadData.
	GetBlock(
		ctx context.Context,
		slot uint64,
		root []byte,
		flags BlockDataFlags,
		parseBlock func(uint64, []byte) (any, error),
		parsePayload func(uint64, []byte) (any, error),
	) (*BlockData, error)

	// AddBlock stores block data. Returns:
	// - added: true if a new block was created
	// - updated: true if an existing block was updated with new components
	AddBlock(
		ctx context.Context,
		slot uint64,
		root []byte,
		dataCb func() (*BlockData, error),
	) (added bool, updated bool, err error)

	// GetStoredComponents returns which components exist for a block.
	GetStoredComponents(ctx context.Context, slot uint64, root []byte) (BlockDataFlags, error)
}

// ExecDataEngine is the interface for per-block execution data storage.
// Execution data (events, traces, state changes) is stored separately from
// beacon block data, keyed by slot+blockRoot for efficient range-based pruning.
type ExecDataEngine interface {
	// AddExecData stores execution data for a block.
	// Returns the stored object size in bytes.
	AddExecData(ctx context.Context, slot uint64, blockRoot []byte, data []byte) (int64, error)

	// GetExecData retrieves full execution data for a block.
	// Returns nil, nil if not found.
	GetExecData(ctx context.Context, slot uint64, blockRoot []byte) ([]byte, error)

	// GetExecDataRange retrieves a byte range of execution data.
	// For S3: uses Range header. For Pebble: reads full value and slices.
	// Returns nil, nil if not found.
	GetExecDataRange(ctx context.Context, slot uint64, blockRoot []byte, offset int64, length int64) ([]byte, error)

	// GetExecDataTxSections retrieves compressed section data for a single
	// transaction without loading the entire exec data object.
	// sections is a bitmask of ExecDataSection* constants selecting which
	// sections to return. Contiguous requested sections are fetched in a
	// single range read (S3) or key lookup (Pebble).
	// Returns nil, nil if the transaction is not found.
	GetExecDataTxSections(ctx context.Context, slot uint64, blockRoot []byte, txHash []byte, sections uint32) (*ExecDataTxSections, error)

	// HasExecData checks if execution data exists for a block.
	HasExecData(ctx context.Context, slot uint64, blockRoot []byte) (bool, error)

	// DeleteExecData deletes execution data for a specific block.
	DeleteExecData(ctx context.Context, slot uint64, blockRoot []byte) error

	// PruneExecDataBefore deletes execution data for all slots before maxSlot.
	// Returns the number of objects deleted.
	PruneExecDataBefore(ctx context.Context, maxSlot uint64) (int64, error)
}

// DutiesEngine stores the resolved attester committees and PTC duty mappings for
// a finalized epoch, keyed by the epoch's first slot.
type DutiesEngine interface {
	// AddEpochDuties stores the resolved duties for an epoch.
	// Returns the stored size in bytes.
	AddEpochDuties(ctx context.Context, duties *EpochDuties) (int64, error)

	// GetEpochDuties retrieves the full resolved duties for an epoch.
	// Returns nil, nil if not found. Used for whole-epoch copies.
	GetEpochDuties(ctx context.Context, firstSlot uint64) (*EpochDuties, error)

	// AddDivergingEpochDuties stores the resolved duties of a diverging fork,
	// keyed additionally by duties.DependentRoot (which must be non-zero).
	// Returns the stored size in bytes.
	AddDivergingEpochDuties(ctx context.Context, duties *EpochDuties) (int64, error)

	// GetEpochDutiesForRoot retrieves the full diverging-fork duties for an epoch
	// under the given dependent root. Returns nil, nil if not found.
	GetEpochDutiesForRoot(ctx context.Context, firstSlot uint64, depRoot [32]byte) (*EpochDuties, error)

	// GetSlotCommitteesForRoot returns the attester committees for a single slot
	// of the diverging fork identified by depRoot. Returns nil, nil if not found.
	GetSlotCommitteesForRoot(ctx context.Context, firstSlot uint64, slot uint64, depRoot [32]byte) ([][]uint64, error)

	// GetSlotPtcForRoot returns the PTC members for a single slot of the
	// diverging fork identified by depRoot. Returns nil, nil if not found.
	GetSlotPtcForRoot(ctx context.Context, firstSlot uint64, slot uint64, depRoot [32]byte) ([]uint64, error)

	// GetSlotCommittees returns the attester committees for a single slot
	// (global validator indices, in committee order). firstSlot identifies the
	// epoch object. Returns nil, nil if not found.
	GetSlotCommittees(ctx context.Context, firstSlot uint64, slot uint64) ([][]uint64, error)

	// GetSlotPtc returns the PTC members for a single slot (global validator
	// indices). Returns nil, nil if not found or the epoch has no PTC.
	GetSlotPtc(ctx context.Context, firstSlot uint64, slot uint64) ([]uint64, error)

	// GetSlotAggregators returns the aggregation committees of a single slot
	// (global validator indices in position order). Returns nil, nil if not
	// found or the epoch has no aggregators.
	GetSlotAggregators(ctx context.Context, firstSlot uint64, slot uint64) ([][]uint64, error)

	// HasEpochDuties checks if duties exist for an epoch.
	HasEpochDuties(ctx context.Context, firstSlot uint64) (bool, error)

	// PruneEpochDutiesBefore deletes duties for all epochs whose first slot is
	// before maxFirstSlot. Returns the number of epochs deleted.
	PruneEpochDutiesBefore(ctx context.Context, maxFirstSlot uint64) (int64, error)
}

// BlockDbObjectStats holds engine-level object counts obtained by scanning the
// key namespaces. Only cheap-to-scan local (Pebble) engines populate it.
type BlockDbObjectStats struct {
	// BlockCount is the number of block header records (namespace ns1), which
	// includes both canonical and orphaned blocks (they share the namespace).
	BlockCount uint64
	// CanonicalDutiesCount is the number of canonical per-epoch duties objects.
	CanonicalDutiesCount uint64
	// DivergingDutiesCount is the number of diverging-fork duties objects.
	DivergingDutiesCount uint64
	// MetaCount is the number of per-slot meta objects (namespace ns7).
	MetaCount uint64
	// MetaBytes is the total encoded size of the meta objects, if available.
	MetaBytes uint64
}

// ObjectStatsEngine is an optional interface implemented by engines that can
// cheaply count stored objects per namespace (e.g. the Pebble engine via range
// scans). Engines without a cheap scan (e.g. S3) do not implement it.
type ObjectStatsEngine interface {
	// GetObjectStats returns per-namespace object counts.
	GetObjectStats(ctx context.Context) (*BlockDbObjectStats, error)
}

// SlotMetaEngine stores per-slot meta objects: all execution payload bids and
// execution proofs of a slot with their gossip observations, keyed by slot.
type SlotMetaEngine interface {
	// AddSlotMeta stores the meta object for a slot, replacing any existing
	// object. Returns the stored size in bytes.
	AddSlotMeta(ctx context.Context, meta *SlotMeta) (int64, error)

	// GetSlotMeta retrieves the parts of the meta object for a slot selected
	// by flags. Engines with ranged reads only fetch the selected sections.
	// Returns nil, nil if not found.
	GetSlotMeta(ctx context.Context, slot uint64, flags SlotMetaFlags) (*SlotMeta, error)

	// PruneSlotMetaBefore deletes meta objects for all slots before maxSlot.
	// Returns the number of objects deleted.
	PruneSlotMetaBefore(ctx context.Context, maxSlot uint64) (int64, error)
}
