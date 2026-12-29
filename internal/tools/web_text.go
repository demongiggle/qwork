package tools

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/DemonGiggle/qwork/internal/llm"
	"golang.org/x/net/html"
)

func webText(ctx context.Context, res *webResource, meta *llm.WebPreview) (string, error) {
	text := string(res.data)
	switch res.media {
	case "text/html", "application/xhtml+xml":
		base, _ := url.Parse(res.url)
		var links []string
		title := false
		err := webTokens(ctx, text, func(t html.Token) bool {
			switch t.Type {
			case html.StartTagToken, html.SelfClosingTagToken:
				switch t.Data {
				case "title":
					title = true
				case "meta":
					var key, value string
					for _, a := range t.Attr {
						switch a.Key {
						case "name", "property":
							key = strings.ToLower(a.Val)
						case "content":
							value = a.Val
						}
					}
					if key == "description" || key == "og:description" {
						meta.Description = limitChars(strings.TrimSpace(value), 400)
					}
				case "a":
					if len(links) >= 128 || (meta.Mode != "links" && meta.Mode != "structured") {
						break
					}
					for _, a := range t.Attr {
						if a.Key != "href" || a.Val == "" || strings.HasPrefix(a.Val, "#") {
							continue
						}
						if u, e := base.Parse(a.Val); e == nil && validateWebURL(u) == nil {
							links = append(links, u.String())
						}
					}
				}
			case html.TextToken:
				if title && meta.Title == "" {
					meta.Title = limitChars(strings.TrimSpace(t.Data), 200)
				}
			case html.EndTagToken:
				if t.Data == "title" {
					title = false
				}
			}
			return true
		})
		if err != nil {
			return "", err
		}
		if meta.Mode == "links" {
			return strings.Join(links, "\n"), nil
		}
		body, err := extractWebText(ctx, text)
		if meta.Mode == "structured" {
			return webJSON(map[string]any{"title": meta.Title, "description": meta.Description, "text": body, "links": links})
		}
		return body, err
	case "text/csv", "text/tab-separated-values":
		if meta.Mode != "structured" {
			return text, nil
		}
		// Bound input before csv.Reader allocates a field for each delimiter.
		reader := csv.NewReader(io.LimitReader(strings.NewReader(text), maxOutput))
		if res.media == "text/tab-separated-values" {
			reader.Comma = '\t'
		}
		reader.FieldsPerRecord = -1
		rows := make([][]string, 0)
		for len(rows) < 500 {
			row, err := reader.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			if len(row) > 256 {
				return "", fmt.Errorf("too many table columns")
			}
			rows = append(rows, row)
		}
		return webJSON(rows)
	case "text/xml", "application/xml", "application/rss+xml", "application/atom+xml":
		var fields []string
		err := readWebXML(res.data, func(tok xml.Token, stack []string) {
			if len(stack) == 0 || len(fields) >= 1024 {
				return
			}
			if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "link" {
				for _, a := range t.Attr {
					if a.Name.Local == "href" {
						fields = append(fields, "link: "+a.Value)
						break
					}
				}
			}
			if t, ok := tok.(xml.CharData); ok {
				v := strings.TrimSpace(string(t))
				if v == "" {
					return
				}
				key := stack[len(stack)-1]
				if key == "title" && meta.Title == "" {
					meta.Title = limitChars(v, 200)
				}
				fields = append(fields, key+": "+v)
			}
		})
		if err != nil {
			return "", err
		}
		if meta.Mode == "structured" {
			return webJSON(fields)
		}
		if res.media != "text/xml" || meta.Mode == "text" {
			return strings.Join(fields, "\n"), nil
		}
	}
	if meta.Mode == "structured" {
		if isJSONMedia(res.media) {
			var b bytes.Buffer
			if err := json.Compact(&b, res.data); err != nil {
				return "", err
			}
			return b.String(), nil
		}
		return webJSON(map[string]string{"text": limitChars(text, maxOutput)})
	}
	return text, nil
}

func webJSON(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }

func readWebXML(data []byte, visit func(xml.Token, []string)) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	roots := 0
	for i := 0; i < 500000; i++ {
		tok, err := d.Token()
		if err == io.EOF {
			if roots != 1 {
				return fmt.Errorf("missing XML root")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return fmt.Errorf("XML directives are disabled")
		case xml.StartElement:
			if len(stack) == 0 {
				roots++
			}
			if roots > 1 || len(stack) >= 128 {
				return fmt.Errorf("invalid XML root or nesting limit")
			}
			stack = append(stack, t.Name.Local)
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(t)) != 0 {
				return fmt.Errorf("unexpected text outside XML root")
			}
		}
		visit(tok, stack)
		if _, ok := tok.(xml.EndElement); ok {
			stack = stack[:len(stack)-1]
		}
	}
	return fmt.Errorf("XML token limit exceeded")
}

func validateWebSVG(data []byte) error {
	if err := validateSVG(string(data)); err != nil {
		return err
	}
	var unsafe bool
	err := readWebXML(data, func(tok xml.Token, stack []string) {
		if t, ok := tok.(xml.StartElement); ok {
			switch strings.ToLower(t.Name.Local) {
			case "animate", "animatetransform", "animatemotion", "set", "discard", "image", "filter", "feimage", "use":
				unsafe = true
			}
			if len(stack) == 1 && t.Name.Space != "http://www.w3.org/2000/svg" {
				unsafe = true
			}
		}
	})
	if unsafe {
		return fmt.Errorf("unsupported active or complex SVG content")
	}
	return err
}
