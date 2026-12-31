package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

func qualityAttemptKey(key string, group, at int64) string {
	return fmt.Sprintf("channel_quality:source:%s:%d:%d", key, group, at)
}

func queueDrawingAttempt(ctx context.Context, pipe redis.Pipeliner, key string, group, at int64, attempt service.DrawingAttempt, ttl time.Duration) error {
	ttl = min(ttl, time.Until(time.Unix(at, 0).Add(24*time.Hour)))
	if ttl <= 0 {
		return service.ErrQualitySampleExpired
	}
	data, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	name := qualityAttemptKey(key, group, at)
	pipe.LPush(ctx, name, data)
	pipe.LTrim(ctx, name, 0, service.DrawingAttemptLimit-1)
	pipe.Expire(ctx, name, ttl)
	return nil
}

func (c *channelQualityCache) SaveAttempt(ctx context.Context, key string, group, at int64, attempt service.DrawingAttempt) error {
	_, err := c.db.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		return queueDrawingAttempt(ctx, pipe, key, group, at, attempt, 24*time.Hour)
	})
	return err
}

func (c *channelQualityCache) Attempts(ctx context.Context, key string, group, at int64) ([]service.DrawingAttempt, error) {
	rows, err := c.db.LRange(ctx, qualityAttemptKey(key, group, at), 0, service.DrawingAttemptLimit-1).Result()
	if err != nil {
		return nil, err
	}
	out := make([]service.DrawingAttempt, 0, len(rows))
	for _, raw := range rows {
		var attempt service.DrawingAttempt
		if err := json.Unmarshal([]byte(raw), &attempt); err != nil {
			return nil, err
		}
		out = append(out, attempt)
	}
	return out, nil
}
