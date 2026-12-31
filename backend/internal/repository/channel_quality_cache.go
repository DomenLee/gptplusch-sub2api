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
		if result.Attempt != nil && result.CheckedAt != nil {
			if err := queueDrawingAttempt(ctx, tx, key, result.GroupID, result.CheckedAt.Unix(), *result.Attempt, ttl); err != nil {
				return err
			}
		}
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

func qualityGeneratingKey(key string, group, at int64) string {
	return fmt.Sprintf("channel_quality:generating:%s:%d:%d", key, group, at)
}

func (c *channelQualityCache) SetGenerating(ctx context.Context, key string, group, at int64, active bool) error {
	name := qualityGeneratingKey(key, group, at)
	if !active {
		return c.db.Del(ctx, name).Err()
	}
	return c.db.Set(ctx, name, "1", service.DrawingStateTTL).Err()
}

func (c *channelQualityCache) Generating(ctx context.Context, key string, group int64, stamps []int64) (map[int64]bool, error) {
	progress, err := c.Progress(ctx, key, group, stamps)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool)
	for at := range progress {
		out[at] = true
	}
	return out, nil
}

func (c *channelQualityCache) SetProgress(ctx context.Context, key string, group, at int64, p service.DrawingProgress) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return c.db.Set(ctx, qualityGeneratingKey(key, group, at), data, service.DrawingStateTTL).Err()
}

func (c *channelQualityCache) Progress(ctx context.Context, key string, group int64, stamps []int64) (map[int64]*service.DrawingProgress, error) {
	out := make(map[int64]*service.DrawingProgress)
	if len(stamps) == 0 {
		return out, nil
	}
	names := make([]string, len(stamps))
	for i, at := range stamps {
		names[i] = qualityGeneratingKey(key, group, at)
	}
	values, err := c.db.MGet(ctx, names...).Result()
	if err != nil {
		return nil, err
	}
	for i, value := range values {
		raw, ok := value.(string)
		if !ok {
			continue
		}
		var p service.DrawingProgress
		if raw == "1" || json.Unmarshal([]byte(raw), &p) == nil {
			out[stamps[i]] = &p
		}
	}
	return out, nil
}

func (c *channelQualityCache) ReplaceImage(ctx context.Context, key string, result service.ChannelQuality) error {
	if result.CheckedAt == nil || len(result.PNG) == 0 {
		return service.ErrQualitySampleExpired
	}
	history := qualityHistoryKey(key, result.GroupID)
	latest := "channel_quality:latest:" + key
	data, err := json.Marshal(cachedQuality{result, result.DefaultGroup})
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		err = c.db.Watch(ctx, func(tx *redis.Tx) error {
			rows, err := tx.LRange(ctx, history, 0, 47).Result()
			if err != nil {
				return err
			}
			index := -1
			for i, raw := range rows {
				row, err := decodeQuality([]byte(raw))
				if err == nil && row.GroupID == result.GroupID && row.CheckedAt != nil && row.CheckedAt.Equal(*result.CheckedAt) {
					index = i
					break
				}
			}
			ttl, err := tx.PTTL(ctx, history).Result()
			if err != nil {
				return err
			}
			if index < 0 || ttl <= 0 || time.Since(*result.CheckedAt) >= 24*time.Hour {
				return service.ErrQualitySampleExpired
			}
			raw, err := tx.Get(ctx, latest).Bytes()
			if err != nil && !errors.Is(err, redis.Nil) {
				return err
			}
			current, _ := decodeQuality(raw)
			updateLatest := current != nil && current.GroupID == result.GroupID && current.CheckedAt != nil && current.CheckedAt.Equal(*result.CheckedAt)
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.LSet(ctx, history, int64(index), data)
				pipe.Set(ctx, qualityImageKey(key, result.GroupID, result.CheckedAt.Unix()), result.PNG, min(ttl, 24*time.Hour-time.Since(*result.CheckedAt)))
				if updateLatest {
					pipe.SetArgs(ctx, latest, data, redis.SetArgs{KeepTTL: true})
				}
				return nil
			})
			return err
		}, history, latest)
		if !errors.Is(err, redis.TxFailedErr) {
			return err
		}
	}
	return err
}
