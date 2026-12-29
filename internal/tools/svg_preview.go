package tools

import (
	"encoding/json"
	"encoding/xml"
	"strings"
)

// SVGPreview returns a validated, temporary image from a streaming tool call.
// The original arguments remain untouched for final validation and saving.
func SVGPreview(args string) string {
	if len(args) > 6*maxSVGSize {
		return ""
	}
	source := partialSVGString(args)
	if len(source) > maxSVGSize {
		return ""
	}
	dec := xml.NewDecoder(strings.NewReader(source))
	var stack, parents []string
	var end int64
	// Only synthesize closing tags for containers. Never display unfinished
	// paths, text, styles, or definitions, even when a nested tag is complete.
	containers := 0
	for count := 0; ; {
		tok, err := dec.RawToken()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			count++
			if count > maxSVGElements || len(stack) >= maxSVGDepth {
				return ""
			}
			name := t.Name.Local
			if t.Name.Space != "" {
				name = t.Name.Space + ":" + name
			}
			if len(stack) == containers && (t.Name.Local == "svg" || t.Name.Local == "g") {
				containers++
			}
			stack = append(stack, name)
		case xml.EndElement:
			if len(stack) == 0 {
				return ""
			}
			stack = stack[:len(stack)-1]
			containers = min(containers, len(stack))
			if len(stack) == containers {
				end = dec.InputOffset()
				parents = append(parents[:0], stack...)
			}
		}
	}
	if end == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(source[:end])
	for i := len(parents) - 1; i >= 0; i-- {
		b.WriteString("</" + parents[i] + ">")
	}
	frame := b.String()
	if len(frame) > maxSVGSize || validateSVG(frame) != nil {
		return ""
	}
	return frame
}

// Decode only the SVG field. A chunk can end inside a JSON escape, and the
// filename may precede or follow the markup.
func partialSVGString(args string) string {
	d := json.NewDecoder(strings.NewReader(args))
	if t, _ := d.Token(); t != json.Delim('{') {
		return ""
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "svg", "source", "content":
			rest := strings.TrimSpace(args[d.InputOffset():])
			if !strings.HasPrefix(rest, ":") {
				return ""
			}
			raw := strings.TrimSpace(rest[1:])
			if len(raw) == 0 || raw[0] != '"' {
				return ""
			}
			// Stop at a potential tag boundary, before any partial escape.
			// Decode one value so a following filename is never included.
			end := strings.LastIndexByte(raw, '>') + 1
			for _, escaped := range []string{`\u003e`, `\u003E`} {
				if i := strings.LastIndex(raw, escaped); i >= 0 {
					end = max(end, i+len(escaped))
				}
			}
			if end == 0 {
				return ""
			}
			var source string
			if json.NewDecoder(strings.NewReader(raw[:end]+`"`)).Decode(&source) != nil {
				return ""
			}
			return strings.TrimPrefix(source, "\ufeff")
		default:
			var skip json.RawMessage
			if d.Decode(&skip) != nil {
				return ""
			}
		}
	}
	return ""
}
