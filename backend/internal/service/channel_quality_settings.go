package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const SettingKeyChannelQuality = "channel_monitor_quality"

// nil 仅匹配默认分组；空切片表示管理员明确关闭全部抽检。
type ChannelQualitySettings struct {
	legacyMonitorID int64   // 仅未保存过后台配置时兼容旧版指定的监控
	GroupIDs        []int64 `json:"group_ids"`
	JudgeMonitorID  int64   `json:"judge_monitor_id"`           // 仅兼容旧配置及历史缓存键
	PelicanJudgeID  int64   `json:"pelican_judge_id,omitempty"` // 独立开关，避免旧配置自动产生评审费用
}

func (c ChannelQualitySettings) Validate() error {
	if c.JudgeMonitorID < 0 || c.PelicanJudgeID < 0 || len(c.GroupIDs) > 32 {
		return errors.New("choose at most 32 quality groups and a valid judge monitor")
	}
	seen := map[int64]bool{}
	for _, id := range c.GroupIDs {
		if id <= 0 || seen[id] {
			return errors.New("invalid or duplicate quality group ID")
		}
		seen[id] = true
	}
	return nil
}

func parseChannelQualitySettings(raw string) ChannelQualitySettings {
	var c ChannelQualitySettings
	if raw == "" {
		mid := strings.TrimSpace(os.Getenv("SUB2API_PRO3X_MONITOR_ID"))
		gid := strings.TrimSpace(os.Getenv("SUB2API_PRO3X_GROUP_ID"))
		if mid == "" && gid == "" {
			return c
		}
		monitor, e1 := strconv.ParseInt(mid, 10, 64)
		group, e2 := strconv.ParseInt(gid, 10, 64)
		if e1 != nil || e2 != nil || monitor <= 0 || group <= 0 {
			return ChannelQualitySettings{GroupIDs: []int64{}}
		}
		return ChannelQualitySettings{legacyMonitorID: monitor, GroupIDs: []int64{group}}
	}
	if json.Unmarshal([]byte(raw), &c) != nil || c.Validate() != nil {
		return ChannelQualitySettings{GroupIDs: []int64{}}
	}
	return c
}

func qualityGroupName(groupName string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("-_·/()（）【】[]", r) {
			return -1
		}
		return unicode.ToLower(r)
	}, groupName)
}

func defaultQualityGroup(groupName string) bool {
	name := qualityGroupName(groupName)
	return name == "pro3x不降智" || name == "不降智ultrafastpro3x"
}

func (q *channelQualityProbe) config(ctx context.Context) (ChannelQualitySettings, error) {
	vals, err := q.settings.GetMultiple(ctx, []string{SettingKeyChannelQuality})
	if err != nil {
		return ChannelQualitySettings{}, err
	}
	return parseChannelQualitySettings(vals[SettingKeyChannelQuality]), nil
}
