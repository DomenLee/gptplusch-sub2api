package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"os/exec"
	"strings"
	"time"
)

func renderPelican(ctx context.Context, raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		_, raw, _ = strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "```"))
	}
	if err := validatePelican(raw); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rsvg-convert", "--width=640", "--height=480", "--keep-aspect-ratio", "--background-color=white")
	cmd.Stdin = strings.NewReader(raw)
	cmd.Env = []string{"LANG=C"}
	image, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(image))
	if err != nil || cfg.Width > 640 || cfg.Height > 480 || len(image) > 1024*1024 {
		return nil, errors.New("invalid raster")
	}
	return image, nil
}

func requestQuality(ctx context.Context, m *ChannelMonitor, prompt string) (string, int, error) {
	return qualityCompletion(ctx, m, prompt, nil)
}

func judgePelican(ctx context.Context, m *ChannelMonitor, image []byte) (string, int, error) {
	return qualityCompletion(ctx, m, pelicanRubric, image)
}

func qualityCompletion(ctx context.Context, m *ChannelMonitor, prompt string, image []byte) (string, int, error) {
	limit := 2048
	if prompt == pelicanQuestion {
		limit = 12288
	}
	body := map[string]any{"model": m.PrimaryModel, "stream": prompt == pelicanQuestion}
	var content any = prompt
	responses := m.APIMode == MonitorAPIModeResponses
	if len(image) > 0 {
		url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(image)
		if responses {
			content = []any{map[string]any{"type": "input_text", "text": prompt}, map[string]any{"type": "input_image", "image_url": url}}
		} else {
			content = []any{map[string]any{"type": "text", "text": prompt}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}}
		}
	}
	messages := []any{map[string]any{"role": "user", "content": content}}
	if responses {
		body["instructions"] = "Follow the requested output format exactly."
		body["input"] = prompt
		if len(image) > 0 {
			body["input"] = messages
		}
		body["max_output_tokens"] = limit
	} else {
		body["messages"] = messages
		body["max_completion_tokens"] = limit
	}
	text, _, status, err := callProvider(ctx, m.Provider, m.Endpoint, m.APIKey, m.PrimaryModel, prompt, &CheckOptions{
		APIMode:          m.APIMode,
		BodyOverrideMode: MonitorBodyOverrideModeReplace,
		BodyOverride:     body,
		HTTPClient:       monitorQualityHTTPClient,
		drawingStream:    prompt == pelicanQuestion,
	})
	return text, status, err
}
