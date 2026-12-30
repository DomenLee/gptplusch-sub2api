package service

import (
	"context"
	"fmt"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrQualitySampleExpired = infraerrors.NotFound("QUALITY_SAMPLE_EXPIRED", "历史轮次已过期，请刷新渠道详情")

// ReplaceImage updates an existing round without adding history or moving the latest pointer.
type ChannelQualityImageWriter interface {
	ReplaceImage(context.Context, string, ChannelQuality) error
}

// Separate from the cooldown lock: completion clears this visible state immediately.
type ChannelQualityGenerationStore interface {
	SetGenerating(context.Context, string, int64, int64, bool) error
	Generating(context.Context, string, int64, []int64) (map[int64]bool, error)
}

func (s *ChannelMonitorService) RegeneratePelican(parent context.Context, id, at int64) (*ChannelQualityImage, error) {
	ctx, cancel := context.WithTimeout(parent, drawingBudget)
	defer cancel()
	q := s.quality
	if q == nil || !s.probeRuntime(ctx).ActiveProbesAllowed() {
		return nil, infraerrors.BadRequest("QUALITY_DISABLED", "渠道抽检未启用，请检查抽检设置")
	}
	writer, ok := q.cache.(ChannelQualityImageWriter)
	if !ok {
		return nil, infraerrors.BadRequest("QUALITY_UNAVAILABLE", "历史图片更新暂不可用")
	}
	state, ok := q.cache.(ChannelQualityGenerationStore)
	if !ok {
		return nil, infraerrors.BadRequest("QUALITY_UNAVAILABLE", "生成状态暂不可用，请稍后重试")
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
		return nil, infraerrors.BadRequest("QUALITY_DISABLED", "该渠道未启用抽检，请检查渠道配置")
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
		return nil, infraerrors.BadRequest("QUALITY_BINDING_CHANGED", "渠道分组已变更，请刷新详情并检查抽检配置")
	}
	rows, err := q.cache.History(ctx, key, group.ID)
	if err != nil {
		return nil, err
	}
	var result *ChannelQuality
	for _, row := range rows {
		if row.CheckedAt != nil && row.CheckedAt.Unix() == at && time.Since(*row.CheckedAt) < 24*time.Hour {
			copy := row.withoutLegacyDrawingScore()
			result = &copy
			break
		}
	}
	if result == nil {
		return nil, ErrQualitySampleExpired
	}
	// The original two-minute cooldown can expire while a long stream is still active.
	running, err := state.Generating(ctx, key, group.ID, []int64{at})
	if err != nil {
		return nil, err
	}
	if running[at] {
		return nil, infraerrors.Conflict("QUALITY_REGENERATING", "该轮次正在生成，请等待完成后刷新")
	}
	claimed, err := q.cache.Claim(ctx, fmt.Sprintf("regenerate:%s:%d", key, at), 2*time.Minute)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return nil, infraerrors.Conflict("QUALITY_REGENERATING", "该轮次正在生成或刚刚重试，请两分钟后刷新再试")
	}
	if err := state.SetGenerating(ctx, key, group.ID, at, true); err != nil {
		return nil, err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
		defer stop()
		_ = state.SetGenerating(cleanup, key, group.ID, at, false)
	}()
	// Only detach after admission. Reloading the page must not discard a billed
	// drawing; keep the original hard deadline and revalidate before saving.
	deadline, _ := ctx.Deadline()
	ctx, finish := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer finish()
	ctx = trackDrawing(ctx, q.cache, key, group.ID, at)
	start := time.Now()
	reportDrawing(ctx, "requesting", 0)
	text, code, err := q.request(ctx, &candidate, pelicanQuestion)
	if failure := drawingFailure(code, err); failure != "" {
		failure = map[string]string{
			"timeout": "请求超时", "limited": "请求限流", "configuration": "渠道配置异常",
			"truncated": "绘图内容不完整", "tooLarge": "绘图内容过大", "connection": "连接失败",
			"upstream": "上游服务异常", "unavailable": "模型请求失败", "svgInvalid": "SVG 格式不符合要求",
		}[failure]
		return nil, infraerrors.BadRequest("QUALITY_GENERATION_FAILED", "图片生成失败（"+failure+"），原结果已保留，请稍后重试")
	}
	reportDrawing(ctx, "rendering", len(text))
	png, err := q.render(ctx, text)
	result.DrawingMS = time.Since(start).Milliseconds()
	if err == errDrawingInvalid {
		return nil, infraerrors.BadRequest("QUALITY_INVALID_SVG", "SVG 格式不符合要求，原结果已保留，请稍后重试")
	}
	if err != nil || len(png) == 0 {
		return nil, infraerrors.BadRequest("QUALITY_RENDER_FAILED", "图片渲染失败，原结果已保留，请稍后重试")
	}
	// Recheck the runtime, model/key and direct binding before reviewing or committing.
	current, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	cfg, err = q.config(ctx)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil || !s.probeRuntime(ctx).ActiveProbesAllowed() || !q.matches(current, cfg) || q.resultKey(current, cfg) != key || !cfg.includes(group.ID, defaultQualityGroup(group.Name)) {
		return nil, infraerrors.Conflict("QUALITY_CONFIGURATION_CHANGED", "抽检配置已变更，请刷新后重试")
	}
	bindings, err = s.QualityBindings(ctx, []*ChannelMonitor{&candidate})
	if err != nil {
		return nil, err
	}
	if bindings[id] == nil || bindings[id].ID != group.ID {
		return nil, infraerrors.Conflict("QUALITY_BINDING_CHANGED", "渠道分组已变更，请刷新后重试")
	}
	result.PNG, result.HasImage, result.Review = png, true, nil
	result.DefaultGroup = defaultQualityGroup(group.Name)
	delete(result.Failures, "pelican")
	s.reviewPelican(ctx, result, []int64{group.ID}, candidate.PrimaryModel)
	result.summarize()
	if err := writer.ReplaceImage(ctx, key, *result); err != nil {
		return nil, err
	}
	return &ChannelQualityImage{At: at, Image: png, Review: result.Review}, nil
}
