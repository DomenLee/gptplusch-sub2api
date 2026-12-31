//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelQualityDrawingStream(t *testing.T) {
	for _, tc := range []struct{ mode, events string }{
		{MonitorAPIModeChatCompletions, `data: {"choices":[{"delta":{"content":"<svg"}}]}

data: {"choices":[{"delta":{"content":"/>"},"finish_reason":"stop"}]}

data: [DONE]

`},
		{MonitorAPIModeResponses, `event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"<svg/>"}

data: {"type":"response.completed","response":{"status":"completed"}}

`},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["stream"] != true || r.Header.Get("Accept") != "text/event-stream" {
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				_, _ = io.WriteString(w, tc.events)
			}))
			defer srv.Close()
			orig := monitorQualityHTTPClient
			monitorQualityHTTPClient = srv.Client()
			defer func() { monitorQualityHTTPClient = orig }()
			var n int
			ctx := context.WithValue(t.Context(), drawingReporterKey{}, func(_ string, size int) { n = size })
			text, status, err := requestQuality(ctx, &ChannelMonitor{Provider: MonitorProviderOpenAI, APIMode: tc.mode, Endpoint: srv.URL + "/v1", PrimaryModel: "sample", APIKey: "sample"}, pelicanQuestion)
			require.NoError(t, err)
			require.Equal(t, 200, status)
			require.Equal(t, "<svg/>", text)
			require.Equal(t, 6, n)
		})
	}
}
func TestChannelQualityRejectBrokenStream(t *testing.T) {
	for _, tc := range []struct {
		event string
		err   error
	}{
		{`{"type":"response.output_text.delta","delta":"<svg"}`, errDrawingIncomplete},
		{`{"type":"response.failed"}`, errDrawingUpstream},
		{`{"type":"response.incomplete"}`, errDrawingIncomplete},
		{`{"choices":[{"finish_reason":"length"}]}`, errDrawingIncomplete},
	} {
		text, err := readDrawingStream(t.Context(), strings.NewReader("data: "+tc.event+"\n\n"))
		require.ErrorIs(t, err, tc.err)
		switch {
		case strings.Contains(tc.event, `"delta":"<svg"`):
			require.Equal(t, "<svg", text)
		default:
			require.Empty(t, text)
		}
	}
}

func TestChannelQualityStreamKeepsLastDeltaOnLengthLimit(t *testing.T) {
	text, err := readDrawingStream(t.Context(), strings.NewReader(`data: {"choices":[{"delta":{"content":"<svg><path"},"finish_reason":"length"}]}`+"\n\n"))
	require.ErrorIs(t, err, errDrawingIncomplete)
	require.Equal(t, "<svg><path", text)
}

func TestChannelQualityLargeDrawingStream(t *testing.T) {
	raw := `<svg><desc>` + strings.Repeat("绘图", 32*1024) + `</desc></svg>`
	encoded, err := json.Marshal(raw)
	require.NoError(t, err)
	for _, events := range []string{
		`data: {"type":"response.output_text.delta","delta":` + string(encoded) + "}\n\n" + `data: {"type":"response.completed","response":{"status":"completed"}}` + "\n\n",
		`data: {"choices":[{"delta":{"content":` + string(encoded) + `},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n",
		`data: {"type":"response.completed","response":{"status":"completed","output_text":` + string(encoded) + "}}\n\n",
	} {
		text, err := readDrawingStream(t.Context(), strings.NewReader(events))
		require.NoError(t, err)
		require.Equal(t, raw, text)
	}
	text, err := readDrawingStream(t.Context(), strings.NewReader(`data: {"type":"response.output_text.delta","delta":`+string(encoded)+"}\n\n"))
	require.ErrorIs(t, err, errDrawingIncomplete)
	require.Equal(t, raw, text, "retain all received content on upstream interruption")
}
