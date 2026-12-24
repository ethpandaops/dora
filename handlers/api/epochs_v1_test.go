package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethpandaops/dora/db"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The epoch list reports the stored epoch summary, and only slots that are
// already due can count as missed.
//
// Runs on the service of TestAPISlotsV1Pagination (current slot 127 in epoch 3,
// epoch 2 finalized and in the database): background updaters outlive a service,
// so starting a second one in this package trips the race detector.
func testAPIEpochsV1Summary(t *testing.T) {
	require.NoError(t, db.RunDBTransaction(func(tx *sqlx.Tx) error {
		ctx := context.Background()
		if _, err := tx.ExecContext(ctx, "UPDATE slots SET sync_participation = 0.75 WHERE slot >= 64 AND slot < 96 AND status = $1", dbtypes.Canonical); err != nil {
			return err
		}
		return db.InsertEpoch(ctx, tx, &dbtypes.Epoch{
			Epoch:             2,
			ValidatorCount:    100,
			ValidatorBalance:  3300,
			Eligible:          3200,
			VotedTarget:       3040,
			VotedHead:         2880,
			VotedTotal:        3072,
			SyncParticipation: 0.75,
		})
	}))

	list := func(query string) []*APIEpochInfo {
		rec := httptest.NewRecorder()
		APIEpochsV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/epochs?"+query, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var response APIEpochsResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		require.NotNil(t, response.Data)
		return response.Data.Epochs
	}

	epochs := list("epoch=3&limit=2")
	require.Len(t, epochs, 2)

	finalized := epochs[1]
	require.Equal(t, uint64(2), finalized.Epoch)
	assert.Equal(t, uint64(100), finalized.Validators)
	assert.Equal(t, uint64(3300), finalized.ValidatorBalance)
	assert.Equal(t, uint64(3200), finalized.EligibleEther)
	assert.Equal(t, uint64(3040), finalized.TargetVoted)
	assert.Equal(t, uint64(2880), finalized.HeadVoted)
	assert.Equal(t, uint64(3072), finalized.TotalVoted)
	assert.Equal(t, float64(96), finalized.VoteParticipation)
	assert.Equal(t, float64(75), finalized.SyncParticipation)

	// Past slots without a block (100, 105, ..., 125) are missed.
	assert.Equal(t, uint64(6), epochs[0].MissedBlocks)

	// Slots of an epoch that has not started yet are not.
	future := list("epoch=4&limit=1")
	require.Len(t, future, 1)
	assert.Zero(t, future[0].MissedBlocks)
}
