package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"image/png"
	"io"
	"os/exec"
	"strings"
	"time"
)

// SVG 永不交给浏览器。只允许静态图形；禁用脚本、网络引用、内嵌资源和递归引用。
func staticPelican(raw string) bool {
	if len(raw) > 48*1024 {
		return false
	}
	dec := xml.NewDecoder(strings.NewReader(raw))
	depth, count := 0, 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return depth == 0 && count > 0
		}
		if err != nil {
			return false
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if depth == 0 && (count != 0 || el.Name.Local != "svg") {
				return false
			}
			count++
			depth++
			if depth > 32 || count > 1000 {
				return false
			}
			switch el.Name.Local {
			case "svg", "g", "defs", "title", "desc", "circle", "ellipse", "polygon", "path", "rect", "line", "polyline", "linearGradient", "radialGradient", "stop":
			default:
				return false
			}
			for _, attr := range el.Attr {
				name := strings.ToLower(attr.Name.Local)
				value := strings.ToLower(attr.Value)
				if name == "href" || name == "base" || name == "style" || strings.HasPrefix(name, "on") || strings.Contains(value, "\\") || strings.Contains(value, "/*") {
					return false
				}
				if strings.Contains(value, "url") && (!strings.HasPrefix(value, "url(#") || strings.Count(value, "(") != 1 || !strings.HasSuffix(value, ")")) {
					return false
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(el)) != 0 {
				return false
			}
		case xml.Comment:
		case xml.ProcInst:
			if el.Target != "xml" || count != 0 {
				return false
			}
		default:
			return false
		}
	}
}

func renderPelican(ctx context.Context, raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		_, raw, _ = strings.Cut(raw, "\n")
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "```"))
	}
	if !staticPelican(raw) {
		return nil, errors.New("invalid static drawing")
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
	limit := 2048
	if prompt == pelicanQuestion {
		limit = 12288
	}
	body := map[string]any{"model": m.PrimaryModel, "stream": false}
	responses := m.APIMode == MonitorAPIModeResponses
	if responses {
		body["instructions"] = "Follow the requested output format exactly."
		body["input"] = prompt
		body["max_output_tokens"] = limit
	} else {
		body["messages"] = []any{map[string]any{"role": "user", "content": prompt}}
		body["max_completion_tokens"] = limit
	}
	text, _, status, err := callProvider(ctx, m.Provider, m.Endpoint, m.APIKey, m.PrimaryModel, prompt, &CheckOptions{APIMode: m.APIMode, BodyOverrideMode: MonitorBodyOverrideModeReplace, BodyOverride: body})
	return text, status, err
}
