package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/indexer/beacon"
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/jmoiron/sqlx"
	dynssz "github.com/pk910/dynamic-ssz"
	"github.com/stretchr/testify/require"
)

// TestAPIDepositsAmountFilter checks that min_amount and max_amount are gwei amounts, both for
// deposits in the database and for recent deposits that are only in the indexer cache.
func TestAPIDepositsAmountFilter(t *testing.T) {
	const oneEth, fullDeposit = uint64(1_000_000_000), uint64(32_000_000_000)

	setupSlotsPaginationService(t, func(tx *sqlx.Tx) error {
		for i, amount := range []uint64{oneEth, fullDeposit} {
			index := uint64(i)
			pubkey := append([]byte{byte(i + 1)}, make([]byte, 47)...)
			if err := db.InsertDeposits(t.Context(), tx, []*dbtypes.Deposit{{
				Index: &index, SlotNumber: 64 + index, SlotRoot: []byte{byte(i)}, PublicKey: pubkey,
				WithdrawalCredentials: make([]byte, 32), Amount: amount, ForkId: 1,
			}}); err != nil {
				return err
			}
			if err := db.InsertDepositTxs(t.Context(), tx, []*dbtypes.DepositTx{{
				Index: index, BlockRoot: []byte{byte(i)}, PublicKey: pubkey, WithdrawalCredentials: make([]byte, 32),
				Amount: amount, Signature: []byte{}, TxHash: []byte{byte(i)}, TxSender: make([]byte, 20), TxTarget: make([]byte, 20),
				ValidSignature: 1, ForkId: 1,
			}}); err != nil {
				return err
			}
		}
		return insertCachedDepositBlock(t, tx, 100, oneEth, fullDeposit)
	})

	amounts := func(t *testing.T, handler http.HandlerFunc, query string) []uint64 {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/?with_valid=1&"+query, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var response struct {
			Data struct {
				Deposits []struct {
					Amount uint64 `json:"amount"`
				} `json:"deposits"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		result := []uint64{}
		for _, deposit := range response.Data.Deposits {
			result = append(result, deposit.Amount)
		}
		return result
	}

	cases := []struct {
		name, query string
		want        []uint64
	}{
		{"unfiltered", "", []uint64{oneEth, fullDeposit}},
		{"min 32 ETH", "min_amount=32000000000", []uint64{fullDeposit}},
		{"min above 32 ETH", "min_amount=32000000001", []uint64{}},
		{"max 1 ETH", "max_amount=1000000000", []uint64{oneEth}},
		{"max below 1 ETH", "max_amount=999999999", []uint64{}},
		{"range", "min_amount=1000000001&max_amount=32000000000", []uint64{fullDeposit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("transactions", func(t *testing.T) {
				require.ElementsMatch(t, tc.want, amounts(t, APIDepositsTransactionsV1, tc.query))
			})
			t.Run("included", func(t *testing.T) {
				// every amount is included twice, once in the database and once in the cache
				require.ElementsMatch(t, append(tc.want, tc.want...), amounts(t, APIDepositsIncludedV1, tc.query))
			})
		})
	}
}

// insertCachedDepositBlock stores an unfinalized block with the given deposits, which the
// indexer restores into its cache.
func insertCachedDepositBlock(t *testing.T, tx *sqlx.Tx, slot phase0.Slot, amounts ...uint64) error {
	t.Helper()

	deposits := make([]*phase0.Deposit, 0, len(amounts))
	for i, amount := range amounts {
		proof := make([][]byte, 33)
		for j := range proof {
			proof[j] = make([]byte, 32)
		}
		deposits = append(deposits, &phase0.Deposit{Proof: proof, Data: &phase0.DepositData{
			PublicKey: phase0.BLSPubKey{byte(i + 1)}, WithdrawalCredentials: make([]byte, 32), Amount: phase0.Gwei(amount),
		}})
	}

	header := &all.SignedBeaconBlockHeader{Version: spec.DataVersionPhase0, Message: &phase0.BeaconBlockHeader{Slot: slot}}
	headerSSZ, err := header.MarshalSSZ()
	if err != nil {
		return err
	}
	block := &all.SignedBeaconBlock{Version: spec.DataVersionPhase0, Message: &all.BeaconBlock{Slot: slot, Body: &all.BeaconBlockBody{
		ETH1Data: &phase0.ETH1Data{BlockHash: make([]byte, 32)}, Deposits: deposits,
	}}}
	blockVer, blockSSZ, err := beacon.MarshalSignedBeaconBlockSSZ(dynssz.NewDynSsz(nil), block, false, true)
	if err != nil {
		return err
	}
	root := phase0.Root{byte(slot), 3}
	return db.InsertUnfinalizedBlock(t.Context(), tx, &dbtypes.UnfinalizedBlock{Root: root[:], Slot: uint64(slot), HeaderVer: 1, HeaderSSZ: headerSSZ, BlockVer: blockVer, BlockSSZ: blockSSZ, ForkId: 1})
}
