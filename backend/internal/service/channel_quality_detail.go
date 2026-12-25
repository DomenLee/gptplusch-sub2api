package service

import (
	"context"
	"time"
)

type ChannelQualityDetail struct {
	History     []ChannelQuality `json:"history"`
	SampleAt    int64            `json:"sample_at,omitempty"`
	Image       []byte           `json:"image,omitempty"`
	ReferenceAt int64            `json:"reference_at,omitempty"`
	Reference   []byte           `json:"reference,omitempty"`
	Failed      bool             `json:"failed,omitempty"`
}

// 只有主动打开详情时才读图片，列表刷新以及 15/30 天可用率请求不附带图片。
func (s *ChannelMonitorService) QualityDetail(ctx context.Context, id, at int64) *ChannelQualityDetail {
	q := s.quality
	if q == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	failed := &ChannelQualityDetail{Failed: true}
	m, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return failed
	}
	c, err := q.config(ctx)
	if err != nil {
		return failed
	}
	if !q.matches(m, c) {
		return nil
	}
	key := q.resultKey(m, c)
	latest, err := q.cache.Load(ctx, key)
	if err != nil {
		return failed
	}
	if latest == nil || !c.includes(latest.GroupID, latest.DefaultGroup) {
		return nil
	}
	rows, err := q.cache.History(ctx, key, latest.GroupID)
	if err != nil {
		return failed
	}
	d := &ChannelQualityDetail{History: rows}
	if at == 0 && len(rows) > 0 {
		at = rows[0].CheckedAt.Unix()
	}
	for _, r := range rows {
		if !r.HasImage {
			continue
		}
		stamp := r.CheckedAt.Unix()
		if stamp == at {
			d.SampleAt = stamp
			d.Image, err = q.cache.Image(ctx, key, r.GroupID, stamp)
			if err != nil {
				d.Failed = true
			}
		}
		// 仅采用更早的真实高分样本，不将当前结果或手绘示意图标成标准答案。
		if stamp < at && d.ReferenceAt == 0 && r.Scores["pelican"] >= 90 {
			d.ReferenceAt = stamp
			d.Reference, err = q.cache.Image(ctx, key, r.GroupID, stamp)
			if err != nil {
				d.Failed = true
			}
		}
	}
	return d
}
