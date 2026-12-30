package service

import (
	"context"
	"slices"
	"time"
)

type ChannelQualityDetail struct {
	Scheduled *DrawingProgress      `json:"scheduled,omitempty"`
	History   []ChannelQuality      `json:"history"`
	Recent    []ChannelQualityImage `json:"recent"`
	SampleAt  int64                 `json:"sample_at,omitempty"`
	Image     []byte                `json:"image,omitempty"`
	Failed    bool                  `json:"failed,omitempty"`
}

type ChannelQualityImage struct {
	Regenerating bool           `json:"regenerating,omitempty"`
	At           int64          `json:"at"`
	Image        []byte         `json:"image,omitempty"`
	Failure      string         `json:"failure,omitempty"`
	Review       *PelicanReview `json:"pelican_review,omitempty"`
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
	slices.SortStableFunc(rows, func(a, b ChannelQuality) int {
		if a.CheckedAt == nil {
			if b.CheckedAt == nil {
				return 0
			}
			return 1
		}
		if b.CheckedAt == nil {
			return -1
		}
		return b.CheckedAt.Compare(*a.CheckedAt)
	})
	d := &ChannelQualityDetail{History: rows, Recent: []ChannelQualityImage{}}
	stamps := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.CheckedAt != nil {
			stamps = append(stamps, row.CheckedAt.Unix())
		}
	}
	var generating map[int64]bool
	var progress map[int64]*DrawingProgress
	if store, ok := q.cache.(drawingStore); ok {
		progress, err = store.Progress(ctx, key, latest.GroupID, append(stamps, 0))
		if err != nil {
			return failed
		}
		d.Scheduled = progress[0]
	} else if state, ok := q.cache.(ChannelQualityGenerationStore); ok {
		generating, err = state.Generating(ctx, key, latest.GroupID, stamps)
		if err != nil {
			return failed
		}
	}
	for i := range rows {
		rows[i] = rows[i].withoutLegacyDrawingScore()
		if rows[i].CheckedAt != nil {
			at := rows[i].CheckedAt.Unix()
			rows[i].Progress = progress[at]
			rows[i].Regenerating = generating[at] || progress[at] != nil
		}
		r := rows[i]
		if r.CheckedAt == nil {
			continue
		}
		stamp := r.CheckedAt.Unix()
		// 最近三轮包含生成失败的轮次，避免跳过失败后造成“连续成功”的错觉。
		if len(d.Recent) >= 3 && stamp != at {
			continue
		}
		image := ChannelQualityImage{At: stamp, Failure: r.Failures["pelican"], Review: r.Review, Regenerating: r.Regenerating}
		if r.HasImage && !r.Regenerating {
			image.Image, err = q.cache.Image(ctx, key, r.GroupID, stamp)
			if err != nil || len(image.Image) == 0 {
				image.Failure = "imageLoad"
				d.Failed = true
			}
		}
		if len(d.Recent) < 3 {
			d.Recent = append(d.Recent, image)
		}
		if stamp == at {
			d.SampleAt, d.Image = stamp, image.Image
		}
	}
	return d
}
