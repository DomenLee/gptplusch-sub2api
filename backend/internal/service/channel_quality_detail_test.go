//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type qualityHistoryStore struct {
	*qualityStore
	rows   []ChannelQuality
	images map[int64][]byte
	reads  []int64
}

func (s *qualityHistoryStore) History(_ context.Context, _ string, group int64) ([]ChannelQuality, error) {
	if group != 9 {
		return nil, errors.New("unexpected group")
	}
	return slices.Clone(s.rows), nil
}

func (s *qualityHistoryStore) Image(_ context.Context, _ string, group, at int64) ([]byte, error) {
	if group != 9 {
		return nil, errors.New("unexpected group")
	}
	s.reads = append(s.reads, at)
	image, ok := s.images[at]
	if !ok {
		return nil, errors.New("image expired")
	}
	return image, nil
}

func TestChannelQualityRecentHistory(t *testing.T) {
	for _, count := range []int{0, 1, 2, 4} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			svc, store, _ := qualityFixture(t)
			cache := &qualityHistoryStore{qualityStore: store, images: map[int64][]byte{}}
			svc.quality.cache = cache
			store.key = svc.quality.resultKey(&store.monitor, parseChannelQualitySettings(""))
			store.result = ChannelQuality{GroupID: 9}
			now := time.Now().UTC().Truncate(qualityInterval)
			for i := 0; i < count; i++ {
				at := now.Add(time.Duration(i) * qualityInterval)
				r := ChannelQuality{
					GroupID: 9, CheckedAt: &at, Status: "incomplete", HasImage: true,
					Scores:   map[string]int{"candy": 100, "logic": 100, "code": 100, "pelican": 1},
					Failures: map[string]string{"pelican": "reviewer"},
				}
				// The second newest attempt failed. It must remain visible.
				if i == count-2 {
					r.HasImage = false
					r.Failures["pelican"] = "render"
				} else {
					cache.images[at.Unix()] = []byte(fmt.Sprint(i))
				}
				cache.rows = append(cache.rows, r)
			}
			detail := svc.QualityDetail(context.Background(), 5, 0)
			require.NotNil(t, detail)
			require.False(t, detail.Failed)
			require.Len(t, detail.Recent, min(3, count))
			require.Len(t, detail.History, count)
			require.Empty(t, detail.Image, "initial response only contains recent images")
			for i, image := range detail.Recent {
				require.Equal(t, now.Add(time.Duration(count-1-i)*qualityInterval).Unix(), image.At)
				if i == 1 {
					require.Equal(t, "render", image.Failure)
					require.Empty(t, image.Image)
				} else {
					require.Empty(t, image.Failure)
					require.NotEmpty(t, image.Image)
				}
				row := detail.History[i]
				require.Equal(t, "passed", row.Status)
				require.Equal(t, 100.0, *row.Score)
				require.NotContains(t, row.Scores, "pelican")
			}
			if count == 4 {
				require.Len(t, cache.reads, 2, "read only the two available images in the latest three attempts")
				cache.reads = nil
				selected := svc.QualityDetail(context.Background(), 5, now.Unix())
				require.Equal(t, now.Unix(), selected.SampleAt)
				require.Equal(t, []byte("0"), selected.Image)
				require.Len(t, selected.Recent, 3, "selecting history must not replace recent results")
				require.Len(t, cache.reads, 3)
			}
		})
	}
}

func TestChannelQualityImageFailureAndLegacyScores(t *testing.T) {
	svc, store, _ := qualityFixture(t)
	now := time.Now().UTC()
	cached := ChannelQuality{
		GroupID: 9, CheckedAt: &now, HasImage: true, Status: "drawing",
		Scores:   map[string]int{"candy": 100, "logic": 100, "code": 100, "pelican": 30},
		Streak:   map[string]int{"pelican": 3},
		Failures: map[string]string{"pelican": "reviewer"},
	}
	cache := &qualityHistoryStore{qualityStore: store, rows: []ChannelQuality{cached}}
	svc.quality.cache = cache
	store.key = svc.quality.resultKey(&store.monitor, parseChannelQualitySettings(""))
	store.result = cached
	latest := svc.quality.latest(context.Background(), &store.monitor)
	require.Equal(t, "passed", latest.Status)
	require.Equal(t, 100.0, *latest.Score)
	require.Empty(t, latest.Streak)
	require.Empty(t, latest.Failures)
	require.Equal(t, 30, cached.Scores["pelican"], "read projection must not mutate stored scores")
	require.Equal(t, "reviewer", cached.Failures["pelican"])

	detail := svc.QualityDetail(context.Background(), 5, 0)
	require.True(t, detail.Failed)
	require.Len(t, detail.Recent, 1)
	require.Equal(t, now.Unix(), detail.Recent[0].At)
	require.Equal(t, "imageLoad", detail.Recent[0].Failure)
	require.Equal(t, "passed", detail.History[0].Status)

	cached.Scores["logic"] = 0
	cached.Streak["logic"] = 3
	require.Equal(t, "weak", cached.withoutLegacyDrawingScore().Status)
	cached.Scores["code"] = 0
	cached.Streak["code"] = 3
	require.Equal(t, "suspect", cached.withoutLegacyDrawingScore().Status)
}
