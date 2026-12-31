package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/deneb"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	dynssz "github.com/pk910/dynamic-ssz"
	"github.com/stretchr/testify/require"
)

// TestAPIMevBlocksV1BlobCounts checks that every MEV block reports its own blob count: the
// slots query returns rows in no particular order and skips unknown hashes, and blocks that
// are not finalized yet are only known to the indexer cache.
func TestAPIMevBlocksV1BlobCounts(t *testing.T) {
	blockHash := func(b byte) phase0.Hash32 { return phase0.Hash32{b} }
	blocks := []struct {
		slot      uint64
		hash      phase0.Hash32
		blobCount uint64
		inDb      bool
		inCache   bool
	}{
		// hashes ascend with the slot, while the API lists the newest slot first
		{slot: 10, hash: blockHash(0x01), blobCount: 1, inDb: true},
		{slot: 11, hash: blockHash(0x02), blobCount: 2, inDb: true},
		{slot: 12, hash: blockHash(0x03)}, // never proposed, so there is no blob count
		{slot: 13, hash: blockHash(0x04), blobCount: 4, inDb: true},
		{slot: 100, hash: blockHash(0x05), blobCount: 5, inCache: true},
	}

	setupSlotsPaginationService(t, func(tx *sqlx.Tx) error {
		mevBlocks := make([]*dbtypes.MevBlock, 0, len(blocks))
		for _, block := range blocks {
			root := phase0.Root{byte(block.slot), 3}
			mevBlocks = append(mevBlocks, &dbtypes.MevBlock{SlotNumber: block.slot, BlockHash: block.hash[:], BuilderPubkey: []byte{}, FeeRecipient: []byte{}, BlockValue: []byte{}})
			if block.inDb {
				if err := db.InsertSlot(t.Context(), tx, &dbtypes.Slot{Slot: block.slot, Root: root[:], StateRoot: root[:], Status: dbtypes.Canonical, EthBlockHash: block.hash[:], BlobCount: block.blobCount}); err != nil {
					return err
				}
			}
			if block.inCache {
				if err := insertCachedDenebBlock(t, tx, root, phase0.Slot(block.slot), block.hash, block.blobCount); err != nil {
					return err
				}
			}
		}
		return db.InsertMevBlocks(t.Context(), tx, mevBlocks)
	})

	rec := httptest.NewRecorder()
	APIMevBlocksV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/mev_blocks", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var response APIMevBlocksResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	require.NotNil(t, response.Data)

	want := map[string]uint64{}
	for _, block := range blocks {
		want[fmt.Sprintf("0x%x", block.hash[:])] = block.blobCount
	}
	got := map[string]uint64{}
	for _, block := range response.Data.MevBlocks {
		got[block.BlockHash] = block.BlobCount
	}
	require.Equal(t, want, got)
}

// insertCachedDenebBlock stores an unfinalized block, which the indexer restores into its cache.
func insertCachedDenebBlock(t *testing.T, tx *sqlx.Tx, root phase0.Root, slot phase0.Slot, blockHash phase0.Hash32, blobCount uint64) error {
	t.Helper()

	header := &all.SignedBeaconBlockHeader{Version: spec.DataVersionPhase0, Message: &phase0.BeaconBlockHeader{Slot: slot}}
	headerSSZ, err := header.MarshalSSZ()
	if err != nil {
		return err
	}
	block := &all.SignedBeaconBlock{Version: spec.DataVersionDeneb, Message: &all.BeaconBlock{Slot: slot, Body: &all.BeaconBlockBody{
		ETH1Data:           &phase0.ETH1Data{BlockHash: make([]byte, 32)},
		ExecutionPayload:   &all.ExecutionPayload{BlockHash: blockHash},
		BlobKZGCommitments: make([]deneb.KZGCommitment, blobCount),
	}}}
	blockVer, blockSSZ, err := beacon.MarshalSignedBeaconBlockSSZ(dynssz.NewDynSsz(nil), block, false, true)
	if err != nil {
		return err
	}
	return db.InsertUnfinalizedBlock(t.Context(), tx, &dbtypes.UnfinalizedBlock{Root: root[:], Slot: uint64(slot), HeaderVer: 1, HeaderSSZ: headerSSZ, BlockVer: blockVer, BlockSSZ: blockSSZ, ForkId: 1})
}
