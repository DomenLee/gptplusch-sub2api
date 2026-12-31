package service

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const pelicanQuestion = `Generate an SVG of a pelican riding a bicycle. Return only a complete static SVG with a viewBox. Use self-contained geometric shapes, paths and presentation attributes. Allowed elements: svg, g, defs, title, desc, circle, ellipse, polygon, path, rect, line, polyline, linearGradient, radialGradient, stop, text, tspan, clipPath. Use presentation attributes, not style attributes. References must be local url(#id). No scripts, event handlers, href, images, external resources, stylesheets, filters or animation. Keep output below 1000 elements.`

func qualityError(code int, err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) || code == http.StatusGatewayTimeout || code == http.StatusRequestTimeout:
		return "timeout"
	case code == http.StatusTooManyRequests:
		return "limited"
	case err != nil || code < 200 || code >= 300:
		return "unavailable"
	}
	return ""
}

func drawingFailure(code int, err error) string {
	failure := qualityError(code, err)
	switch {
	case errors.Is(err, errDrawingInvalid):
		return "svgInvalid"
	case errors.Is(err, errDrawingIncomplete):
		return "truncated"
	case errors.Is(err, errDrawingLimit):
		return "tooLarge"
	case failure == "timeout" || failure == "limited":
		return failure
	case code >= 500 || errors.Is(err, errDrawingUpstream):
		return "upstream"
	case code == 401 || code == 403:
		return "configuration"
	case code == 0 && err != nil:
		return "connection"
	}
	return failure
}

func sampleQuality(ctx context.Context, request func(context.Context, string) (string, int, error), render func(context.Context, string) ([]byte, error), active func() bool, onAttempt ...func(DrawingAttempt)) ChannelQuality {
	result := ChannelQuality{Scores: map[string]int{}, Failures: map[string]string{}}
	saveAttempt := func() {
		for _, save := range onAttempt {
			save(*result.Attempt)
		}
	}
	reasoning, want := qualityQuestions(randIntInRange(31, 97), randIntInRange(4, 12), randIntInRange(101, 299))
	price := randIntInRange(2, 9)
	code := fmt.Sprintf(`Implement a fare calculator as one Go integer expression in n (number of stops, n>=0). First 3 stops are free; each additional stop costs %d; cap the total at 31. Only n, decimal integer literals, parentheses, +, -, *, min(a,b) and max(a,b) allowed. Return just the expression.`, price)
	for _, task := range []struct{ name, prompt string }{{"candy", modelEvaluationPrompt}, {"pelican", pelicanQuestion}, {"logic", reasoning}, {"code", code}} {
		if !active() {
			return result
		}
		start := time.Now()
		text, status, err := request(ctx, task.prompt)
		if task.name == "pelican" {
			result.Attempt = newDrawingAttempt(start, text, drawingFailure(status, err), err)
		}
		if failure := qualityError(status, err); failure != "" {
			if task.name == "pelican" {
				saveAttempt()
			}
			slog.Warn("channel_quality: task request failed", "task", task.name, "failure", failure, "status", status, "duration_ms", time.Since(start).Milliseconds(), "has_err", err != nil)
			result.Failures[task.name] = failure
			continue
		}
		text = strings.TrimSpace(text)
		switch task.name {
		case "candy":
			grade, _ := gradeModelEvaluation(text)
			if grade == "ungraded" {
				result.Failures[task.name] = "invalid"
				continue
			}
			result.Scores[task.name] = 0
			if grade == "correct" {
				result.Scores[task.name] = 100
			}
		case "logic":
			scored := scoreQuality(text, want)
			if scored.Status == "invalid" {
				result.Failures[task.name] = "invalid"
				continue
			}
			result.Passed = scored.Passed
			result.Scores[task.name] = scored.Passed * 100 / 3
		case "code":
			value, ok := scoreProgram(text, price)
			if !ok {
				result.Failures[task.name] = "invalid"
				continue
			}
			result.Scores[task.name] = value
		case "pelican":
			png, err := render(ctx, text)
			result.Attempt.DrawingMS = time.Since(start).Milliseconds()
			if err != nil || len(png) == 0 {
				failure := "render"
				if errors.Is(err, errDrawingInvalid) {
					failure = "svgInvalid"
					result.Attempt.Detail = err.Error()
				}
				result.Attempt.Failure = failure
				result.Failures[task.name] = "render"
				saveAttempt()
				continue
			}
			result.PNG = png
			result.HasImage = true
			saveAttempt()
		}
	}
	return result
}

func (q *channelQualityProbe) sample(ctx context.Context, m *ChannelMonitor, active func() bool, onAttempt ...func(DrawingAttempt)) ChannelQuality {
	var start time.Time
	var duration int64
	var failure string
	request := func(ctx context.Context, prompt string) (string, int, error) {
		if prompt != pelicanQuestion {
			if !start.IsZero() {
				reportDrawing(ctx, "checking", 0)
			}
			return q.request(ctx, m, prompt)
		}
		start = time.Now()
		reportDrawing(ctx, "requesting", 0)
		text, code, err := q.request(ctx, m, prompt)
		failure = drawingFailure(code, err)
		if failure != "" {
			duration = time.Since(start).Milliseconds()
			reportDrawing(ctx, "checking", 0)
		}
		return text, code, err
	}
	render := func(ctx context.Context, text string) ([]byte, error) {
		reportDrawing(ctx, "rendering", len(text))
		png, err := q.render(ctx, text)
		duration = time.Since(start).Milliseconds()
		reportDrawing(ctx, "checking", len(text))
		if errors.Is(err, errDrawingInvalid) {
			failure = "svgInvalid"
		}
		if err == nil && len(png) == 0 {
			err = errors.New("empty drawing")
		}
		return png, err
	}
	result := sampleQuality(ctx, request, render, active, onAttempt...)
	result.DrawingMS = duration
	if failure != "" {
		result.Failures["pelican"] = failure
	}
	return result
}

// 下一轮自动复测，只有同一项目连续三轮异常才作确认。故障或漏跑中断该项连续计数。
func (r *ChannelQuality) finish(prev *ChannelQuality) {
	r.Streak = map[string]int{}
	for _, item := range []string{"candy", "logic", "code"} {
		value, ok := r.Scores[item]
		if !ok || r.Failures[item] != "" || value == 100 {
			continue
		}
		r.Streak[item] = 1
		if prev != nil && prev.CheckedAt != nil && r.CheckedAt != nil && prev.GroupID == r.GroupID && r.CheckedAt.Truncate(qualityInterval).Sub(prev.CheckedAt.Truncate(qualityInterval)) == qualityInterval {
			r.Streak[item] = min(3, prev.Streak[item]+1)
		}
	}
	r.summarize()
}

// 状态和复测只看三道客观题。开启评审的轮次必须四项齐全才给综合分，失败不按零分计算。
func (r *ChannelQuality) summarize() {
	r.Score = nil
	r.Status = "passed"
	total, checked, confirmed, rechecking := 0, 0, 0, false
	for _, item := range []struct {
		name   string
		weight int
	}{{"candy", 2}, {"logic", 1}, {"code", 1}} {
		value, ok := r.Scores[item.name]
		if !ok || r.Failures[item.name] != "" {
			continue
		}
		checked++
		total += value * item.weight
		if value == 100 {
			continue
		}
		rechecking = true
		if r.Streak[item.name] >= 3 {
			confirmed++
		}
	}
	if checked != 3 {
		r.Status = "incomplete"
	} else if r.Review == nil {
		score := float64(total) / 4
		r.Score = &score
	} else if r.Review.Score != nil && r.Review.Failure == "" {
		// total = 2 * 糖果 + 逻辑 + 编程
		score := float64(15*total+40*(*r.Review.Score)) / 100
		r.Score = &score
	}
	switch {
	case confirmed > 1:
		r.Status = "suspect"
	case confirmed == 1:
		r.Status = "weak"
	case rechecking:
		r.Status = "rechecking"
	}
}

// 只解释受限算术 AST，不编译、执行模型生成的程序。
func scoreProgram(text string, price int) (int, bool) {
	if len(text) > 256 {
		return 0, false
	}
	expr, err := parser.ParseExpr(text)
	if err != nil {
		return 0, false
	}
	passed := 0
	for n := 0; n < 50; n++ {
		value, ok := evalFare(expr, n)
		if !ok {
			return 0, false
		}
		if value == min(31, max(0, n-3)*price) {
			passed++
		}
	}
	return 2 * passed, true
}

func evalFare(expr ast.Expr, n int) (int, bool) {
	switch v := expr.(type) {
	case *ast.ParenExpr:
		return evalFare(v.X, n)
	case *ast.Ident:
		return n, v.Name == "n"
	case *ast.BasicLit:
		number, err := strconv.Atoi(v.Value)
		return number, err == nil && v.Kind == token.INT && number <= 10000 && strconv.Itoa(number) == v.Value
	case *ast.CallExpr:
		name, ok := v.Fun.(*ast.Ident)
		if !ok || len(v.Args) != 2 || v.Ellipsis.IsValid() {
			return 0, false
		}
		a, x := evalFare(v.Args[0], n)
		b, y := evalFare(v.Args[1], n)
		switch name.Name {
		case "min":
			return min(a, b), x && y
		case "max":
			return max(a, b), x && y
		}
	case *ast.BinaryExpr:
		a, x := evalFare(v.X, n)
		b, y := evalFare(v.Y, n)
		if !x || !y {
			return 0, false
		}
		var z int64
		switch v.Op {
		case token.ADD:
			z = int64(a) + int64(b)
		case token.SUB:
			z = int64(a) - int64(b)
		case token.MUL:
			z = int64(a) * int64(b)
		default:
			return 0, false
		}
		return int(z), z >= -1000000 && z <= 1000000
	}
	return 0, false
}
