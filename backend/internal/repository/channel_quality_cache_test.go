//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestChannelQualityCache(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx := context.Background()
	cache := NewChannelQualityCache(db)
	for _, want := range []bool{true, false} {
		claimed, err := cache.Claim(ctx, "test", time.Hour)
		require.NoError(t, err)
		require.Equal(t, want, claimed)
	}
	now := time.Now().UTC()
	zero := 0
	result := service.ChannelQuality{Status: "passed", Passed: 3, CheckedAt: &now, Review: &service.PelicanReview{Model: "gpt-6.3-astra", Score: &zero, Parts: []int{0, 0, 0, 0, 0}, Issues: []string{"pedals"}}}
	require.NoError(t, cache.Save(ctx, "test", result, time.Hour))
	got, err := cache.Load(ctx, "test")
	require.NoError(t, err)
	require.Equal(t, &result, got)
	server.FastForward(2 * time.Hour)
	got, err = cache.Load(ctx, "test")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestChannelQualityHistoryIsolation(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	cache := NewChannelQualityCache(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	for i := 49; i >= 0; i-- {
		stamp := now.Add(-time.Duration(i) * time.Minute)
		r := service.ChannelQuality{GroupID: 9, DefaultGroup: true, CheckedAt: &stamp, Status: "passed", HasImage: true, PNG: []byte("png")}
		require.NoError(t, cache.Save(ctx, "m", r, 24*time.Hour))
	}
	data, err := cache.LoadMany(ctx, []string{"m", "missing"})
	require.NoError(t, err)
	require.Len(t, data, 1)
	require.True(t, data["m"].DefaultGroup)
	require.Empty(t, data["m"].PNG)
	history, err := cache.History(ctx, "m", 9)
	require.NoError(t, err)
	require.Len(t, history, 48)
	require.Equal(t, now, *history[0].CheckedAt)
	require.Empty(t, history[0].PNG)
	other, err := cache.History(ctx, "m", 17)
	require.NoError(t, err)
	require.Empty(t, other)
	image, err := cache.Image(ctx, "m", 9, now.Unix())
	require.NoError(t, err)
	require.Equal(t, []byte("png"), image)
	_, err = cache.Image(ctx, "m", 17, now.Unix())
	require.ErrorIs(t, err, redis.Nil)
	server.FastForward(24 * time.Hour)
	_, err = cache.Image(ctx, "m", 9, now.Unix())
	require.ErrorIs(t, err, redis.Nil)
	history, err = cache.History(ctx, "m", 9)
	require.NoError(t, err)
	require.Empty(t, history)
}

func TestChannelQualityDirectGroups(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.ExpectQuery(`(?s)WITH ORDINALITY.*k.deleted_at IS NULL.*k.expires_at.*k.quota_used.*g.deleted_at IS NULL.*g.auto_route_enabled = FALSE`).WithArgs(sqlmock.AnyArg(), service.StatusActive, service.PlatformOpenAI).WillReturnRows(sqlmock.NewRows([]string{"pos", "id", "name", "platform", "status", "is_exclusive"}).AddRow(1, 17, "Group", service.PlatformOpenAI, service.StatusActive, true))
	groups, err := NewChannelQualityBindings(db).DirectGroups(context.Background(), []string{"missing", "sample"})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, int64(17), groups[1].ID)
	require.True(t, groups[1].IsExclusive)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestChannelQualityReplaceImage(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	cache := NewChannelQualityCache(db)
	writer := cache.(service.ChannelQualityImageWriter)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-time.Hour)
	row := service.ChannelQuality{GroupID: 9, CheckedAt: &old, HasImage: true, PNG: []byte("old"), Scores: map[string]int{"candy": 100}}
	require.NoError(t, cache.Save(ctx, "test", row, 24*time.Hour))
	latest := row
	latest.CheckedAt = &now
	latest.PNG = []byte("latest")
	require.NoError(t, cache.Save(ctx, "test", latest, 24*time.Hour))
	row.PNG = []byte("new")
	ttl := server.TTL(qualityHistoryKey("test", 9))
	require.NoError(t, writer.ReplaceImage(ctx, "test", row))
	got, err := cache.Load(ctx, "test")
	require.NoError(t, err)
	require.Equal(t, now, *got.CheckedAt)
	rows, err := cache.History(ctx, "test", 9)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, old, *rows[1].CheckedAt)
	require.Equal(t, row.Scores, rows[1].Scores)
	require.Equal(t, ttl, server.TTL(qualityHistoryKey("test", 9)))
	image, err := cache.Image(ctx, "test", 9, old.Unix())
	require.NoError(t, err)
	require.Equal(t, []byte("new"), image)
	latest.Scores = map[string]int{"candy": 50}
	require.NoError(t, writer.ReplaceImage(ctx, "test", latest))
	got, err = cache.Load(ctx, "test")
	require.NoError(t, err)
	require.Equal(t, 50, got.Scores["candy"])
	row.GroupID = 17
	require.ErrorIs(t, writer.ReplaceImage(ctx, "test", row), service.ErrQualitySampleExpired)
	server.FastForward(25 * time.Hour)
	row.GroupID = 9
	require.ErrorIs(t, writer.ReplaceImage(ctx, "test", row), service.ErrQualitySampleExpired)
}

func TestChannelQualitySharedGenerating(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	writer := NewChannelQualityCache(db).(*channelQualityCache)
	reader := NewChannelQualityCache(db).(*channelQualityCache)
	ctx := context.Background()
	require.NoError(t, writer.SetGenerating(ctx, "channel", 9, 123, true))
	states, err := reader.Generating(ctx, "channel", 9, []int64{123, 456})
	require.NoError(t, err)
	require.True(t, states[123])
	require.False(t, states[456])
	states, err = reader.Generating(ctx, "channel", 10, []int64{123})
	require.NoError(t, err)
	require.False(t, states[123])
	require.NoError(t, writer.SetGenerating(ctx, "channel", 9, 123, false))
	states, err = reader.Generating(ctx, "channel", 9, []int64{123})
	require.NoError(t, err)
	require.False(t, states[123])
	require.NoError(t, writer.SetGenerating(ctx, "channel", 9, 123, true))
	progress := service.DrawingProgress{Stage: "streaming", Started: 123456, Bytes: 2048}
	require.NoError(t, writer.SetProgress(ctx, "channel", 9, 123, progress))
	values, err := reader.Progress(ctx, "channel", 9, []int64{123, 456})
	require.NoError(t, err)
	require.Equal(t, &progress, values[123])
	require.Nil(t, values[456])
	server.FastForward(2 * time.Minute)
	states, err = reader.Generating(ctx, "channel", 9, []int64{123})
	require.NoError(t, err)
	require.True(t, states[123])
	server.FastForward(service.DrawingStateTTL - 2*time.Minute)
	states, err = reader.Generating(ctx, "channel", 9, []int64{123})
	require.NoError(t, err)
	require.False(t, states[123], "interrupted process must not leave permanent generating state")
}
