package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestForcePriorityBindingCompareAndReplace(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c := &gatewayCache{rdb: client}
	ctx := context.Background()
	replacement := service.StickyBindingReplacement{Key: "primary", LegacyKey: "legacy", ReadLegacy: true, ExpectedID: 1, AccountID: 2, TTL: time.Hour, LegacyWriteTTL: time.Minute}
	require.NoError(t, c.SetSessionAccountID(ctx, 3, "legacy", 1, time.Hour))
	require.NoError(t, c.ReplaceSessionBinding(ctx, 3, replacement))
	for _, key := range []string{"primary", "legacy"} {
		id, err := c.GetSessionAccountID(ctx, 3, key)
		require.NoError(t, err)
		require.EqualValues(t, 2, id)
	}
	require.Equal(t, time.Minute, server.TTL(buildSessionKey(3, "legacy")))
	require.NoError(t, c.SetSessionAccountID(ctx, 3, "primary", 4, time.Hour))
	replacement.ExpectedID = 2
	require.NoError(t, c.ReplaceSessionBinding(ctx, 3, replacement))
	id, err := c.GetSessionAccountID(ctx, 3, "primary")
	require.NoError(t, err)
	require.EqualValues(t, 4, id)
}
