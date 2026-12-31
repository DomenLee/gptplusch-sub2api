package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

var (
	errDrawingIncomplete = errors.New("incomplete drawing stream")
	errDrawingLimit      = errors.New("drawing exceeds limit")
	errDrawingUpstream   = errors.New("drawing upstream failed")
	errDrawingInvalid    = errors.New("invalid static drawing")
)

const drawingResponseMaxBytes = 8 << 20

// Retain assembled SVG text in full within the existing SSE transport budget.
// Only model text, not SSE metadata, is passed to the static SVG validator.
func readDrawingStream(ctx context.Context, body io.Reader) (string, error) {
	reader := &io.LimitedReader{R: body, N: drawingResponseMaxBytes + 1}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), drawingResponseMaxBytes+2)
	var text strings.Builder
	retainSnapshot := func(event gjson.Result) {
		snapshot := extractOpenAIResponsesText([]byte(event.Get("response").Raw))
		if strings.HasPrefix(snapshot, text.String()) {
			text.Reset()
			_, _ = text.WriteString(snapshot)
		}
	}
	complete := func() (string, error) {
		if text.Len() == 0 {
			return text.String(), errDrawingIncomplete
		}
		return text.String(), nil
	}
	for scanner.Scan() {
		if reader.N == 0 {
			return text.String(), errDrawingLimit
		}
		line, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		data := strings.TrimSpace(line)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			return complete()
		}
		if !gjson.Valid(data) {
			return text.String(), errDrawingIncomplete
		}
		event := gjson.Parse(data)
		if event.Get("error").IsObject() {
			retainSnapshot(event)
			return text.String(), errDrawingUpstream
		}
		var delta string
		var finishErr error
		switch event.Get("type").String() {
		case "error", "response.failed":
			retainSnapshot(event)
			return text.String(), errDrawingUpstream
		case "response.incomplete":
			retainSnapshot(event)
			return text.String(), errDrawingIncomplete
		case "response.output_text.delta":
			delta = event.Get("delta").String()
		case "response.completed":
			retainSnapshot(event)
			if status := event.Get("response.status").String(); status != "" && status != "completed" {
				return text.String(), errDrawingIncomplete
			}
			return complete()
		default:
			choice := event.Get("choices.0")
			if choice.Get("index").Int() != 0 {
				continue
			}
			if reason := choice.Get("finish_reason").String(); reason != "" && reason != "stop" {
				finishErr = errDrawingIncomplete
			}
			delta = choice.Get("delta.content").String()
		}
		if delta == "" {
			if finishErr != nil {
				return text.String(), finishErr
			}
			continue
		}
		_, _ = text.WriteString(delta)
		reportDrawing(ctx, "streaming", text.Len())
		if finishErr != nil {
			return text.String(), finishErr
		}
	}
	if reader.N == 0 {
		return text.String(), errDrawingLimit
	}
	if err := scanner.Err(); err != nil {
		return text.String(), err
	}
	return text.String(), errDrawingIncomplete
}

// The manual budget covers a 150s request, 5s render, 30s review and persistence.
const drawingBudget = monitorQualityRequestTimeout + 50*time.Second
const DrawingStateTTL = drawingBudget + 10*time.Second

type DrawingProgress struct {
	Stage   string `json:"stage"`
	Started int64  `json:"started_ms"`
	Bytes   int    `json:"bytes"`
}

type drawingReporterKey struct{}
type drawingStore interface {
	SetProgress(context.Context, string, int64, int64, DrawingProgress) error
	Progress(context.Context, string, int64, []int64) (map[int64]*DrawingProgress, error)
}

func reportDrawing(ctx context.Context, stage string, n int) {
	if fn, ok := ctx.Value(drawingReporterKey{}).(func(string, int)); ok {
		fn(stage, n)
	}
}

func trackDrawing(ctx context.Context, cache ChannelQualityCache, key string, group, at int64) context.Context {
	store, ok := cache.(drawingStore)
	if !ok {
		return ctx
	}
	p := DrawingProgress{Started: time.Now().UnixMilli()}
	var last time.Time
	return context.WithValue(ctx, drawingReporterKey{}, func(stage string, n int) {
		if stage == p.Stage && time.Since(last) < time.Second {
			return
		}
		if stage == "requesting" {
			p.Started = time.Now().UnixMilli()
		}
		p.Stage = stage
		p.Bytes = max(p.Bytes, n)
		last = time.Now()
		update, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		_ = store.SetProgress(update, key, group, at, p)
	})
}
