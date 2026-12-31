//go:build unit

package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestChannelQualityAttemptRetention(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	cache := NewChannelQualityCache(db)
	store := cache.(service.ChannelQualityAttemptStore)
	ctx := t.Context()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	failed := &service.DrawingAttempt{CreatedAt: at, Raw: "<svg><desc>" + strings.Repeat("绘图", 32*1024) + "</desc><animate/></svg>", Failure: "svgInvalid", Detail: "unsupported element"}
	row := service.ChannelQuality{GroupID: 9, CheckedAt: &at, Attempt: failed, Failures: map[string]string{"pelican": "svgInvalid"}}
	require.NoError(t, cache.Save(ctx, "monitor", row, 24*time.Hour))
	attempts, err := store.Attempts(ctx, "monitor", 9, at.Unix())
	require.NoError(t, err)
	require.Equal(t, []service.DrawingAttempt{*failed}, attempts)
	latest, err := cache.Load(ctx, "monitor")
	require.NoError(t, err)
	require.Nil(t, latest.Attempt)
	history, err := cache.History(ctx, "monitor", 9)
	require.NoError(t, err)
	require.Nil(t, history[0].Attempt)

	// A successful retry replaces only the PNG and score, retaining the failed source.
	success := service.DrawingAttempt{CreatedAt: time.Now().UTC(), Raw: "<svg/>"}
	require.NoError(t, store.SaveAttempt(ctx, "monitor", 9, at.Unix(), success))
	row.Attempt, row.PNG, row.HasImage, row.Failures = nil, []byte("png"), true, nil
	require.NoError(t, cache.(service.ChannelQualityImageWriter).ReplaceImage(ctx, "monitor", row))
	attempts, err = store.Attempts(ctx, "monitor", 9, at.Unix())
	require.NoError(t, err)
	require.Equal(t, []service.DrawingAttempt{success, *failed}, attempts)
	for _, key := range []struct {
		monitor      string
		group, stamp int64
	}{
		{"other", 9, at.Unix()}, {"monitor", 10, at.Unix()}, {"monitor", 9, at.Unix() + 1},
	} {
		rows, err := store.Attempts(ctx, key.monitor, key.group, key.stamp)
		require.NoError(t, err)
		require.Empty(t, rows)
	}
	for i := 0; i < service.DrawingAttemptLimit+2; i++ {
		require.NoError(t, store.SaveAttempt(ctx, "monitor", 9, at.Unix(), success))
	}
	attempts, err = store.Attempts(ctx, "monitor", 9, at.Unix())
	require.NoError(t, err)
	require.Len(t, attempts, service.DrawingAttemptLimit)
	ttl := server.TTL(qualityAttemptKey("monitor", 9, at.Unix()))
	require.LessOrEqual(t, ttl, 23*time.Hour)
	require.Greater(t, ttl, 23*time.Hour-time.Minute)
	server.FastForward(23 * time.Hour)
	attempts, err = store.Attempts(ctx, "monitor", 9, at.Unix())
	require.NoError(t, err)
	require.Empty(t, attempts)
	require.ErrorIs(t, store.SaveAttempt(ctx, "monitor", 9, time.Now().Add(-25*time.Hour).Unix(), success), service.ErrQualitySampleExpired)
}
