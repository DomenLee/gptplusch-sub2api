//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type regenerateStore struct {
	*qualityHistoryStore
	saved      *ChannelQuality
	generating bool
	attempts   []DrawingAttempt
	saveErr    error
	readKey    string
	readGroup  int64
}

func (s *regenerateStore) SaveAttempt(_ context.Context, _ string, _, _ int64, attempt DrawingAttempt) error {
	s.attempts = append(s.attempts, attempt)
	return s.saveErr
}

func (s *regenerateStore) Attempts(_ context.Context, key string, group, _ int64) ([]DrawingAttempt, error) {
	s.readKey, s.readGroup = key, group
	return s.attempts, nil
}

func (s *regenerateStore) SetGenerating(_ context.Context, _ string, _, _ int64, active bool) error {
	s.generating = active
	return nil
}

func TestChannelQualitySourceAccess(t *testing.T) {
	svc, repo, keys := qualityFixture(t)
	cache := &regenerateStore{qualityHistoryStore: &qualityHistoryStore{qualityStore: repo}, attempts: []DrawingAttempt{{Raw: "<svg/>"}}}
	svc.quality.cache = cache
	at := time.Now().Add(-time.Hour).Unix()
	rows, err := svc.DrawingAttempts(t.Context(), 5, at)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, svc.quality.resultKey(&repo.monitor, parseChannelQualitySettings("")), cache.readKey)
	require.Equal(t, int64(9), cache.readGroup)
	for _, stamp := range []int64{0, time.Now().Add(-25 * time.Hour).Unix(), time.Now().Add(time.Hour).Unix()} {
		_, err := svc.DrawingAttempts(t.Context(), 5, stamp)
		require.ErrorIs(t, err, ErrQualitySampleExpired)
	}
	keys.group.ID = 17
	cache.readKey = ""
	_, err = svc.DrawingAttempts(t.Context(), 5, at)
	require.ErrorIs(t, err, ErrQualitySampleExpired)
	require.Empty(t, cache.readKey, "changed bindings must not read old sources")
	keys.group.ID = 9
	repo.monitor.Enabled = false
	_, err = svc.DrawingAttempts(t.Context(), 5, at)
	require.ErrorIs(t, err, ErrQualitySampleExpired)
}
func (s *regenerateStore) Generating(_ context.Context, _ string, _ int64, stamps []int64) (map[int64]bool, error) {
	result := map[int64]bool{}
	for _, at := range stamps {
		result[at] = s.generating
	}
	return result, nil
}

func (s *regenerateStore) ReplaceImage(_ context.Context, _ string, result ChannelQuality) error {
	s.saved = &result
	return nil
}
func TestChannelQualityRegenerate(t *testing.T) {
	for _, scenario := range []string{"success", "missing", "binding", "request", "render", "invalid", "source-save", "disabled", "changed"} {
		t.Run(scenario, func(t *testing.T) {
			svc, store, keys := qualityFixture(t)
			at := time.Now().Add(-time.Hour).UTC()
			row := ChannelQuality{GroupID: 9, CheckedAt: &at, Scores: map[string]int{"candy": 100, "logic": 0, "code": 100}, Streak: map[string]int{"logic": 2}, Failures: map[string]string{"pelican": "render"}}
			cache := &regenerateStore{qualityHistoryStore: &qualityHistoryStore{qualityStore: store, rows: []ChannelQuality{row}}}
			svc.quality.cache = cache
			store.key = svc.quality.resultKey(&store.monitor, parseChannelQualitySettings(""))
			store.result = row
			calls := 0
			svc.quality.request = func(_ context.Context, m *ChannelMonitor, prompt string) (string, int, error) {
				calls++
				require.True(t, cache.generating)
				detail := svc.QualityDetail(context.Background(), 5, at.Unix())
				require.True(t, detail.History[0].Regenerating)
				require.True(t, detail.Recent[0].Regenerating)
				require.Empty(t, detail.Image)
				require.True(t, svc.quality.latest(context.Background(), &store.monitor).Regenerating)
				require.Equal(t, pelicanQuestion, prompt)
				require.Equal(t, "sample", m.APIKey)
				if scenario == "request" {
					return "", 429, nil
				}
				if scenario == "changed" {
					store.monitor.PrimaryModel = "changed"
				}
				return "svg", 200, nil
			}
			svc.quality.render = func(context.Context, string) ([]byte, error) {
				if scenario == "invalid" || scenario == "source-save" {
					return nil, validatePelican("<svg><animate/></svg>")
				}
				if scenario == "render" {
					return nil, errors.New("render")
				}
				return []byte("new png"), nil
			}
			switch scenario {
			case "missing":
				cache.rows = nil
			case "binding":
				keys.group.ID = 17
			case "disabled":
				store.monitor.Enabled = false
			case "source-save":
				cache.saveErr = errors.New("store unavailable")
			}
			image, err := svc.RegeneratePelican(context.Background(), 5, at.Unix())
			require.False(t, cache.generating, "completion or failure must clear shared state")
			if calls > 0 {
				require.Len(t, cache.attempts, 1)
				if scenario != "request" {
					require.Equal(t, "svg", cache.attempts[0].Raw)
				}
			}
			if scenario == "invalid" {
				require.Equal(t, "svgInvalid", cache.attempts[0].Failure)
				require.Contains(t, cache.attempts[0].Detail, "<animate>")
			}
			if scenario == "source-save" {
				require.ErrorContains(t, err, "原文保存失败")
			}
			if scenario != "success" {
				require.Error(t, err)
				require.Nil(t, cache.saved)
				if scenario == "missing" || scenario == "binding" || scenario == "disabled" {
					require.Zero(t, calls)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, []byte("new png"), image.Image)
			require.Equal(t, at, *cache.saved.CheckedAt)
			require.Equal(t, row.Scores, cache.saved.Scores)
			require.Equal(t, row.Streak, cache.saved.Streak)
			require.NotContains(t, cache.saved.Failures, "pelican")
			require.Equal(t, "render", row.Failures["pelican"])
			_, err = svc.RegeneratePelican(context.Background(), 5, at.Unix())
			require.Error(t, err)
			require.Equal(t, 1, calls)
		})
	}
}
