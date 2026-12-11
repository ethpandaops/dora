package beacon

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	dynssz "github.com/pk910/dynamic-ssz"
	"github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/blockdb"
	btypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/clients/consensus/rpc"
	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	dtypes "github.com/ethpandaops/dora/types"
)

// newTestMetadataIndexer builds a minimal indexer with the metadata caches, a
// migrated sqlite database and, if withBlockDb is set, a pebble blockdb in a
// temp dir. Both stores are shared by the indexers of one test.
func newTestMetadataIndexer(t *testing.T, withBlockDb bool) *Indexer {
	t.Helper()

	logger, _ := test.NewNullLogger()
	if db.ReaderDb == nil {
		// a PostgreSQL test database if DORA_TEST_PGSQL_HOST is set (reset to an
		// empty schema first), otherwise a sqlite file in a temp dir
		if host := os.Getenv("DORA_TEST_PGSQL_HOST"); host != "" {
			pgsql := &dtypes.PgsqlDatabaseConfig{
				Host:     host,
				Port:     os.Getenv("DORA_TEST_PGSQL_PORT"),
				Username: os.Getenv("DORA_TEST_PGSQL_USER"),
				Password: os.Getenv("DORA_TEST_PGSQL_PASSWORD"),
				Name:     os.Getenv("DORA_TEST_PGSQL_NAME"),
			}
			db.MustInitDB(&dtypes.DatabaseConfig{Engine: "pgsql", Pgsql: pgsql, PgsqlWriter: (*dtypes.PgsqlWriterDatabaseConfig)(pgsql)})
			require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
				_, err := tx.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
				return err
			}))
		} else {
			db.MustInitDB(&dtypes.DatabaseConfig{
				Engine: "sqlite",
				Sqlite: &dtypes.SqliteDatabaseConfig{File: filepath.Join(t.TempDir(), "test.sqlite")},
			})
		}
		require.NoError(t, db.ApplyEmbeddedDbSchema(-2))
		t.Cleanup(func() {
			// MustCloseDB keeps the closed handle; drop it so the next test opens its own
			db.MustCloseDB()
			db.ReaderDb = nil
		})
	}
	if withBlockDb && blockdb.GlobalBlockDb == nil {
		require.NoError(t, blockdb.InitWithPebble(dtypes.PebbleBlockDBConfig{Path: t.TempDir()}, logrus.NewEntry(logger)))
		t.Cleanup(func() {
			_ = blockdb.GlobalBlockDb.Close()
			blockdb.GlobalBlockDb = nil
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	indexer := &Indexer{
		ctx:                   ctx,
		logger:                logrus.NewEntry(logger),
		consensusPool:         consensus.NewPool(ctx, logrus.NewEntry(logger)),
		dynSsz:                dynssz.NewDynSsz(nil),
		metadataHistoryLength: 6,
	}
	indexer.blockCache = newBlockCache(indexer)
	indexer.executionProofCache = newExecutionProofCache(indexer)
	indexer.blockBidCache = newBlockBidCache(indexer)

	return indexer
}

// testRpcProof builds a signed proof of the given type and size as a node delivers
// it; the prover is the validator with the type's index.
func testRpcProof(proofType uint8, root phase0.Root, size int) *rpc.ExecutionProof {
	return testRpcProofFrom(proofType, uint64(proofType), root, size)
}

// testRpcProofFrom builds a signed proof of the given type and size from the prover.
func testRpcProofFrom(proofType uint8, prover uint64, root phase0.Root, size int) *rpc.ExecutionProof {
	proof := &rpc.ExecutionProof{
		ProofType:       proofType,
		ProofData:       make([]byte, size),
		BeaconBlockRoot: root,
		ValidatorIndex:  prover,
	}
	proof.Signature[0] = proofType
	for i := range proof.ProofData {
		proof.ProofData[i] = byte(i)
	}
	return proof
}

// addTestProofs adds checked proofs to the entry of a block.
func addTestProofs(cache *executionProofCache, root phase0.Root, proofs ...*rpc.ExecutionProof) {
	cache.cacheMutex.Lock()
	defer cache.cacheMutex.Unlock()

	converted := make([]*btypes.SlotExecutionProof, 0, len(proofs))
	for _, proof := range proofs {
		converted = append(converted, convertProof(proof))
	}
	cache.addProofsLocked(cache.entries[root], converted)
}

// insertTestUnfinalizedBlock stores a minimal unfinalized block row for a cached block.
func insertTestUnfinalizedBlock(t *testing.T, block *Block) {
	t.Helper()

	require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
		return db.InsertUnfinalizedBlock(context.Background(), tx, &dbtypes.UnfinalizedBlock{
			Root: block.Root[:], Slot: uint64(block.Slot), HeaderSSZ: []byte{}, BlockSSZ: []byte{}, BlockUid: block.BlockUID,
		})
	}))
	block.isInUnfinalizedDb = true
}

func countUnfinalizedMetadataRows(t *testing.T) int {
	t.Helper()

	rows := 0
	require.NoError(t, db.StreamUnfinalizedMetadata(context.Background(), 0, func(*dbtypes.UnfinalizedMetadata) { rows++ }))
	return rows
}

// The collected items are written as crash copy on the tick and restored into
// the cache of the next start; the flush writes the index values into the
// blocks and their rows, the objects into the blockdb, and drops the copies.
func TestUnfinalizedMetadataCrashCopy(t *testing.T) {
	indexer := newTestMetadataIndexer(t, true)

	const slot = phase0.Slot(40)
	rootA, rootB := phase0.Root{0xa}, phase0.Root{0xb}
	blockA, _ := indexer.blockCache.createOrGetBlock(rootA, slot)
	blockB, _ := indexer.blockCache.createOrGetBlock(rootB, slot+1)
	insertTestUnfinalizedBlock(t, blockA)
	insertTestUnfinalizedBlock(t, blockB)

	indexer.executionProofCache.trackBlock(slot, rootA)
	addTestProofs(indexer.executionProofCache, rootA, testRpcProof(1, rootA, 64))

	// nothing left the cache yet: the index value comes from the live data
	assert.Nil(t, blockA.GetMetadata())
	assert.Equal(t, int16(1), indexer.executionProofCache.getBlockProofCount(blockA))

	indexer.persistUnfinalizedMetadata()
	assert.Equal(t, 1, countUnfinalizedMetadataRows(t), "one proof")
	// a tick without changes writes nothing
	assert.Empty(t, indexer.executionProofCache.collectDirtyEntries())

	// retired metadata kinds (1, 3, 4) left in the DB are ignored on restore
	require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
		for _, kind := range []dbtypes.UnfinalizedMetadataKind{1, 3, 4} {
			if err := db.UpsertUnfinalizedMetadata(context.Background(), tx, &dbtypes.UnfinalizedMetadata{
				Slot: uint64(slot),
				Kind: kind,
				Key:  []byte{byte(kind)},
				Data: []byte{0x01, 0x02},
			}); err != nil {
				return err
			}
		}
		return nil
	}))

	// a new start restores the window from the copies
	restarted := newTestMetadataIndexer(t, true)
	blockA, _ = restarted.blockCache.createOrGetBlock(rootA, slot)
	blockB, _ = restarted.blockCache.createOrGetBlock(rootB, slot+1)
	blockA.isInUnfinalizedDb, blockB.isInUnfinalizedDb = true, true
	restarted.restoreUnfinalizedMetadata(slot-2, slot+2)
	require.Len(t, restarted.executionProofCache.getProofs(rootA), 1)
	assert.Equal(t, uint32(64), restarted.executionProofCache.getProofs(rootA)[0].DataSize)
	assert.Equal(t, byte(63), restarted.executionProofCache.getProofs(rootA)[0].ProofData[63])
	// the blocks of the window are queued for further proofs
	assert.NotNil(t, restarted.executionProofCache.entries[rootB])
	// restored items are not written again
	assert.Empty(t, restarted.executionProofCache.collectDirtyEntries())

	// a block far enough ahead opens the flush window
	rootC := phase0.Root{0xc}
	restarted.blockCache.createOrGetBlock(rootC, slot+20)
	restarted.executionProofCache.trackBlock(slot+20, rootC)
	require.NoError(t, restarted.blockBidCache.checkAndFlush())

	// the index values are in the blocks and their rows
	require.NotNil(t, blockA.GetMetadata())
	assert.Equal(t, &BlockMetadata{ProofCount: 1}, blockA.GetMetadata())
	require.NotNil(t, blockB.GetMetadata())
	assert.Equal(t, &BlockMetadata{ProofCount: 0}, blockB.GetMetadata())
	assert.Equal(t, int16(1), restarted.executionProofCache.getBlockProofCount(blockA))
	assert.Empty(t, restarted.executionProofCache.getProofs(rootA), "the proof bytes left memory")
	rowA := db.GetUnfinalizedBlock(context.Background(), rootA[:], false, false, false)
	require.NotNil(t, rowA)
	assert.Equal(t, blockA.encodedMetadata(), rowA.Metadata)

	// the proof copy is gone (the 3 synthetic retired rows remain until cleanup)
	assert.Equal(t, 3, countUnfinalizedMetadataRows(t))
	stored, err := blockdb.GlobalBlockDb.GetSlotMeta(context.Background(), uint64(slot), btypes.SlotMetaFlagAll)
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Len(t, stored.ExecutionProofs, 1)

	// another start restores the values with the blocks, without any lookup
	third := newTestMetadataIndexer(t, true)
	blockA, _ = third.blockCache.createOrGetBlock(rootA, slot)
	require.NoError(t, blockA.restoreMetadata(rowA.Metadata))
	assert.Equal(t, &BlockMetadata{ProofCount: 1}, blockA.GetMetadata())
	third.restoreUnfinalizedMetadata(slot-2, slot+40)
	assert.Equal(t, int16(1), third.executionProofCache.getBlockProofCount(blockA))

	// a block the cache never held is unknown before the cutoff, nothing after it
	syncBlock := newBlock(nil, phase0.Root{0xd}, slot, 0)
	assert.Equal(t, dbtypes.MetadataUnknown, third.executionProofCache.getBlockProofCount(syncBlock))
	liveBlock, _ := third.blockCache.createOrGetBlock(phase0.Root{0xe}, slot+30)
	assert.Equal(t, int16(0), third.executionProofCache.getBlockProofCount(liveBlock))

	// the retention of copies needs the chain specs; without them nothing is dropped
	third.cleanupUnfinalizedMetadata(slot + 40)
	assert.Equal(t, 3, countUnfinalizedMetadataRows(t))
}

// BlockMetadata encodes as v2 (proof count only) while still decoding legacy
// v1 rows that carried retired fields before the proof count.
func TestBlockMetadataEncodingV1Compat(t *testing.T) {
	v2 := (&BlockMetadata{ProofCount: 5}).encode()
	require.Len(t, v2, blockMetadataSize)
	assert.Equal(t, byte(blockMetadataVersion), v2[0])

	decoded, err := decodeBlockMetadata(v2)
	require.NoError(t, err)
	assert.Equal(t, &BlockMetadata{ProofCount: 5}, decoded)

	// Legacy v1 layout: [version=1, retired_field_1(2), retired_field_2(2), proofCount(2)]
	v1 := make([]byte, blockMetadataSizeV1)
	v1[0] = blockMetadataVersionV1
	binary.LittleEndian.PutUint16(v1[1:3], 3)
	binary.LittleEndian.PutUint16(v1[3:5], 2)
	binary.LittleEndian.PutUint16(v1[5:7], 7)

	decodedV1, err := decodeBlockMetadata(v1)
	require.NoError(t, err)
	assert.Equal(t, &BlockMetadata{ProofCount: 7}, decodedV1)

	_, err = decodeBlockMetadata([]byte{99, 0, 0})
	assert.Error(t, err)
}

// Without a blockdb the copies are the store: the flush drops the data from
// memory and keeps the copies, which serve the slot views.
func TestUnfinalizedMetadataWithoutBlockDb(t *testing.T) {
	indexer := newTestMetadataIndexer(t, false)

	const slot = phase0.Slot(50)
	rootA := phase0.Root{0xa}
	blockA, _ := indexer.blockCache.createOrGetBlock(rootA, slot)

	indexer.executionProofCache.trackBlock(slot, rootA)
	addTestProofs(indexer.executionProofCache, rootA, testRpcProof(2, rootA, 32))
	indexer.persistUnfinalizedMetadata()
	assert.Equal(t, 1, countUnfinalizedMetadataRows(t))

	objects, touched, dropped := indexer.executionProofCache.dropBefore(slot+3, false, false)
	assert.Empty(t, objects)
	assert.Len(t, touched, 1)
	assert.Equal(t, []uint64{uint64(slot)}, dropped)
	indexer.metadataCutoff.Store(uint64(slot + 3))

	assert.Equal(t, &BlockMetadata{ProofCount: 1}, blockA.GetMetadata())
	assert.Empty(t, indexer.executionProofCache.getProofs(rootA))
	assert.Equal(t, int16(1), indexer.executionProofCache.getBlockProofCount(blockA))

	proofs := indexer.executionProofCache.loadStoredProofs(context.Background(), slot, rootA, true)
	require.Len(t, proofs, 1)
	assert.Len(t, proofs[0].ProofData, 32)
	assert.Equal(t, uint32(32), proofs[0].DataSize)
	proofs = indexer.executionProofCache.loadStoredProofs(context.Background(), slot, rootA, false)
	require.Len(t, proofs, 1)
	assert.Nil(t, proofs[0].ProofData)
}
