package repository

import (
	"context"
	"database/sql"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type channelQualityBindings struct{ db *sql.DB }

func NewChannelQualityBindings(db *sql.DB) service.ChannelQualityBindings {
	if db == nil {
		return nil
	}
	return channelQualityBindings{db}
}

// 批量查询当前直接绑定，按输入序号关联结果，不取回密钥或用户资料。
// auto_route_enabled 是扩展列，普通 APIKey 的 WithGroup 不加载该列。
func (b channelQualityBindings) DirectGroups(ctx context.Context, keys []string) (map[int]*service.Group, error) {
	out := make(map[int]*service.Group)
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT input.pos - 1, g.id, g.name, g.platform, g.status, g.is_exclusive
		FROM unnest($1::text[]) WITH ORDINALITY AS input(value, pos)
		JOIN api_keys k ON k.key = input.value
		JOIN groups g ON g.id = k.group_id
		WHERE k.deleted_at IS NULL AND k.status = $2
		  AND (k.expires_at IS NULL OR k.expires_at > NOW())
		  AND (k.quota <= 0 OR k.quota_used < k.quota)
		  AND g.deleted_at IS NULL AND g.status = $2
		  AND g.platform = $3 AND g.auto_route_enabled = FALSE`, pq.Array(keys), service.StatusActive, service.PlatformOpenAI)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pos int
		var g service.Group
		if err := rows.Scan(&pos, &g.ID, &g.Name, &g.Platform, &g.Status, &g.IsExclusive); err != nil {
			return nil, err
		}
		out[pos] = &g
	}
	return out, rows.Err()
}
