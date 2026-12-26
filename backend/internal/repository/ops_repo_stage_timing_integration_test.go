//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestStageTimingUsageAssociationAndTTL(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	usage := newUsageLogRepositoryWithSQL(client, integrationDB)
	repo := &opsRepository{db: integrationDB}
	// The usage writer commits outside a test transaction. Clean up in reverse
	// order so subsequent scheduler and dashboard tests see no fixture rows.
	cleanup := func(query string, id int64) {
		t.Cleanup(func() {
			_, err := integrationDB.ExecContext(ctx, query, id)
			require.NoError(t, err)
		})
	}
	id := uuid.NewString()
	user := mustCreateUser(t, client, &service.User{Email: id + "@example.com"})
	cleanup("DELETE FROM users WHERE id = $1", user.ID)
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "test-" + id, Name: "timing"})
	cleanup("DELETE FROM api_keys WHERE id = $1", key.ID)
	account := mustCreateAccount(t, client, &service.Account{Name: "timing-" + id})
	cleanup("DELETE FROM accounts WHERE id = $1", account.ID)
	cleanup("DELETE FROM usage_logs WHERE api_key_id = $1", key.ID)
	cleanup("DELETE FROM ops_response_stages WHERE usage_id IN (SELECT id FROM usage_logs WHERE api_key_id = $1)", key.ID)
	now := time.Now()
	var records []service.StageRecord
	for i, ms := range []int64{10, 30, 80} {
		req := uuid.NewString()
		created := now.Add(-time.Duration(i+1) * time.Minute)
		row := &service.UsageLog{UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, Model: "timing-model", RequestID: req, CreatedAt: created, Stream: true, InputTokens: 1, OutputTokens: 2}
		require.NoError(t, usage.CreateBestEffort(ctx, row))
		records = append(records, service.StageRecord{RequestID: req, KeyID: key.ID, Created: created, Sample: service.StageSample{MS: map[string]int64{"wait": ms}}})
	}
	f := service.StageFilter{Start: now.Add(-7 * 24 * time.Hour), End: now, Account: account.ID, Model: "timing-model"}
	stale := records[0]
	stale.Created = now
	require.NoError(t, repo.SaveStages(ctx, []service.StageRecord{stale}))
	summary, err := repo.StageSummary(ctx, f)
	require.NoError(t, err)
	require.Empty(t, summary)
	require.NoError(t, repo.SaveStages(ctx, records))
	require.NoError(t, repo.SaveStages(ctx, records))
	summary, err = repo.StageSummary(ctx, f)
	require.NoError(t, err)
	require.Equal(t, []service.StagePercentile{{Stage: "wait", Count: 3, P50: 30, P90: 80, P99: 80}}, summary)
	req := records[0].RequestID
	got, err := repo.FindStage(ctx, req, key.ID)
	require.NoError(t, err)
	require.Equal(t, &records[0].Sample, got)
	got, err = repo.FindStage(ctx, req, key.ID+1)
	require.NoError(t, err)
	require.Nil(t, got)
	_, err = integrationDB.ExecContext(ctx, `UPDATE ops_response_stages SET created_at=now()-interval '168 hours' WHERE usage_id=(SELECT id FROM usage_logs WHERE request_id=$1 AND api_key_id=$2)`, req, key.ID)
	require.NoError(t, err)
	got, err = repo.FindStage(ctx, req, key.ID)
	require.NoError(t, err)
	require.Nil(t, got)
	f.Start = now.Add(-200 * time.Hour)
	summary, err = repo.StageSummary(ctx, f)
	require.NoError(t, err)
	require.Len(t, summary, 1)
	require.EqualValues(t, 2, summary[0].Count)
	require.NoError(t, repo.PurgeStages(ctx))
	var kept, details int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT count(*),count(s.usage_id) FROM usage_logs u LEFT JOIN ops_response_stages s ON s.usage_id=u.id WHERE u.api_key_id=$1`, key.ID).Scan(&kept, &details))
	require.Equal(t, 3, kept)
	require.Equal(t, 2, details)
}
