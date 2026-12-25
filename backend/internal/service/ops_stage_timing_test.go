package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStageTimingOptIn(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ops := &OpsService{}
	begin := func(id int64) *StageTiming {
		return ops.BeginStageTiming(c, &id, time.Now(), time.Now(), time.Now(), 30)
	}
	require.Nil(t, begin(5))
	require.Same(t, c.Request, stageTiming(c).trace(c.Request))
	cfg := defaultOpsAdvancedSettings()
	cfg.TimingEnabled = true
	for _, v := range []string{"0", "-2", "1,,2", "hello", strings.Repeat("1", 1025)} {
		cfg.TimingGroupIDs = v
		require.Error(t, validateOpsAdvancedSettings(cfg))
	}
	cfg.TimingGroupIDs = "15, 23"
	require.NoError(t, validateOpsAdvancedSettings(cfg))
	ops.storeAdvancedSettingsSnapshot(cfg)
	require.Nil(t, begin(5))
	require.NotNil(t, begin(23))
	cfg.TimingGroupIDs = ""
	ops.storeAdvancedSettingsSnapshot(cfg)
	require.NotNil(t, begin(5))
	ops.cfg = &config.Config{}
	require.Nil(t, begin(5))
}

func TestStageTimingRetryAndUnknowns(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/responses", nil)
	at := time.Now().Add(-time.Second)
	stage := &StageTiming{start: at, route: at, read: at}
	stage.Forward(at)
	first := httptrace.ContextClientTrace(stage.trace(req).Context())
	stage.observe(`{"type":"response.output_text.delta","delta":"secret"}`, "response.output_text.delta")
	stage.Forward(at.Add(20 * time.Millisecond))
	require.Nil(t, stage.Snapshot())
	stage.trace(req)
	first.GotConn(httptrace.GotConnInfo{Reused: true})
	stage.observe(`{"type":"response.created"}`, "response.created")
	stage.observe(`{"type":"response.output_text.delta","delta":""}`, "response.output_text.delta")
	stage.flushed()
	got := stage.Snapshot().sample
	require.Equal(t, 2, got.Sends)
	require.Equal(t, 2, got.Forwards)
	require.Nil(t, got.Reused)
	require.EqualValues(t, 20, got.MS["retry"])
	for _, field := range []string{"to_text", "to_flush", "acquire", "write", "wait", "generate"} {
		require.NotContains(t, got.MS, field)
	}
}

func TestStageTimingBothStreams(t *testing.T) {
	for _, pass := range []bool{false, true} {
		t.Run(fmt.Sprintf("passthrough=%v", pass), func(t *testing.T) {
			body := `data: {"type":"response.created","response":{"id":"r"}}

data: {"type":"response.reasoning_text.delta","delta":"inner"}

data: {"type":"response.output_text.delta","delta":"private"}

data: {"type":"response.completed","response":{"id":"r","usage":{"input_tokens":1,"output_tokens":1}}}

`
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			ops := &OpsService{}
			ops.storeAdvancedSettingsSnapshot(&OpsAdvancedSettings{TimingEnabled: true})
			start := time.Now()
			stage := ops.BeginStageTiming(c, nil, start, start, start, 1024)
			stage.Forward(start)
			wire := httptrace.ContextClientTrace(stage.trace(c.Request).Context())
			wire.GetConn("example.test:443")
			wire.GotConn(httptrace.GotConnInfo{Reused: true})
			wire.WroteRequest(httptrace.WroteRequestInfo{})
			wire.GotFirstResponseByte()
			resp := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
			account := &Account{ID: 1, Platform: PlatformOpenAI}
			var err error
			if pass {
				_, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, start, "test", "test")
			} else {
				_, err = svc.handleStreamingResponse(context.Background(), resp, c, account, start, "test", "test")
			}
			require.NoError(t, err)
			require.Contains(t, rec.Body.String(), "private")
			require.True(t, rec.Flushed)
			got := stage.Snapshot()
			require.NotNil(t, got)
			require.True(t, *got.sample.Reused)
			for _, field := range []string{"read", "schedule", "transport", "acquire", "write", "wait", "decode", "generate", "flush", "to_event", "to_visible", "to_text", "to_flush"} {
				require.Contains(t, got.sample.MS, field)
			}
			require.False(t, stage.visible.Before(stage.event))
			require.False(t, stage.text.Before(stage.visible))
			require.False(t, stage.flush.Before(stage.text))
			ops.stages.rows = make(chan StageRecord, 1)
			got.enqueue("billing-id", 7, start)
			got.enqueue("overflow", 7, start)
			require.EqualValues(t, 1, ops.stages.dropped.Load())
			row := <-ops.stages.rows
			require.Equal(t, "billing-id", row.RequestID)
			data, err := json.Marshal(row)
			require.NoError(t, err)
			require.NotContains(t, string(data), "private")
			require.NotContains(t, string(data), "inner")
		})
	}
}

func TestStageTimingHTTPReuse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"type":"response.created"}`)
	}))
	defer srv.Close()
	for _, reuse := range []bool{false, true} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("test"))
		require.NoError(t, err)
		stage := &StageTiming{start: time.Now()}
		stage.Forward(time.Now())
		resp, err := srv.Client().Do(stage.trace(req))
		require.NoError(t, err)
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		stage.observe(string(data), "response.created")
		sample := stage.Snapshot().sample
		require.NotNil(t, sample.Reused)
		require.Equal(t, reuse, *sample.Reused)
		for _, ms := range []string{"transport", "acquire", "write", "wait", "decode"} {
			require.Contains(t, sample.MS, ms)
		}
	}
}

func BenchmarkStageTiming(b *testing.B) {
	for _, enabled := range []bool{false, true} {
		b.Run(fmt.Sprintf("enabled=%t", enabled), func(b *testing.B) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			ops := &OpsService{}
			ops.storeAdvancedSettingsSnapshot(&OpsAdvancedSettings{TimingEnabled: enabled})
			start := time.Now()
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				t := ops.BeginStageTiming(c, nil, start, start, start, 1024)
				t.Forward(start)
				req := stageTiming(c).trace(c.Request)
				if tr := httptrace.ContextClientTrace(req.Context()); tr != nil {
					tr.GetConn("example.test:443")
					tr.GotConn(httptrace.GotConnInfo{Reused: true})
					tr.WroteRequest(httptrace.WroteRequestInfo{})
					tr.GotFirstResponseByte()
				}
				t.observe(`{"type":"response.created"}`, "response.created")
				t.observe(`{"type":"response.output_text.delta","delta":"x"}`, "response.output_text.delta")
				t.flushed()
				_ = t.Snapshot()
			}
		})
	}
}
