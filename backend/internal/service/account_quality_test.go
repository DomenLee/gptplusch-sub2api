//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountQualityHistory(t *testing.T) {
	ctx := context.Background()
	account := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token"}}
	repo := &openAIAccountTestRepo{}
	repo.accountsByID = map[int64]*Account{9: account}
	upstream := &queuedHTTPUpstream{}
	for range 4 {
		upstream.responses = append(upstream.responses, newJSONResponse(http.StatusOK, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"[0,0,0]\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"))
	}
	cache := &qualityHistoryStore{qualityStore: &qualityStore{}, images: map[int64][]byte{}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, qualityCache: cache}
	result, err := svc.RunAccountQuality(ctx, 9, "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, int64(9), result.AccountID)
	require.Len(t, upstream.requests, 4)
	body, err := io.ReadAll(upstream.requests[1].Body)
	require.NoError(t, err)
	require.Equal(t, pelicanQuestion, gjson.GetBytes(body, "input.0.content.0.text").String())
	require.Equal(t, "render", result.Quality.Failures["pelican"])
	require.NotContains(t, result.Quality.Scores, "pelican")
	require.Contains(t, result.Quality.Scores, "logic")
	account.UpdatedAt = time.Now()
	for i := range 4 {
		at := time.Now().Add(-time.Duration(i) * time.Minute)
		cache.rows = append(cache.rows, ChannelQuality{CheckedAt: &at, GroupID: 9, HasImage: true})
		cache.images[at.Unix()] = []byte{byte(i)}
	}
	latest, err := svc.AccountQualityDetail(ctx, 9, "gpt-5.4")
	require.NoError(t, err)
	require.Len(t, latest.Recent, 3)
	require.Equal(t, []byte{0}, latest.Recent[0].Image)
	other, err := svc.AccountQualityDetail(ctx, 9, "other")
	require.NoError(t, err)
	require.Empty(t, other.Recent)
	require.Len(t, upstream.requests, 4)
	require.NotEqual(t, cache.key, accountQualityKey(&Account{ID: 10, Credentials: account.Credentials}, "gpt-5.4"))
}

func TestAccountQualityRejectsUnsupportedTargets(t *testing.T) {
	parent := int64(1)
	for _, tc := range []struct {
		account Account
		model   string
	}{
		{Account{Platform: PlatformOpenAI, ParentAccountID: &parent}, "text"},
		{Account{Platform: PlatformGemini}, "text"},
		{Account{Platform: PlatformOpenAI}, "gpt-image-1"},
		{Account{Platform: PlatformOpenAI, Credentials: map[string]any{"model_mapping": map[string]any{"alias": "gpt-image-1"}}}, "alias"},
	} {
		repo := &openAIAccountTestRepo{}
		repo.accountsByID = map[int64]*Account{9: &tc.account}
		svc := &AccountTestService{accountRepo: repo, qualityCache: &qualityStore{}}
		_, err := svc.RunAccountQuality(context.Background(), 9, tc.model)
		require.Error(t, err)
		_, err = svc.AccountQualityDetail(context.Background(), 9, tc.model)
		require.Error(t, err)
	}
}

func TestAccountQualityPelicanReview(t *testing.T) {
	monitor, _, _ := pelicanFixture(t)
	account := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1, Credentials: map[string]any{"access_token": "test-token"}, GroupIDs: []int64{17}}
	repo := &openAIAccountTestRepo{}
	repo.accountsByID = map[int64]*Account{9: account}
	upstream := &queuedHTTPUpstream{}
	for range 4 {
		upstream.responses = append(upstream.responses, newJSONResponse(http.StatusOK, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"[0,0,0]\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"))
	}
	cache := &qualityHistoryStore{qualityStore: &qualityStore{}, images: map[int64][]byte{}}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, qualityCache: cache, qualityMonitor: monitor}
	calls := 0
	monitor.quality.judge = func(_ context.Context, m *ChannelMonitor, png []byte) (string, int, error) {
		calls++
		require.Len(t, upstream.requests, 4)
		require.Equal(t, "gpt-6.3-astra", m.PrimaryModel)
		require.Equal(t, []byte("png"), png)
		return `{"parts":[17,16,19,17,16],"issues":[]}`, 200, nil
	}
	result, err := svc.RunAccountQuality(t.Context(), 9, "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, 85, *result.Quality.Review.Score)
	cache.rows = []ChannelQuality{cache.result}
	cache.images[cache.result.CheckedAt.Unix()] = cache.result.PNG
	detail, err := svc.AccountQualityDetail(t.Context(), 9, "gpt-5.4")
	require.NoError(t, err)
	require.Len(t, detail.Recent, 1)
	require.Equal(t, result.Quality.Review, detail.Recent[0].Review)
	require.Equal(t, 1, calls)
}
