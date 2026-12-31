package handlers

import (
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/services"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/utils"
)

// TestInitiatedDepositsPageAmountFilter checks that the page filter takes ETH amounts and
// keeps them in ETH for the form and the page links.
func TestInitiatedDepositsPageAmountFilter(t *testing.T) {
	previousConfig, previousService := utils.Config, services.GlobalBeaconService
	utils.Config = &types.Config{}
	services.GlobalBeaconService = nil
	db.MustInitDB(&types.DatabaseConfig{Engine: "sqlite", Sqlite: &types.SqliteDatabaseConfig{File: filepath.Join(t.TempDir(), "deposits.sqlite")}})
	t.Cleanup(func() {
		db.MustCloseDB()
		utils.Config = previousConfig
		services.GlobalBeaconService = previousService
	})
	require.NoError(t, db.ApplyEmbeddedDbSchema(-2))
	services.InitChainService(t.Context(), logrus.New())

	const oneEth, fullDeposit = uint64(1_000_000_000), uint64(32_000_000_000)
	require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
		deposits := []*dbtypes.DepositTx{}
		for i, amount := range []uint64{oneEth, fullDeposit} {
			deposits = append(deposits, &dbtypes.DepositTx{
				Index: uint64(i), BlockRoot: []byte{byte(i)}, PublicKey: make([]byte, 48), WithdrawalCredentials: make([]byte, 32),
				Amount: amount, Signature: []byte{}, TxHash: []byte{byte(i)}, TxSender: []byte{}, TxTarget: []byte{}, ValidSignature: 1,
			})
		}
		return db.InsertDepositTxs(t.Context(), tx, deposits)
	}))

	cases := []struct {
		name                 string
		minAmount, maxAmount uint64
		want                 []uint64
	}{
		{"unfiltered", 0, 0, []uint64{oneEth, fullDeposit}},
		{"min 32 ETH", 32, 0, []uint64{fullDeposit}},
		{"max 1 ETH", 0, 1, []uint64{oneEth}},
		{"min exceeds the gwei range", 32_000_000_000, 0, []uint64{}},
		{"max exceeds the gwei range", 0, 32_000_000_000, []uint64{oneEth, fullDeposit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pageData, _ := buildFilteredInitiatedDepositsPageData(t.Context(), 1, 50, "", "", "", tc.minAmount, tc.maxAmount, 1, 1)
			got := []uint64{}
			for _, deposit := range pageData.Deposits {
				got = append(got, deposit.Amount)
			}
			require.ElementsMatch(t, tc.want, got)
			require.Equal(t, tc.minAmount, pageData.FilterMinAmount)
			require.Equal(t, tc.maxAmount, pageData.FilterMaxAmount)
		})
	}
}
