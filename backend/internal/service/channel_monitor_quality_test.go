//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChannelQualityScoring(t *testing.T) {
	prompt, want := qualityQuestions(40, 7, 120)
	require.Contains(t, prompt, "got 134")
	require.Contains(t, prompt, "A has 42 tokens, B has 90")
	require.Equal(t, [3]int{40, 67, 48}, want)
	require.Equal(t, ChannelQuality{Status: "passed", Passed: 3}, scoreQuality(" [40, 67, 48]\n", want))
	require.Equal(t, ChannelQuality{Status: "suspect", Passed: 2}, scoreQuality("[40,67,47]", want))
	for _, text := range []string{"", "[40,67]", "[40,67,48,9]", "[40,null,48]", "answer [40,67,48]"} {
		require.Equal(t, "invalid", scoreQuality(text, want).Status)
	}
}

type qualityStore struct {
	ChannelQualityCache
	ChannelMonitorRepository
	monitor   ChannelMonitor
	slot, key string
	result    ChannelQuality
}

func (r *qualityStore) GetByID(_ context.Context, id int64) (*ChannelMonitor, error) {
	m := r.monitor
	return &m, nil
}

func (r *qualityStore) Claim(_ context.Context, slot string, _ time.Duration) (bool, error) {
	if r.slot == slot {
		return false, nil
	}
	r.slot = slot
	return true, nil
}

func (r *qualityStore) Save(_ context.Context, key string, result ChannelQuality, _ time.Duration) error {
	r.key = key
	r.result = result
	return nil
}

func (r *qualityStore) Load(_ context.Context, key string) (*ChannelQuality, error) {
	if key != r.key {
		return nil, nil
	}
	return &r.result, nil
}

func (r *qualityStore) ListEnabled(context.Context) ([]*ChannelMonitor, error) {
	return []*ChannelMonitor{&r.monitor}, nil
}
func (r *qualityStore) LoadMany(ctx context.Context, keys []string) (map[string]*ChannelQuality, error) {
	out := map[string]*ChannelQuality{}
	for _, key := range keys {
		if v, _ := r.Load(ctx, key); v != nil {
			out[key] = v
		}
	}
	return out, nil
}
func (q *channelQualityProbe) latest(ctx context.Context, m *ChannelMonitor) *ChannelQuality {
	return q.latestBatch(ctx, []*ChannelMonitor{m})[m.ID]
}

type qualitySettings struct {
	SettingRepository
	config string
}

func (q qualitySettings) GetMultiple(context.Context, []string) (map[string]string, error) {
	return map[string]string{SettingKeyChannelQuality: q.config}, nil
}

func (qualitySettings) GetValue(context.Context, string) (string, error) {
	return "https://gateway.example/v1", nil
}

type qualityKeys struct {
	group Group
}

func (k *qualityKeys) DirectGroups(_ context.Context, keys []string) (map[int]*Group, error) {
	out := map[int]*Group{}
	for i, key := range keys {
		if key == "sample" {
			out[i] = &k.group
		}
	}
	return out, nil
}

func qualityFixture(t *testing.T) (*ChannelMonitorService, *qualityStore, *qualityKeys) {
	t.Helper()
	store := &qualityStore{monitor: ChannelMonitor{ID: 5, Enabled: true, Provider: MonitorProviderOpenAI, Endpoint: "https://gateway.example", APIKey: "OLD:sample", PrimaryModel: "test"}}
	keys := &qualityKeys{group: Group{ID: 9, Platform: PlatformOpenAI, Status: StatusActive}}
	svc := NewChannelMonitorService(store, &duplicateChannelMonitorEncryptor{})
	svc.SetRuntimeReader(channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Mode: ChannelMonitorModeV1, Enabled: true}})
	t.Setenv("SUB2API_PRO3X_MONITOR_ID", "5")
	t.Setenv("SUB2API_PRO3X_GROUP_ID", "9")
	svc.quality = newChannelQualityProbe(store, keys, qualitySettings{})
	require.NotNil(t, svc.quality)
	return svc, store, keys
}

func TestChannelQualitySchedule(t *testing.T) {
	svc, store, _ := qualityFixture(t)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		svc.quality.request = func(context.Context, *ChannelMonitor, string) (string, int, error) {
			calls++
			return "[0,0,0]", 200, nil
		}
		go svc.runQualityLoop(ctx)
		synctest.Wait()
		require.Equal(t, "pending", svc.quality.latest(ctx, &store.monitor).Status)
		time.Sleep(59 * time.Minute)
		synctest.Wait()
		require.Zero(t, calls)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, 4, calls)
		require.Equal(t, "rechecking", svc.quality.latest(ctx, &store.monitor).Status)
		require.NoError(t, svc.checkQuality(ctx, time.Now()))
		require.Equal(t, 4, calls)
		time.Sleep(time.Hour)
		synctest.Wait()
		require.Equal(t, 8, calls)
		cancel()
		synctest.Wait()
		time.Sleep(66 * time.Minute)
		synctest.Wait()
		require.Equal(t, 8, calls)
		require.Equal(t, "stale", svc.quality.latest(context.Background(), &store.monitor).Status)
		store.monitor.PrimaryModel = "changed"
		require.Equal(t, "pending", svc.quality.latest(context.Background(), &store.monitor).Status)
		store.monitor.ID++
		require.Nil(t, svc.quality.latest(context.Background(), &store.monitor))
	})
}

func TestChannelQualityGuards(t *testing.T) {
	svc, store, keys := qualityFixture(t)
	require.Equal(t, int64(5), parseChannelQualitySettings("").legacyMonitorID)
	require.Nil(t, parseChannelQualitySettings(`{"group_ids":null}`).GroupIDs)
	require.Empty(t, parseChannelQualitySettings(`{"group_ids":[]}`).GroupIDs)
	svc.quality.request = func(context.Context, *ChannelMonitor, string) (string, int, error) {
		t.Fatal("unexpected probe")
		return "", 0, nil
	}
	ctx := context.Background()
	now := time.Now()
	store.monitor.CheckMode = MonitorCheckModeQuota
	require.NoError(t, svc.checkQuality(ctx, now))
	require.Empty(t, store.slot)
	store.monitor.CheckMode = MonitorCheckModeProbe
	keys.group.ID = 7
	require.NoError(t, svc.checkQuality(ctx, now))
	require.Equal(t, "configuration", store.result.Status)
	keys.group.ID = 9
	keys.group.AutoRouteEnabled = true
	require.NoError(t, svc.checkQuality(ctx, now.Add(qualityInterval)))
	require.Equal(t, "configuration", store.result.Status)
	keys.group.AutoRouteEnabled = false
	store.monitor.Endpoint = "https://unrelated.example"
	require.NoError(t, svc.checkQuality(ctx, now.Add(2*qualityInterval)))
	require.Equal(t, "configuration", store.result.Status)
	store.monitor.Endpoint = "https://gateway.example"
	svc.SetRuntimeReader(channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Mode: ChannelMonitorModeV2, Enabled: true}})
	require.NoError(t, svc.checkQuality(ctx, now.Add(3*qualityInterval)))
}

func TestChannelQualityNonAnswers(t *testing.T) {
	svc, _, _ := qualityFixture(t)
	for _, tc := range []struct {
		code int
		err  error
		want string
	}{{401, nil, "unavailable"}, {429, nil, "limited"}, {0, context.DeadlineExceeded, "timeout"}, {200, nil, "invalid"}, {503, nil, "unavailable"}} {
		svc.quality.request = func(context.Context, *ChannelMonitor, string) (string, int, error) { return "", tc.code, tc.err }
		require.Equal(t, tc.want, svc.quality.sample(context.Background(), &ChannelMonitor{Endpoint: "https://gateway.example", APIKey: "sample"}, func() bool { return true }).Failures["candy"])
	}
}

func TestChannelQualityAdapters(t *testing.T) {
	for _, tc := range []struct{ mode, path, reply string }{
		{MonitorAPIModeChatCompletions, providerOpenAIPath, `{"choices":[{"message":{"content":"[40,67,48]"}}]}`},
		{MonitorAPIModeResponses, providerOpenAIResponsesPath, `{"output":[{"type":"reasoning"},{"type":"message","content":[{"type":"output_text","text":"[40,67,48]"}]}]}`},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			h := &openAICaptureHandler{rawResponse: tc.reply}
			m := &ChannelMonitor{Provider: MonitorProviderOpenAI, APIMode: tc.mode, Endpoint: setupFakeOpenAI(t, h) + "/v1", PrimaryModel: "sample-model", APIKey: "sample", ExtraHeaders: map[string]string{"Authorization": "override"}, BodyOverride: map[string]any{"model": "override"}}
			prompt, want := qualityQuestions(40, 7, 120)
			text, code, err := requestQuality(context.Background(), m, prompt)
			require.NoError(t, err)
			require.Equal(t, 200, code)
			require.Equal(t, tc.path, h.lastPath)
			require.Equal(t, "Bearer sample", h.lastHeaders.Get("Authorization"))
			require.Equal(t, m.PrimaryModel, h.lastBody["model"])
			require.Equal(t, false, h.lastBody["stream"])
			if tc.mode == MonitorAPIModeResponses {
				require.Equal(t, prompt, h.lastBody["input"])
			} else {
				require.Equal(t, []any{map[string]any{"role": "user", "content": prompt}}, h.lastBody["messages"])
			}
			require.Equal(t, "passed", scoreQuality(text, want).Status)
			_, code, err = requestQuality(context.Background(), m, pelicanQuestion)
			require.NoError(t, err)
			require.Equal(t, 200, code)
			field := "max_completion_tokens"
			if tc.mode == MonitorAPIModeResponses {
				field = "max_output_tokens"
			}
			require.EqualValues(t, 12288, h.lastBody[field])
			m.PrimaryModel = "gpt-6.3-astra"
			_, code, err = judgePelican(t.Context(), m, []byte("png"))
			require.NoError(t, err)
			require.Equal(t, 200, code)
			require.Equal(t, "gpt-6.3-astra", h.lastBody["model"])
			require.Equal(t, tc.path, h.lastPath)
			const pngURL = "data:image/png;base64,cG5n"
			if tc.mode == MonitorAPIModeResponses {
				require.Equal(t, []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": pelicanRubric}, map[string]any{"type": "input_image", "image_url": pngURL}}}}, h.lastBody["input"])
			} else {
				require.Equal(t, []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": pelicanRubric}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": pngURL}}}}}, h.lastBody["messages"])
			}
		})
	}
}

type qualitySiteSettings struct {
	qualitySettings
	api, site string
}

func (s qualitySiteSettings) GetValue(_ context.Context, key string) (string, error) {
	if key == SettingKeyAPIBaseURL {
		return s.api, nil
	}
	if key == SettingKeyFrontendURL {
		return s.site, nil
	}
	return "", ErrSettingNotFound
}

func TestChannelQualityDefaultSite(t *testing.T) {
	svc, store, _ := qualityFixture(t)
	require.True(t, defaultQualityGroup("不降智 Ultrafast Pro 3x"))
	require.False(t, defaultQualityGroup("不降智 Ultrafast Pro 3x 备用"))
	m := store.monitor
	m.APIKey = "sample"
	for _, tc := range []struct {
		api, site string
		want      int
	}{
		{"", "https://gateway.example/", 1},
		{"https://other.example", "https://gateway.example", 0},
		{"", "http://gateway.example", 0},
		{"", "", 0},
	} {
		svc.quality.settings = qualitySiteSettings{api: tc.api, site: tc.site}
		bindings, err := svc.QualityBindings(context.Background(), []*ChannelMonitor{&m})
		require.NoError(t, err)
		require.Len(t, bindings, tc.want)
	}
}

func TestChannelQualityGroups(t *testing.T) {
	svc, store, keys := qualityFixture(t)
	t.Setenv("SUB2API_PRO3X_MONITOR_ID", "")
	t.Setenv("SUB2API_PRO3X_GROUP_ID", "")
	q := newChannelQualityProbe(store, keys, qualitySettings{})
	svc.quality = q
	q.request = func(context.Context, *ChannelMonitor, string) (string, int, error) {
		return "FINAL_ANSWER: 21", 200, nil
	}
	ctx := context.Background()
	now := time.Now()
	keys.group.Name = "Pro3x 普通"
	require.NoError(t, svc.checkQuality(ctx, now))
	require.Empty(t, store.slot)
	keys.group.Name = "Pro3X - 不降智"
	require.NoError(t, svc.checkQuality(ctx, now))
	require.Equal(t, int64(9), store.result.GroupID)
	q.settings = qualitySettings{config: `{"group_ids":[9,17]}`}
	require.Equal(t, int64(9), q.latest(ctx, &store.monitor).GroupID)
	q.settings = qualitySettings{config: `{"group_ids":[]}`}
	require.Nil(t, q.latest(ctx, &store.monitor))
	prev := store.slot
	require.NoError(t, svc.checkQuality(ctx, now.Add(qualityInterval)))
	require.Equal(t, prev, store.slot)
	keys.group.Name = "Other"
	keys.group.ID = 17
	q.settings = qualitySettings{config: `{"group_ids":[17,20]}`}
	require.NoError(t, svc.checkQuality(ctx, now.Add(qualityInterval)))
	require.Equal(t, int64(17), store.result.GroupID)
	require.Equal(t, int64(17), q.latest(ctx, &store.monitor).GroupID)
	q.settings = qualitySettings{}
	require.Nil(t, q.latest(ctx, &store.monitor))
	q.settings = qualitySettings{config: `{"group_ids":[20]}`}
	require.Nil(t, q.latest(ctx, &store.monitor))
	require.Error(t, (ChannelQualitySettings{GroupIDs: []int64{7, 7}}).Validate())
	require.Error(t, (ChannelQualitySettings{GroupIDs: []int64{-1}}).Validate())
	for _, raw := range []string{`{"group_ids":[]}`, `{"group_ids":null}`, `{"group_ids":[17,20]}`} {
		c := parseChannelQualitySettings(raw)
		b, err := json.Marshal(c)
		require.NoError(t, err)
		require.Equal(t, c, parseChannelQualitySettings(string(b)))
	}
}
func TestChannelQualitySuite(t *testing.T) {
	score, ok := scoreProgram("min(31,max(n-3,0)*5)", 5)
	require.True(t, ok)
	require.Equal(t, 100, score)
	for _, text := range []string{"print(n)", "n / 0", "[]int{0}[0]", "n; return 31"} {
		_, ok = scoreProgram(text, 5)
		require.False(t, ok)
	}
	var prev *ChannelQuality
	for i, status := range []string{"passed", "passed", "passed", "rechecking", "rechecking", "weak", "passed"} {
		at := time.Unix(int64(i)*int64(qualityInterval/time.Second), 0)
		r := &ChannelQuality{CheckedAt: &at, GroupID: 9, Scores: map[string]int{"candy": 100, "pelican": 35, "logic": 100, "code": 90}}
		if i < 3 {
			r.Scores["code"] = 100
		}
		if i == 6 {
			r.Scores["pelican"] = 95
			r.Scores["code"] = 100
		}
		r.finish(prev)
		require.Equal(t, status, r.Status)
		if i == 3 {
			require.InDelta(t, 97.5, *r.Score, 0.01)
		}
		require.NotContains(t, r.Streak, "pelican")
		prev = r
	}
	r := ChannelQuality{Scores: map[string]int{"candy": 100, "logic": 100, "code": 100}, Failures: map[string]string{"pelican": "render"}}
	r.finish(nil)
	require.Equal(t, 100.0, *r.Score)
	require.Equal(t, "passed", r.Status)
	delete(r.Scores, "code")
	r.finish(nil)
	require.Nil(t, r.Score)
	require.Equal(t, "incomplete", r.Status)
}
func TestChannelQualityRendering(t *testing.T) {
	for _, svg := range []string{`<svg><script/></svg>`, `<svg onload="test"/>`, `<svg><image href="test"/></svg>`, `<svg><path fill="url(file)"/></svg>`, `<svg/><svg/>`, `<svg>`} {
		require.Error(t, validatePelican(svg))
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 60"><circle cx="35" cy="30" r="20"/></svg>`
	require.NoError(t, validatePelican(svg))
	if _, err := exec.LookPath("rsvg-convert"); err != nil {
		t.Skip("rsvg-convert only in runtime image")
	}
	image, err := renderPelican(context.Background(), svg)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(image), "\x89PNG"))
}

type qualityMultiStore struct {
	*qualityStore
	monitors []*ChannelMonitor
	mu       sync.Mutex
	claims   map[string]bool
	results  map[string]ChannelQuality
}

func (s *qualityMultiStore) ListEnabled(context.Context) ([]*ChannelMonitor, error) {
	return s.monitors, nil
}
func (s *qualityMultiStore) Claim(_ context.Context, slot string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims[slot] {
		return false, nil
	}
	s.claims[slot] = true
	return true, nil
}
func (s *qualityMultiStore) Save(_ context.Context, key string, r ChannelQuality, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results[key] = r
	return nil
}
func (s *qualityMultiStore) DirectGroups(_ context.Context, keys []string) (map[int]*Group, error) {
	out := map[int]*Group{}
	for i, k := range keys {
		id := map[string]int64{"a": 9, "b": 17, "judge": 23}[k]
		out[i] = &Group{ID: id, Name: k, Status: StatusActive, Platform: PlatformOpenAI}
	}
	return out, nil
}

func TestChannelQualityMultipleGroups(t *testing.T) {
	svc, store, _ := qualityFixture(t)
	multi := &qualityMultiStore{qualityStore: store, claims: map[string]bool{}, results: map[string]ChannelQuality{}}
	for _, m := range []struct {
		id         int64
		key, model string
	}{{8, "a", "x"}, {5, "a", "x"}, {6, "b", "vision"}, {7, "judge", "vision"}} {
		candidate := store.monitor
		candidate.ID, candidate.APIKey, candidate.PrimaryModel = m.id, "OLD:"+m.key, m.model
		multi.monitors = append(multi.monitors, &candidate)
	}
	svc.repo = multi
	settings := qualitySettings{config: `{"group_ids":[9,17],"judge_monitor_id":7}`}
	q := newChannelQualityProbe(multi, multi, settings)
	svc.quality = q
	var calls atomic.Int32
	q.request = func(_ context.Context, m *ChannelMonitor, prompt string) (string, int, error) {
		calls.Add(1)
		require.NotEqual(t, int64(7), m.ID, "the saved evaluator must not receive requests")
		if prompt == pelicanQuestion {
			return "drawing", 200, nil
		}
		return "FINAL_ANSWER: 21", 200, nil
	}
	q.render = func(_ context.Context, text string) ([]byte, error) { return []byte(text), nil }
	ctx := context.Background()
	now := time.Now()
	for range 2 {
		require.NoError(t, svc.checkQuality(ctx, now))
	}
	require.Equal(t, int32(8), calls.Load())
	require.Len(t, multi.results, 2)
	cfg := parseChannelQualitySettings(settings.config)
	first := multi.results[q.resultKey(multi.monitors[0], cfg)]
	require.Equal(t, int64(9), first.GroupID)
	require.NotContains(t, first.Scores, "pelican")
	require.NotContains(t, first.Failures, "pelican")
	require.True(t, first.HasImage)
	require.Equal(t, 100, first.Scores["candy"])
	second := multi.results[q.resultKey(multi.monitors[1], cfg)]
	require.Equal(t, int64(17), second.GroupID)
	require.NotContains(t, second.Failures, "pelican")
	require.True(t, second.HasImage)
	require.Nil(t, second.Score)
}

func TestChannelQualityStopDuringRound(t *testing.T) {
	svc, store, _ := qualityFixture(t)
	calls := 0
	svc.quality.request = func(context.Context, *ChannelMonitor, string) (string, int, error) {
		calls++
		svc.quality.settings = qualitySettings{config: `{"group_ids":[]}`}
		return "FINAL_ANSWER: 21", 200, nil
	}
	require.NoError(t, svc.checkQuality(context.Background(), time.Now()))
	require.Equal(t, 1, calls)
	require.Empty(t, store.key)
}

func TestChannelQualityHTTPClientTimeouts(t *testing.T) {
	require.Equal(t, monitorRequestTimeout, monitorHTTPClient.Timeout)
	require.Equal(t, monitorQualityRequestTimeout, monitorQualityHTTPClient.Timeout)
	require.Greater(t, monitorQualityRequestTimeout, monitorRequestTimeout)
	require.Greater(t, monitorQualityResponseHeaderTimeout, monitorResponseHeaderTimeout)
}

func TestQualityErrorClassifiesResponseHeaderTimeoutAsTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()

	origQuality := monitorQualityHTTPClient
	monitorQualityHTTPClient = &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			ResponseHeaderTimeout: 25 * time.Millisecond,
		},
	}
	t.Cleanup(func() { monitorQualityHTTPClient = origQuality })

	m := &ChannelMonitor{
		Provider:     MonitorProviderOpenAI,
		APIMode:      MonitorAPIModeResponses,
		Endpoint:     slow.URL + "/v1",
		PrimaryModel: "gpt-6.3-astra",
		APIKey:       "sample",
	}
	_, status, err := requestQuality(context.Background(), m, pelicanQuestion)
	require.Error(t, err)
	require.Zero(t, status)
	require.Equal(t, "timeout", qualityError(status, err))
}
