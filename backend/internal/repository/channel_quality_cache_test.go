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
