package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const qualityInterval = time.Hour

// 每小时整点运行，独立于普通探活频率和页面访问。停止时由 runner 取消并等待。
func (s *ChannelMonitorService) runQualityLoop(ctx context.Context) {
	for ctx.Err() == nil {
		next := time.Now().Truncate(qualityInterval).Add(qualityInterval)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case now := <-timer.C:
			if err := s.checkQuality(ctx, now.UTC()); err != nil && ctx.Err() == nil {
				slog.Warn("channel_quality: check monitor configuration and cache", "error", err)
			}
		}
	}
}

// 图片单独存储，列表和历史摘要只包含评分。
type ChannelQuality struct {
	Attempt      *DrawingAttempt   `json:"-"`
	DrawingMS    int64             `json:"drawing_ms,omitempty"`
	Progress     *DrawingProgress  `json:"progress,omitempty"`
	Regenerating bool              `json:"regenerating,omitempty"`
	DefaultGroup bool              `json:"-"`
	GroupID      int64             `json:"group_id"`
	Status       string            `json:"status"`
	Passed       int               `json:"passed"`
	CheckedAt    *time.Time        `json:"checked_at,omitempty"`
	Scores       map[string]int    `json:"scores,omitempty"`
	Failures     map[string]string `json:"failures,omitempty"`
	Streak       map[string]int    `json:"streak,omitempty"`
	Score        *float64          `json:"score,omitempty"`
	HasImage     bool              `json:"has_image,omitempty"`
	Review       *PelicanReview    `json:"pelican_review,omitempty"`
	PNG          []byte            `json:"-"`
}

type ChannelQualityCache interface {
	Claim(context.Context, string, time.Duration) (bool, error)
	Save(context.Context, string, ChannelQuality, time.Duration) error
	Load(context.Context, string) (*ChannelQuality, error)
	LoadMany(context.Context, []string) (map[string]*ChannelQuality, error)
	History(context.Context, string, int64) ([]ChannelQuality, error)
	Image(context.Context, string, int64, int64) ([]byte, error)
}

type ChannelQualityBindings interface {
	DirectGroups(context.Context, []string) (map[int]*Group, error)
}

type channelQualityProbe struct {
	cache    ChannelQualityCache
	keys     ChannelQualityBindings
	settings SettingRepository
	request  func(context.Context, *ChannelMonitor, string) (string, int, error)
	render   func(context.Context, string) ([]byte, error)
	judge    func(context.Context, *ChannelMonitor, []byte) (string, int, error)
}

func newChannelQualityProbe(cache ChannelQualityCache, keys ChannelQualityBindings, settings SettingRepository) *channelQualityProbe {
	if cache == nil || keys == nil || settings == nil {
		return nil
	}
	return &channelQualityProbe{cache: cache, keys: keys, settings: settings, request: requestQuality, render: renderPelican, judge: judgePelican}
}

func (q *channelQualityProbe) matches(m *ChannelMonitor, c ChannelQualitySettings) bool {
	if q == nil || m == nil || !m.Enabled || m.Provider != MonitorProviderOpenAI || defaultCheckMode(m.CheckMode) == MonitorCheckModeQuota {
		return false
	}
	if c.legacyMonitorID > 0 {
		return m.ID == c.legacyMonitorID
	}
	return c.GroupIDs == nil || len(c.GroupIDs) > 0
}

// 保留旧评审 ID 参与缓存键以继续读取已有图片；该配置不再触发视觉评分。
// 缓存键包含密文而非明文；切换模型或监控 Key 后不能沿用旧成绩。
func (q *channelQualityProbe) resultKey(m *ChannelMonitor, c ChannelQualitySettings) string {
	hash := sha256.Sum256([]byte(strings.Join([]string{m.Endpoint, m.APIMode, m.PrimaryModel, m.APIKey}, "\x00")))
	return fmt.Sprintf("v2:%d:%d:%x", m.ID, c.JudgeMonitorID, hash[:16])
}

func (q *channelQualityProbe) latestBatch(ctx context.Context, monitors []*ChannelMonitor) map[int64]*ChannelQuality {
	if q == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, err := q.config(ctx)
	if err != nil {
		return nil
	}
	ids := map[string]int64{}
	keys := []string{}
	for _, m := range monitors {
		if q.matches(m, c) {
			k := q.resultKey(m, c)
			keys = append(keys, k)
			ids[k] = m.ID
		}
	}
	if len(keys) == 0 {
		return nil
	}
	data, err := q.cache.LoadMany(ctx, keys)
	if err != nil {
		slog.Warn("channel_quality: read failed")
		return nil
	}
	out := map[int64]*ChannelQuality{}
	if c.legacyMonitorID > 0 {
		out[c.legacyMonitorID] = &ChannelQuality{Status: "pending", GroupID: c.GroupIDs[0]}
	}
	for k, r := range data {
		if r == nil || !c.includes(r.GroupID, r.DefaultGroup) {
			continue
		}
		if r.CheckedAt == nil || time.Since(*r.CheckedAt) > qualityInterval+5*time.Minute {
			r = &ChannelQuality{GroupID: r.GroupID, Status: "stale", CheckedAt: r.CheckedAt}
		}
		view := r.withoutLegacyDrawingScore()
		if state, ok := q.cache.(ChannelQualityGenerationStore); ok && r.CheckedAt != nil {
			generating, err := state.Generating(ctx, k, r.GroupID, []int64{r.CheckedAt.Unix()})
			if err == nil {
				view.Regenerating = generating[r.CheckedAt.Unix()]
			}
		}
		out[ids[k]] = &view
	}
	return out
}

// 兼容已缓存的四项成绩，不改写历史，也不把缺少绘图评分当成抽检未完成。
func (r ChannelQuality) withoutLegacyDrawingScore() ChannelQuality {
	if r.Scores == nil && r.Failures == nil {
		return r
	}
	r.Scores = maps.Clone(r.Scores)
	r.Streak = maps.Clone(r.Streak)
	r.Failures = maps.Clone(r.Failures)
	delete(r.Scores, "pelican")
	delete(r.Streak, "pelican")
	if r.HasImage {
		delete(r.Failures, "pelican")
	}
	r.summarize()
	return r
}

func (c ChannelQualitySettings) includes(id int64, isDefault bool) bool {
	if c.GroupIDs == nil {
		return isDefault
	}
	return slices.Contains(c.GroupIDs, id)
}

// 只在定时任务、管理员主动打开设置面板时核对本站绑定；用户读卡片不解密、不请求上游。
func (s *ChannelMonitorService) QualityBindings(ctx context.Context, monitors []*ChannelMonitor) (map[int64]*Group, error) {
	out := make(map[int64]*Group)
	q := s.quality
	if q == nil {
		return out, nil
	}
	base, err := q.settings.GetValue(ctx, SettingKeyAPIBaseURL)
	// API 地址留空时，客户端使用本站域名。只信任管理员保存的前端地址，不从请求头推断。
	if errors.Is(err, ErrSettingNotFound) || (err == nil && strings.TrimSpace(base) == "") {
		base, err = q.settings.GetValue(ctx, SettingKeyFrontendURL)
	}
	if errors.Is(err, ErrSettingNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(strings.TrimSpace(base), "https://") {
		return out, nil
	}
	endpoint := joinURL(normalizeEndpoint(base), providerOpenAIPath)
	var keys []string
	var ids []int64
	for _, m := range monitors {
		if m == nil || !m.Enabled || m.Provider != MonitorProviderOpenAI || defaultCheckMode(m.CheckMode) == MonitorCheckModeQuota || m.APIKey == "" || m.APIKeyDecryptFailed || joinURL(m.Endpoint, providerOpenAIPath) != endpoint {
			continue
		}
		ids = append(ids, m.ID)
		keys = append(keys, m.APIKey)
	}
	groups, err := q.keys.DirectGroups(ctx, keys)
	if err != nil {
		return nil, errors.New("could not verify local monitor groups")
	}
	for i, id := range ids {
		g := groups[i]
		if g != nil && g.ID > 0 && g.IsActive() && g.Platform == PlatformOpenAI && !g.AutoRouteEnabled {
			out[id] = g
		}
	}
	return out, nil
}

type qualityTarget struct {
	monitor      ChannelMonitor
	key          string
	groupID      int64
	defaultGroup bool
}

func (s *ChannelMonitorService) checkQuality(parent context.Context, now time.Time) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("quality check interrupted")
		}
	}()
	ctx, cancel := context.WithTimeout(parent, 25*time.Minute)
	defer cancel()
	q := s.quality
	if q == nil || !s.probeRuntime(ctx).ActiveProbesAllowed() {
		return nil
	}
	c, err := q.config(ctx)
	if err != nil || c.GroupIDs != nil && len(c.GroupIDs) == 0 {
		return err
	}
	monitors, err := s.repo.ListEnabled(ctx)
	if err != nil {
		return err
	}
	slices.SortFunc(monitors, func(a, b *ChannelMonitor) int { return cmp.Compare(a.ID, b.ID) })
	var targets []qualityTarget
	seen := map[int64]bool{}
	candidates := make([]*ChannelMonitor, 0, len(monitors))
	keys := make(map[int64]string)
	for _, m := range monitors {
		if !q.matches(m, c) {
			continue
		}
		if !m.Enabled || m.Provider != MonitorProviderOpenAI || defaultCheckMode(m.CheckMode) == MonitorCheckModeQuota {
			continue
		}
		candidate := *m
		keys[m.ID] = q.resultKey(m, c)
		s.decryptInPlace(&candidate)
		candidates = append(candidates, &candidate)
	}
	bindings, err := s.QualityBindings(ctx, candidates)
	if err != nil {
		return err
	}
	for _, m := range candidates {
		target := qualityTarget{monitor: *m, key: keys[m.ID]}
		g := bindings[m.ID]
		if c.legacyMonitorID > 0 && m.ID == c.legacyMonitorID && (g == nil || g.ID != c.GroupIDs[0]) {
			return q.cache.Save(ctx, target.key, ChannelQuality{GroupID: c.GroupIDs[0], Status: "configuration", CheckedAt: &now}, 24*time.Hour)
		}
		if g == nil {
			continue
		}
		target.groupID = g.ID
		target.defaultGroup = defaultQualityGroup(g.Name)
		if !c.includes(g.ID, target.defaultGroup) || seen[g.ID] {
			continue
		}
		seen[g.ID] = true
		targets = append(targets, target)
	}
	for _, gid := range c.GroupIDs {
		if !seen[gid] {
			slog.Warn("channel_quality: configure an enabled local monitor with a direct group key", "group_id", gid)
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	errs := make(chan error, len(targets))
	for _, t := range targets {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() {
				<-slots
				if recover() != nil {
					errs <- errors.New("quality sample interrupted")
				}
			}()
			// 每次发起新请求前复查本组开关。取消某一组不打断其他组的抽检。
			active := func() bool {
				if ctx.Err() != nil || !s.probeRuntime(ctx).ActiveProbesAllowed() {
					return false
				}
				current, err := q.config(ctx)
				if err != nil || current.JudgeMonitorID != c.JudgeMonitorID || !q.matches(&t.monitor, current) {
					return false
				}
				return current.includes(t.groupID, t.defaultGroup)
			}
			if !active() {
				return
			}
			if e := s.runQualitySample(ctx, t, now, active); e != nil {
				errs <- e
			}
		})
	}
	wg.Wait()
	close(errs)
	return <-errs
}

func (s *ChannelMonitorService) runQualitySample(ctx context.Context, t qualityTarget, now time.Time, active func() bool) error {
	q := s.quality
	slot := fmt.Sprintf("group:%d:%d", t.groupID, now.Truncate(qualityInterval).Unix())
	claimed, err := q.cache.Claim(ctx, slot, 2*qualityInterval)
	if err != nil || !claimed {
		return err
	}
	previous, err := q.cache.Load(ctx, t.key)
	if err != nil {
		return err
	}
	// Slot 0 is the in-flight scheduled sample, not a historical round.
	if state, ok := q.cache.(ChannelQualityGenerationStore); ok {
		ctx = trackDrawing(ctx, q.cache, t.key, t.groupID, 0)
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_ = state.SetGenerating(cleanup, t.key, t.groupID, 0, false)
		}()
	}
	var saveErr error
	store, keepsAttempts := q.cache.(ChannelQualityAttemptStore)
	result := q.sample(ctx, &t.monitor, active, func(attempt DrawingAttempt) {
		if !keepsAttempts {
			return
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		saveErr = store.SaveAttempt(saveCtx, t.key, t.groupID, now.Unix(), attempt)
	})
	if saveErr != nil {
		return fmt.Errorf("save drawing source: %w", saveErr)
	}
	if keepsAttempts {
		// Already persisted independently of the remaining sample and its cancellation.
		result.Attempt = nil
	}
	if !active() {
		return nil
	}
	result.GroupID = t.groupID
	result.DefaultGroup = t.defaultGroup
	s.reviewPelican(ctx, &result, []int64{t.groupID}, t.monitor.PrimaryModel)
	if !active() {
		return nil
	}
	result.CheckedAt = &now
	result.finish(previous)
	return q.cache.Save(ctx, t.key, result, 24*time.Hour)
}

// 一次请求三道独立题：逆推、状态转移、排他计数。标准答案只在本地计算。
func qualityQuestions(a, b, n int) (string, [3]int) {
	prompt := fmt.Sprintf(`Return only a JSON array of three integers in order. No explanation.
1. I added %d to a number, tripled the sum, then subtracted 7 and got %d. What was the original number?
2. A has %d tokens, B has %d. A gives half of A's tokens to B. Then B gives A one third of B's new total. How many tokens does B have now, after also spending %d?
3. Among integers from 1 through %d inclusive, how many are divisible by exactly one of 3 and 5?`, b, (a+b)*3-7, 6*b, 3*(n/4), b, n)
	return prompt, [3]int{a, 2*(n/4) + b, n/3 + n/5 - 2*(n/15)}
}

func scoreQuality(text string, want [3]int) ChannelQuality {
	var answers []*int
	if json.Unmarshal([]byte(text), &answers) != nil || len(answers) != len(want) {
		return ChannelQuality{Status: "invalid"}
	}
	result := ChannelQuality{Status: "suspect"}
	for i, value := range answers {
		if value == nil {
			return ChannelQuality{Status: "invalid"}
		}
		if *value == want[i] {
			result.Passed++
		}
	}
	if result.Passed == len(want) {
		result.Status = "passed"
	}
	return result
}
