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

// Only assembled text is passed to the existing static SVG validator. SSE metadata
// can be much larger than the drawing itself, so bound the two independently.
func readDrawingStream(ctx context.Context, body io.Reader) (string, error) {
	scanner := bufio.NewScanner(io.LimitReader(body, 8<<20))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	var text strings.Builder
	complete := func() (string, error) {
		if text.Len() == 0 {
			return "", errDrawingIncomplete
		}
		return text.String(), nil
	}
	for scanner.Scan() {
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
			return "", errDrawingIncomplete
		}
		event := gjson.Parse(data)
		if event.Get("error").IsObject() {
			return "", errDrawingUpstream
		}
		var delta string
		switch event.Get("type").String() {
		case "error", "response.failed":
			return "", errDrawingUpstream
		case "response.incomplete":
			return "", errDrawingIncomplete
		case "response.output_text.delta":
			delta = event.Get("delta").String()
		case "response.completed":
			if status := event.Get("response.status").String(); status != "" && status != "completed" {
				return "", errDrawingIncomplete
			}
			if text.Len() == 0 {
				_, _ = text.WriteString(extractOpenAIResponsesText([]byte(event.Get("response").Raw)))
			}
			if text.Len() > 48*1024 {
				return "", errDrawingLimit
			}
			return complete()
		default:
			choice := event.Get("choices.0")
			if choice.Get("index").Int() != 0 {
				continue
			}
			if reason := choice.Get("finish_reason").String(); reason != "" && reason != "stop" {
				return "", errDrawingIncomplete
			}
			delta = choice.Get("delta.content").String()
		}
		if delta == "" {
			continue
		}
		if text.Len()+len(delta) > 48*1024 {
			return "", errDrawingLimit
		}
		_, _ = text.WriteString(delta)
		reportDrawing(ctx, "streaming", text.Len())
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", errDrawingIncomplete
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
