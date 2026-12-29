//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPelicanReviewScoring(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		image     int
		composite float64
	}{
		{`{"parts":[8,8,20,20,18],"issues":["beak","frame","saddle","handlebar","pedals"]}`, 50, 80},
		{`{"parts":[17,16,19,17,16],"issues":[]}`, 85, 94},
		{`{"parts":[0,0,0,0,0],"issues":[]}`, 0, 60},
	} {
		review := &PelicanReview{}
		require.True(t, review.grade(tc.raw))
		require.Equal(t, tc.image, *review.Score)
		row := ChannelQuality{Scores: map[string]int{"candy": 100, "logic": 100, "code": 100}, Review: review, HasImage: true}
		row.finish(nil)
		require.Equal(t, tc.composite, *row.Score)
		require.Equal(t, "passed", row.Status)
		require.Empty(t, row.Streak)
		require.Equal(t, tc.composite, *row.withoutLegacyDrawingScore().Score)
	}
	for _, raw := range []string{`{}`, `{"parts":[20,20,20,20,20]}`, `{"parts":[20,20,20,20,21],"issues":[]}`, `{"parts":[20,20,20,20,null],"issues":[]}`, `{"parts":[20,20,20,20,20],"issues":["foo"]}`, `{"parts":[20,20,20,20,20],"issues":["saddle","saddle"]}`} {
		var review PelicanReview
		require.False(t, review.grade(raw), raw)
		require.Nil(t, review.Score)
	}
	var prev *ChannelQuality
	for i, want := range []string{"rechecking", "rechecking", "weak"} {
		at := time.Unix(int64(i)*int64(qualityInterval/time.Second), 0)
		row := &ChannelQuality{GroupID: 9, CheckedAt: &at, Scores: map[string]int{"candy": 100, "logic": 100, "code": 0}, Review: &PelicanReview{Failure: "timeout"}}
		row.finish(prev)
		require.Equal(t, want, row.Status)
		require.Nil(t, row.Score)
		require.NotContains(t, row.Streak, "pelican")
		prev = row
	}
}

func pelicanFixture(t *testing.T) (*ChannelMonitorService, *qualityStore, *qualityKeys) {
	t.Helper()
	svc, store, keys := qualityFixture(t)
	keys.group.Name, keys.group.IsExclusive = "专属自用", true
	svc.quality.settings = qualitySettings{config: `{"group_ids":[17],"pelican_judge_id":5}`}
	svc.quality.render = func(_ context.Context, _ string) ([]byte, error) { return []byte("png"), nil }
	return svc, store, keys
}

func TestPelicanReviewAfterSample(t *testing.T) {
	svc, store, _ := pelicanFixture(t)
	q := svc.quality
	target := qualityTarget{monitor: ChannelMonitor{ID: 3, PrimaryModel: "tested", APIKey: "other", Enabled: true, Provider: MonitorProviderOpenAI}, groupID: 17}
	target.key = q.resultKey(&target.monitor, ChannelQualitySettings{})
	calls := 0
	q.request = func(_ context.Context, m *ChannelMonitor, prompt string) (string, int, error) {
		calls++
		require.Equal(t, "tested", m.PrimaryModel)
		return []string{"FINAL_ANSWER: 21", "drawing", "[0,0,0]", "0"}[calls-1], 200, nil
	}
	q.judge = func(_ context.Context, m *ChannelMonitor, png []byte) (string, int, error) {
		require.Equal(t, 4, calls)
		calls++
		require.Equal(t, "gpt-6.3-astra", m.PrimaryModel)
		require.Equal(t, "sample", m.APIKey)
		require.Equal(t, []byte("png"), png)
		return `{"parts":[10,10,10,10,10],"issues":[]}`, 200, nil
	}
	now := time.Now()
	for range 2 {
		require.NoError(t, svc.runQualitySample(t.Context(), target, now, func() bool { return true }))
	}
	require.Equal(t, "test", store.monitor.PrimaryModel)
	got := q.latest(t.Context(), &target.monitor)
	require.NotNil(t, got)
	require.Equal(t, 50, *got.Review.Score)
	require.Equal(t, "gpt-6.3-astra", got.Review.Model)
	// Expression "0" passes n=0..3 (8/100): 30 + 20 + 0 + 1.2.
	require.Equal(t, map[string]int{"candy": 100, "logic": 0, "code": 8}, got.Scores)
	require.Equal(t, 51.2, *got.Score)
	require.Equal(t, "rechecking", got.Status)
	require.Equal(t, 5, calls, "deduplication and reads must not trigger another review")
}

func TestPelicanReviewBinding(t *testing.T) {
	svc, store, keys := pelicanFixture(t)
	require.Error(t, (ChannelQualitySettings{PelicanJudgeID: -1}).Validate())
	svc.quality.judge = func(context.Context, *ChannelMonitor, []byte) (string, int, error) {
		t.Fatal("unexpected judge request")
		return "", 0, nil
	}
	check := func(groups []int64, model string) *PelicanReview {
		row := ChannelQuality{HasImage: true, PNG: []byte("png")}
		svc.reviewPelican(t.Context(), &row, groups, "tested", model)
		return row.Review
	}
	require.Equal(t, "judgeSelf", check([]int64{9}, "tested").Failure)
	require.Equal(t, "judgeSelf", check(nil, "openai/gpt-6.3-astra-2026-12-11").Failure)
	deselected := ChannelQuality{GroupID: 18, HasImage: true, PNG: []byte("png")}
	svc.reviewPelican(t.Context(), &deselected, []int64{18}, "tested")
	require.Empty(t, deselected.Review.Model)
	require.Nil(t, deselected.Review.Score)
	keys.group.IsExclusive = false
	require.Equal(t, "reviewer", check(nil, "tested").Failure)
	keys.group.IsExclusive = true
	keys.group.Name = "专属自用备用"
	store.monitor.GroupName = "专属自用"
	require.Equal(t, "reviewer", check(nil, "tested").Failure)
	keys.group.Name = "自用"
	require.Equal(t, "gpt-6.3-astra", PelicanJudgeModel(&keys.group))
	keys.group.AutoRouteEnabled = true
	require.Equal(t, "reviewer", check(nil, "tested").Failure)
	keys.group.AutoRouteEnabled = false
	store.monitor.Endpoint = "https://another.example"
	require.Equal(t, "reviewer", check(nil, "tested").Failure)
	store.monitor.Endpoint = "https://gateway.example"
	store.monitor.Enabled = false
	require.Equal(t, "reviewer", check(nil, "tested").Failure)
	store.monitor.Enabled = true
	svc.quality.settings = qualitySettings{config: `{"judge_monitor_id":5}`}
	require.Nil(t, check(nil, "tested"))
}

func TestPelicanReviewFailure(t *testing.T) {
	svc, _, _ := pelicanFixture(t)
	calls := 0
	for _, tc := range []struct {
		status  int
		failure string
	}{{200, "invalid"}, {429, "limited"}, {504, "timeout"}, {500, "unavailable"}} {
		svc.quality.judge = func(context.Context, *ChannelMonitor, []byte) (string, int, error) {
			calls++
			return "bad", tc.status, nil
		}
		row := ChannelQuality{HasImage: true, PNG: []byte("png"), Scores: map[string]int{"candy": 100, "logic": 100, "code": 100}}
		svc.reviewPelican(t.Context(), &row, nil, "tested")
		row.finish(nil)
		require.Equal(t, tc.failure, row.Review.Failure)
		require.Nil(t, row.Score)
		require.Equal(t, "passed", row.Status)
		require.Equal(t, []byte("png"), row.PNG)
	}
	row := ChannelQuality{Failures: map[string]string{"pelican": "render"}}
	svc.reviewPelican(t.Context(), &row, nil, "tested")
	require.Equal(t, "render", row.Review.Failure)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	row = ChannelQuality{HasImage: true, PNG: []byte("png")}
	svc.reviewPelican(ctx, &row, nil, "tested")
	require.Equal(t, "timeout", row.Review.Failure)
	require.Equal(t, 4, calls)
}
