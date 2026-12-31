//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChannelQualityStaticSVGCompatibility(t *testing.T) {
	for _, svg := range []string{
		`<svg><text x="1" y="5">Pelican <tspan>riding</tspan></text></svg>`,
		`<svg><defs><clipPath id="c"><rect width="5" height="5"/></clipPath></defs><g clip-path="url('#c')"><path d="M0 0L10 10"/></g></svg>`,
		`<svg><path fill="url( &quot;#gradient-1&quot; )"/></svg>`,
		`<svg><path fill="url(#g)"/></svg>`,
	} {
		require.NoError(t, validatePelican(svg), svg)
	}
	for _, svg := range []string{
		`<svg><script/></svg>`, `<svg><animate/></svg>`, `<svg><foreignObject/></svg>`,
		`<svg><text onload="x"/></svg>`, `<svg><text style="fill:red"/></svg>`,
		`<svg><image href="https://example.invalid/a"/></svg>`,
		`<svg><use href="#x"/></svg>`, `<svg xml:base="https://example.invalid/"/>`,
		`<svg><path fill="url(https://example.invalid/a)"/></svg>`,
		`<svg><path fill="url('#g') url(https://example.invalid/a)"/></svg>`,
		`<svg><path fill="url(&quot;#g')"/></svg>`,
		`<svg><text xmlns="http://example.invalid">x</text></svg>`,
		`<!DOCTYPE svg><svg/>`, `<svg/>extra`, `<svg/><svg/>`, `<svg>`,
		`<svg>` + strings.Repeat(`<g>`, 33) + strings.Repeat(`</g>`, 33) + `</svg>`,
		`<svg>` + strings.Repeat(`<path/>`, 1001) + `</svg>`,
	} {
		require.ErrorIs(t, validatePelican(svg), errDrawingInvalid, svg[:min(80, len(svg))])
	}
	err := validatePelican("<svg>\n<animate/>\n</svg>")
	require.ErrorContains(t, err, "<animate>")
	require.ErrorContains(t, err, "line 2")
}

func TestChannelQualityPreservesRejectedSource(t *testing.T) {
	raw := "```svg\n<svg><animate/></svg>\n```"
	result := sampleQuality(t.Context(), func(_ context.Context, prompt string) (string, int, error) {
		if prompt == pelicanQuestion {
			return raw, 200, nil
		}
		return "", 503, nil
	}, renderPelican, func() bool { return true })
	require.Equal(t, "svgInvalid", result.Attempt.Failure)
	require.Equal(t, raw, result.Attempt.Raw, "retain original fences and whitespace")
	require.ErrorContains(t, validatePelican("<svg><animate/></svg>"), "<animate>")
	require.Contains(t, result.Attempt.Detail, "<animate>")
	data, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(data), "animate", "source must not leak into public quality summaries")
}

func TestChannelQualityPartialSource(t *testing.T) {
	result := sampleQuality(t.Context(), func(_ context.Context, prompt string) (string, int, error) {
		if prompt == pelicanQuestion {
			return "<svg><path", 200, errDrawingIncomplete
		}
		return "", 503, nil
	}, func(context.Context, string) ([]byte, error) {
		t.Fatal("partial source must not be rendered")
		return nil, nil
	}, func() bool { return true })
	require.Equal(t, "<svg><path", result.Attempt.Raw)
	require.Equal(t, "truncated", result.Attempt.Failure)
	require.True(t, result.Attempt.Truncated)
}

func TestChannelQualityLargeSource(t *testing.T) {
	raw := `<svg><desc>` + strings.Repeat("绘图", 32*1024) + `</desc><path d="M0 0L1 1"/></svg>`
	require.Greater(t, len(raw), 48*1024)
	require.NoError(t, validatePelican(raw))
	for _, failure := range []string{"", "svgInvalid", "truncated"} {
		a := newDrawingAttempt(time.Now(), raw, failure, nil)
		require.Equal(t, raw, a.Raw)
		require.Equal(t, failure == "truncated", a.Truncated)
	}
	require.NotContains(t, pelicanQuestion, "48 KiB")
}
