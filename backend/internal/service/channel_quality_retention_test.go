//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChannelQualityRetentionScheduledFailureSurvivesCancellation(t *testing.T) {
	svc, repo, _ := qualityFixture(t)
	cache := &regenerateStore{qualityHistoryStore: &qualityHistoryStore{qualityStore: repo}}
	svc.quality.cache = cache
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	raw := `<svg><animate/></svg>`
	received := false
	svc.quality.request = func(_ context.Context, _ *ChannelMonitor, prompt string) (string, int, error) {
		if prompt == pelicanQuestion {
			received = true
			return raw, 200, nil
		}
		return "", 503, nil
	}
	svc.quality.render = func(context.Context, string) ([]byte, error) { cancel(); return nil, validatePelican(raw) }
	err := svc.runQualitySample(ctx, qualityTarget{monitor: repo.monitor, key: "review", groupID: 9}, time.Now(), func() bool { return ctx.Err() == nil })
	if !received {
		t.Fatal("fixture did not reach drawing")
	}
	if err != nil {
		t.Logf("run returned %v", err)
	}
	if len(cache.attempts) == 0 && cache.result.Attempt == nil {
		t.Errorf("received rejected SVG (%d bytes), but cancellation left zero retained attempts", len(raw))
	}
}

func TestChannelQualityRetentionLargeNonStreamingFallback(t *testing.T) {
	raw := `<svg><desc>` + strings.Repeat("x", 100*1024) + `</desc></svg>`
	for _, mode := range []string{MonitorAPIModeChatCompletions, MonitorAPIModeResponses} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if mode == MonitorAPIModeResponses {
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output_text": raw})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": raw}, "finish_reason": "stop"}}})
			}))
			defer srv.Close()
			old := monitorQualityHTTPClient
			monitorQualityHTTPClient = srv.Client()
			defer func() { monitorQualityHTTPClient = old }()
			text, status, err := requestQuality(t.Context(), &ChannelMonitor{Provider: MonitorProviderOpenAI, APIMode: mode, Endpoint: srv.URL + "/v1", PrimaryModel: "sample", APIKey: "fixture"}, pelicanQuestion)
			if text != raw {
				t.Errorf("complete JSON response source lost/truncated: expected=%d received=%d status=%d err=%v", len(raw), len(text), status, err)
			}
		})
	}
}

func TestChannelQualityRetentionLargeSingleSSEEvent(t *testing.T) {
	raw := `<svg><desc>` + strings.Repeat("x", 300*1024) + `</desc></svg>`
	event, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": raw})
	stream := "data: " + string(event) + "\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
	text, err := readDrawingStream(t.Context(), strings.NewReader(stream))
	if text != raw || err != nil {
		t.Errorf("single SSE event: expected=%d received=%d err=%v classification=%s", len(raw), len(text), err, drawingFailure(200, err))
	}
}

func TestChannelQualityRetentionIncompleteTerminalRetainsSource(t *testing.T) {
	raw := `<svg><path`
	event, _ := json.Marshal(map[string]any{"type": "response.incomplete", "response": map[string]any{"status": "incomplete", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": raw}}}}}})
	text, err := readDrawingStream(t.Context(), strings.NewReader("data: "+string(event)+"\n\n"))
	if !errors.Is(err, errDrawingIncomplete) {
		t.Fatalf("expected incomplete error, got %v", err)
	}
	if text != raw {
		t.Errorf("terminal event contains %d source bytes but retained=%d", len(raw), len(text))
	}
}

func TestChannelQualityRetentionSnapshots(t *testing.T) {
	for _, kind := range []string{"response.incomplete", "response.failed", "response.completed"} {
		t.Run(kind, func(t *testing.T) {
			raw := "<svg><path/></svg>"
			event, _ := json.Marshal(map[string]any{"type": kind, "response": map[string]any{"output_text": raw}})
			stream := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"<svg>\"}\n\n"
			text, err := readDrawingStream(t.Context(), strings.NewReader(stream+"data: "+string(event)+"\n\n"))
			if text != raw {
				t.Fatalf("snapshot duplicated or omitted: %q", text)
			}
			want := map[string]error{"response.incomplete": errDrawingIncomplete, "response.failed": errDrawingUpstream}
			if !errors.Is(err, want[kind]) {
				t.Fatalf("error=%v want=%v", err, want[kind])
			}
		})
	}
}

func TestChannelQualityRetentionTransportLimit(t *testing.T) {
	stream := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"<svg>\"}\n\n"
	stream += "data: " + strings.Repeat("x", drawingResponseMaxBytes) + "\n\n"
	text, err := readDrawingStream(t.Context(), strings.NewReader(stream))
	if !errors.Is(err, errDrawingLimit) || text != "<svg>" {
		t.Fatalf("text=%q error=%v", text, err)
	}
}

func TestChannelQualityRetentionJSONFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		err              error
	}{
		{"broken", `{"output_text":"<svg`, `{"output_text":"<svg`, errDrawingIncomplete},
		{"incomplete", `{"status":"incomplete","output_text":"<svg>"}`, "<svg>", errDrawingIncomplete},
		{"failed", `{"status":"failed","output_text":"<svg>"}`, "<svg>", errDrawingUpstream},
		{"length", `{"choices":[{"message":{"content":"<svg>"},"finish_reason":"length"}]}`, "<svg>", errDrawingIncomplete},
		{"limit", strings.Repeat("x", drawingResponseMaxBytes+1), strings.Repeat("x", drawingResponseMaxBytes), errDrawingLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			mode := MonitorAPIModeResponses
			if tc.name == "length" {
				mode = MonitorAPIModeChatCompletions
			}
			text, _, status, err := callProvider(t.Context(), MonitorProviderOpenAI, srv.URL, "fixture", "sample", "", &CheckOptions{APIMode: mode, HTTPClient: srv.Client(), drawingStream: true})
			if text != tc.want || status != 200 || !errors.Is(err, tc.err) {
				t.Fatalf("received bytes=%d want=%d status=%d err=%v want=%v", len(text), len(tc.want), status, err, tc.err)
			}
		})
	}
}

type retentionStore struct {
	*regenerateStore
	contextErr error
	at         int64
}

func (s *retentionStore) SaveAttempt(ctx context.Context, key string, group, at int64, attempt DrawingAttempt) error {
	s.contextErr, s.at = ctx.Err(), at
	return s.regenerateStore.SaveAttempt(ctx, key, group, at, attempt)
}

func TestChannelQualityRetentionScheduledSave(t *testing.T) {
	for _, scenario := range []string{"success", "cancel", "disabled", "save-error", "request-error"} {
		t.Run(scenario, func(t *testing.T) {
			svc, repo, _ := qualityFixture(t)
			cache := &retentionStore{regenerateStore: &regenerateStore{qualityHistoryStore: &qualityHistoryStore{qualityStore: repo}}}
			svc.quality.cache = cache
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			enabled := true
			if scenario == "save-error" {
				cache.saveErr = errors.New("storage unavailable")
			}
			svc.quality.request = func(_ context.Context, _ *ChannelMonitor, prompt string) (string, int, error) {
				if prompt == pelicanQuestion {
					if scenario == "request-error" {
						return "<svg/>", 200, errDrawingIncomplete
					}
					return "<svg/>", 200, nil
				}
				if len(cache.attempts) == 0 && prompt != modelEvaluationPrompt {
					t.Fatal("source must be saved before subsequent tasks")
				}
				return "", 503, nil
			}
			svc.quality.render = func(context.Context, string) ([]byte, error) {
				if scenario == "cancel" {
					cancel()
				}
				if scenario == "disabled" {
					enabled = false
				}
				return []byte("png"), nil
			}
			now := time.Now()
			err := svc.runQualitySample(ctx, qualityTarget{monitor: repo.monitor, key: "retention", groupID: 9}, now, func() bool { return enabled && ctx.Err() == nil })
			if !errors.Is(err, cache.saveErr) {
				t.Fatalf("error=%v want=%v", err, cache.saveErr)
			}
			if len(cache.attempts) != 1 || cache.attempts[0].Raw != "<svg/>" || cache.contextErr != nil || cache.at != now.Unix() {
				t.Fatalf("attempts=%+v context=%v at=%d", cache.attempts, cache.contextErr, cache.at)
			}
			if repo.result.Attempt != nil {
				t.Fatal("final save must not duplicate the attempt")
			}
			if scenario == "cancel" || scenario == "disabled" || scenario == "save-error" {
				if repo.result.CheckedAt != nil {
					t.Fatal("cancelled/failed sample must not commit scores")
				}
			}
		})
	}
}
