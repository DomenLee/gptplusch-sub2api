package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// 默认开关只影响可见性，不改变同组历史的缓存键。该标记不下发到用户 API。
type cachedQuality struct {
	service.ChannelQuality
	Default bool `json:"default_group,omitempty"`
}

func decodeQuality(data []byte) (*service.ChannelQuality, error) {
	var value cachedQuality
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	value.DefaultGroup = value.Default
	return &value.ChannelQuality, nil
}

type channelQualityCache struct{ db *redis.Client }

func NewChannelQualityCache(db *redis.Client) service.ChannelQualityCache {
	if db == nil {
		return nil
	}
	return &channelQualityCache{db: db}
}

func (c *channelQualityCache) Claim(ctx context.Context, slot string, ttl time.Duration) (bool, error) {
	return c.db.SetNX(ctx, "channel_quality:slot:"+slot, "1", ttl).Result()
}

func (c *channelQualityCache) Save(ctx context.Context, key string, result service.ChannelQuality, ttl time.Duration) error {
	data, err := json.Marshal(cachedQuality{result, result.DefaultGroup})
	if err != nil {
		return err
	}
	_, err = c.db.TxPipelined(ctx, func(tx redis.Pipeliner) error {
		tx.Set(ctx, "channel_quality:latest:"+key, data, ttl)
		history := qualityHistoryKey(key, result.GroupID)
		tx.LPush(ctx, history, data)
		tx.LTrim(ctx, history, 0, 47)
		tx.Expire(ctx, history, ttl)
		if result.CheckedAt != nil && len(result.PNG) > 0 {
			tx.Set(ctx, qualityImageKey(key, result.GroupID, result.CheckedAt.Unix()), result.PNG, ttl)
		}
		return nil
	})
	return err
}

func (c *channelQualityCache) Load(ctx context.Context, key string) (*service.ChannelQuality, error) {
	data, err := c.db.Get(ctx, "channel_quality:latest:"+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeQuality(data)
}

func qualityHistoryKey(key string, group int64) string {
	return fmt.Sprintf("channel_quality:history:%s:%d", key, group)
}
func qualityImageKey(key string, group, at int64) string {
	return fmt.Sprintf("channel_quality:image:%s:%d:%d", key, group, at)
}

func (c *channelQualityCache) LoadMany(ctx context.Context, keys []string) (map[string]*service.ChannelQuality, error) {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = "channel_quality:latest:" + k
	}
	values, err := c.db.MGet(ctx, names...).Result()
	if err != nil {
		return nil, err
	}
	out := make(map[string]*service.ChannelQuality)
	for i, v := range values {
		if s, ok := v.(string); ok {
			if r, err := decodeQuality([]byte(s)); err == nil {
				out[keys[i]] = r
			}
		}
	}
	return out, nil
}

func (c *channelQualityCache) History(ctx context.Context, key string, group int64) ([]service.ChannelQuality, error) {
	rows, err := c.db.LRange(ctx, qualityHistoryKey(key, group), 0, 47).Result()
	if err != nil {
		return nil, err
	}
	out := make([]service.ChannelQuality, 0, len(rows))
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, row := range rows {
		var r service.ChannelQuality
		if json.Unmarshal([]byte(row), &r) == nil && r.GroupID == group && r.CheckedAt != nil && r.CheckedAt.After(cutoff) {
			out = append(out, r)
		}
	}
	return out, nil
}
func (c *channelQualityCache) Image(ctx context.Context, key string, group, at int64) ([]byte, error) {
	return c.db.Get(ctx, qualityImageKey(key, group, at)).Bytes()
}
