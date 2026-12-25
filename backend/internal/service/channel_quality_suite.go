package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"strconv"
	"strings"
)

const pelicanQuestion = `Generate an SVG of a pelican riding a bicycle. Return only a complete static SVG with a viewBox. Use self-contained geometric shapes, paths and presentation attributes, no scripts, images, external resources, stylesheets, filters or animation.`

func qualityError(code int, err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || code == http.StatusGatewayTimeout || code == http.StatusRequestTimeout:
		return "timeout"
	case code == http.StatusTooManyRequests:
		return "limited"
	case err != nil || code < 200 || code >= 300:
		return "unavailable"
	}
	return ""
}

func (q *channelQualityProbe) sample(ctx context.Context, m, reviewer *ChannelMonitor, active func() bool) ChannelQuality {
	result := ChannelQuality{Scores: map[string]int{}, Failures: map[string]string{}}
	reasoning, want := qualityQuestions(randIntInRange(31, 97), randIntInRange(4, 12), randIntInRange(101, 299))
	price := randIntInRange(2, 9)
	code := fmt.Sprintf(`Implement a fare calculator as one Go integer expression in n (number of stops, n>=0). First 3 stops are free; each additional stop costs %d; cap the total at 31. Only n, decimal integer literals, parentheses, +, -, *, min(a,b) and max(a,b) allowed. Return just the expression.`, price)
	for _, task := range []struct{ name, prompt string }{{"candy", modelEvaluationPrompt}, {"pelican", pelicanQuestion}, {"logic", reasoning}, {"code", code}} {
		if !active() {
			return result
		}
		text, status, err := q.request(ctx, m, task.prompt)
		if failure := qualityError(status, err); failure != "" {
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
			png, err := q.render(ctx, text)
			if err != nil {
				result.Failures[task.name] = "render"
				continue
			}
			result.PNG = png
			result.HasImage = true
			if reviewer == nil {
				result.Failures[task.name] = "reviewer"
				continue
			}
			if !active() {
				return result
			}
			raw, code, err := q.judge(ctx, reviewer, png)
			if failure := qualityError(code, err); failure != "" {
				result.Failures[task.name] = failure
				continue
			}
			value, ok := visualScore(raw)
			if !ok {
				result.Failures[task.name] = "invalid"
				continue
			}
			result.Scores[task.name] = value
		}
	}
	return result
}

// 下一轮自动复测，只有同一项目连续三轮异常才作确认。故障或漏跑中断该项连续计数。
func (r *ChannelQuality) finish(prev *ChannelQuality) {
	r.Streak = map[string]int{}
	r.Status = "passed"
	if len(r.Scores) == 4 {
		total := float64(30*r.Scores["candy"]+40*r.Scores["pelican"]+15*r.Scores["logic"]+15*r.Scores["code"]) / 100
		r.Score = &total
	} else {
		r.Status = "incomplete"
	}
	confirmed := 0
	for item, value := range r.Scores {
		if value == 100 || item == "pelican" && value >= 75 {
			continue
		}
		r.Streak[item] = 1
		if prev != nil && prev.CheckedAt != nil && prev.GroupID == r.GroupID && r.CheckedAt.Truncate(qualityInterval).Sub(prev.CheckedAt.Truncate(qualityInterval)) == qualityInterval {
			r.Streak[item] = min(3, prev.Streak[item]+1)
		}
		if r.Streak[item] >= 3 {
			confirmed++
		}
	}
	switch {
	case confirmed > 1:
		r.Status = "suspect"
	case r.Streak["pelican"] >= 3:
		r.Status = "drawing"
	case confirmed == 1:
		r.Status = "weak"
	case len(r.Streak) > 0:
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

func visualScore(raw string) (int, bool) {
	var values []*int
	if json.Unmarshal([]byte(raw), &values) != nil || len(values) != 5 {
		return 0, false
	}
	score := 0
	for _, v := range values {
		if v == nil || *v < 0 || *v > 20 {
			return 0, false
		}
		score += *v
	}
	return score, true
}
