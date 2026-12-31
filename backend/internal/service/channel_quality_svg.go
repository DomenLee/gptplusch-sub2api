package service

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const DrawingAttemptLimit = 20

var drawingID = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.:-]*$`)

func localDrawingURL(value string) bool {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(strings.ToLower(value), "url(") || !strings.HasSuffix(value, ")") {
		return false
	}
	id := strings.TrimSpace(value[4 : len(value)-1])
	if len(id) >= 2 && (id[0] == '\'' || id[0] == '"') && id[len(id)-1] == id[0] {
		id = id[1 : len(id)-1]
	}
	return strings.HasPrefix(id, "#") && drawingID.MatchString(id[1:])
}

func staticPelican(raw string) bool { return validatePelican(raw) == nil }

// Only passive SVG is rasterized. Raw model output is retained separately as text.
func validatePelican(raw string) error {
	dec := xml.NewDecoder(strings.NewReader(raw))
	fail := func(reason string) error {
		line, column := dec.InputPos()
		return fmt.Errorf("%w: %s (line %d, column %d)", errDrawingInvalid, reason, line, column)
	}
	depth, count := 0, 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if depth == 0 && count > 0 {
				return nil
			}
			return fail("missing or incomplete SVG root")
		}
		if err != nil {
			// Do not copy the parser's message: it can include arbitrary model text.
			return fail("malformed XML")
		}
		switch el := tok.(type) {
		case xml.StartElement:
			if depth == 0 && (count != 0 || el.Name.Local != "svg") {
				return fail("expected one SVG root")
			}
			if el.Name.Space != "" && el.Name.Space != "http://www.w3.org/2000/svg" {
				return fail("unsupported element namespace")
			}
			depth++
			count++
			if depth > 32 || count > 1000 {
				return fail("SVG exceeds depth or element limit")
			}
			switch el.Name.Local {
			case "svg", "g", "defs", "title", "desc", "circle", "ellipse", "polygon", "path", "rect", "line", "polyline", "linearGradient", "radialGradient", "stop", "text", "tspan", "clipPath":
			default:
				return fail(fmt.Sprintf("unsupported element <%s>", shortDrawingName(el.Name.Local)))
			}
			for _, attr := range el.Attr {
				name := strings.ToLower(attr.Name.Local)
				value := strings.ToLower(attr.Value)
				if name == "href" || name == "base" || name == "style" || strings.HasPrefix(name, "on") || strings.Contains(value, "\\") || strings.Contains(value, "/*") {
					return fail(fmt.Sprintf("unsupported attribute %s on <%s>", shortDrawingName(attr.Name.Local), shortDrawingName(el.Name.Local)))
				}
				if strings.Contains(value, "url") && !localDrawingURL(attr.Value) {
					return fail(fmt.Sprintf("only local url(#id) references allowed in %s", shortDrawingName(attr.Name.Local)))
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(el)) != 0 {
				return fail("text outside SVG root")
			}
		case xml.Comment:
		case xml.ProcInst:
			if el.Target != "xml" || count != 0 {
				return fail("unsupported processing instruction")
			}
		default:
			return fail("unsupported XML directive")
		}
	}
}

func shortDrawingName(name string) string {
	if len(name) > 64 {
		return name[:64] + "…"
	}
	return name
}
