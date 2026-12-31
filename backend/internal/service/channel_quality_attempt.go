package service

import (
	"context"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Raw is model output, never markup for a browser. Keep attempts out of public summaries.
type DrawingAttempt struct {
	CreatedAt time.Time `json:"created_at"`
	Raw       string    `json:"raw"`
	Failure   string    `json:"failure,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	DrawingMS int64     `json:"drawing_ms"`
	Truncated bool      `json:"truncated,omitempty"`
}

type ChannelQualityAttemptStore interface {
	SaveAttempt(context.Context, string, int64, int64, DrawingAttempt) error
	Attempts(context.Context, string, int64, int64) ([]DrawingAttempt, error)
}

func newDrawingAttempt(start time.Time, raw, failure string, err error) *DrawingAttempt {
	a := &DrawingAttempt{CreatedAt: start.UTC(), Raw: raw, Failure: failure, DrawingMS: time.Since(start).Milliseconds()}
	// Keep the entire received source, including incomplete upstream output.
	a.Truncated = failure == "tooLarge" || failure == "truncated"
	if errors.Is(err, errDrawingInvalid) {
		a.Detail = err.Error()
	}
	return a
}

// DrawingAttempts is exposed only by the admin route, under the current monitor/key/group.
func (s *ChannelMonitorService) DrawingAttempts(ctx context.Context, id, at int64) ([]DrawingAttempt, error) {
	if at <= 0 || time.Since(time.Unix(at, 0)) >= 24*time.Hour || time.Unix(at, 0).After(time.Now()) {
		return nil, ErrQualitySampleExpired
	}
	q := s.quality
	if q == nil {
		return nil, ErrQualitySampleExpired
	}
	store, ok := q.cache.(ChannelQualityAttemptStore)
	if !ok {
		return nil, infraerrors.BadRequest("QUALITY_UNAVAILABLE", "绘图原文暂不可用，请稍后重试")
	}
	m, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	cfg, err := q.config(ctx)
	if err != nil {
		return nil, err
	}
	if !q.matches(m, cfg) {
		return nil, ErrQualitySampleExpired
	}
	key := q.resultKey(m, cfg)
	candidate := *m
	s.decryptInPlace(&candidate)
	bindings, err := s.QualityBindings(ctx, []*ChannelMonitor{&candidate})
	if err != nil {
		return nil, err
	}
	group := bindings[id]
	if group == nil || !cfg.includes(group.ID, defaultQualityGroup(group.Name)) {
		return nil, ErrQualitySampleExpired
	}
	return store.Attempts(ctx, key, group.ID, at)
}
