package tools

import (
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// SVG generation is local text output: the model authors the markup, this
// registry validates and sanitizes it, then saves it to the session
// workspace. Unlike generate_image there is no provider call, no key, and
// no paid-image approval; the tool toggle (ToolEnabled) is its gate.
const (
	maxSVGSize     = 1 << 20 // 1 MiB of markup
	maxSVGElements = 10000
	maxSVGDepth    = 256
)

// generatedSVGName mirrors generatedImageName for files this tool creates
// under a random name.
var generatedSVGName = regexp.MustCompile(`^svg-[A-Za-z0-9]+[.]svg$`)

// customSVGName permits a model-chosen basename (no directories) so a
// follow-up generate_svg call can revise the same workspace file, which
// the vault then records as a new version.
var customSVGName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*[.]svg$`)

func svgToolSchema() llm.Tool {
	const description = `Create an SVG file from complete <svg>...</svg> markup you author locally—no provider call, key, or charge.
Use for charts, diagrams, icons, logos, and anything needing crisp text or infinite scaling; use generate_image for photos, paintings, and other raster artwork.
Always include xmlns="http://www.w3.org/2000/svg" and a viewBox.
The markup is checked before saving: it must be well-formed XML with an <svg> root, at most 1 MiB, and contain no <script>, <foreignObject>, event-handler (on*) attributes, or external href/src/style references—only internal references such as href="#id" and url(#id). Rejected markup returns a fixable error and writes no file; correct it and call again.
Omit filename to save as svg-<random>.svg, or pass a plain .svg basename to create or replace that workspace file. The UI previews the result with a download link automatically: never add embed markdown for it and never use write/shell for generated SVG.`
	return llm.Tool{Name: "generate_svg", Description: description, Parameters: map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"svg"},
		"properties": map[string]any{
			"svg":      strParam("Complete SVG markup. Root element must be <svg> with an xmlns and viewBox. No scripts, event handlers, or external references."),
			"filename": strParam("Optional .svg basename in the workspace root (letters, digits, '.', '_' or '-'), e.g. bar-chart.svg. Defaults to a generated svg-<random>.svg name. Pass the same name again to revise that file."),
		},
	}}
}

// generateSVG validates source, then saves it under the session workspace.
// The returned content is exactly the saved filename, like generate_image,
// so the web UI can auto-embed the preview and download. Dangerous markup
// is rejected rather than stripped: the file is saved verbatim once safe,
// and the model can fix a precise error in the same turn.
func (r *Registry) generateSVG(args map[string]json.RawMessage) (string, error) {
	var svg, filename string
	for k, v := range args {
		var dst *string
		switch k {
		case "svg":
			dst = &svg
		case "source", "content": // accepted aliases for older/convenient callers
			dst = &svg
		case "filename":
			dst = &filename
		case "name":
			dst = &filename
		default:
			return "", fmt.Errorf("unsupported generate_svg option %q", k)
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return "", fmt.Errorf("%s must be a string", k)
		}
	}
	source := strings.TrimSpace(strings.TrimPrefix(svg, "\ufeff"))
	if source == "" {
		return "", fmt.Errorf("svg is required: provide complete <svg>...</svg> markup")
	}
	if len(source) > maxSVGSize {
		return "", fmt.Errorf("SVG source is %d bytes, over the %d MiB limit; simplify the markup and retry", len(source), maxSVGSize/(1024*1024))
	}
	if err := validateSVG(source); err != nil {
		return "", err
	}
	name := strings.TrimSpace(filename)
	if name == "" {
		name = "svg-" + rand.Text() + ".svg"
	} else if !customSVGName.MatchString(name) || strings.Contains(name, "..") {
		return "", fmt.Errorf("filename %q must be a plain .svg basename such as bar-chart.svg (no directories)", filename)
	}
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	root, err := r.OpenWorkspace()
	if err != nil {
		return "", err
	}
	defer root.Close()
	// Replace the workspace entry instead of truncating a target that might
	// share an inode with a file outside this root (same rule as write).
	perm, preserve := os.FileMode(0o644), false
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("generate_svg target %q must be a regular file", name)
		}
		perm, preserve = info.Mode().Perm(), true
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := writeFileAtomic(root, name, []byte(source), perm, preserve); err != nil {
		return "", fmt.Errorf("could not save generated SVG: %w", err)
	}
	return name, nil
}

// Elements that can run script, embed active content, or pull in external
// documents when a saved SVG is opened outside the sandboxed chat preview.
var svgBlockedElements = map[string]bool{
	"script": true, "foreignobject": true, "handler": true, "listener": true,
	"iframe": true, "embed": true, "object": true, "applet": true,
	"frame": true, "frameset": true, "link": true, "base": true, "meta": true,
}

// Attributes that load an external or embedded resource. Internal fragment
// references (href="#id") are the only URLs allowed anywhere.
var svgResourceAttrs = map[string]bool{
	"src": true, "action": true, "formaction": true,
	"poster": true, "data": true, "cite": true, "background": true,
}

func validateSVG(source string) error {
	dec := xml.NewDecoder(strings.NewReader(source))
	dec.Strict = true
	var stack []string // lower-cased element names, innermost last
	elements, seenRoot, rootClosed := 0, false, false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			line := 0
			var syn *xml.SyntaxError
			if errors.As(err, &syn) {
				line = syn.Line
			}
			if line > 0 {
				return fmt.Errorf("invalid SVG XML at line %d: %v; fix the markup and call generate_svg again", line, err)
			}
			return fmt.Errorf("invalid SVG XML: %v; fix the markup and call generate_svg again", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			elements++
			if elements > maxSVGElements {
				return fmt.Errorf("SVG has more than %d elements; simplify the markup and retry", maxSVGElements)
			}
			if len(stack)+1 > maxSVGDepth {
				return fmt.Errorf("SVG is nested more than %d elements deep; flatten the markup and retry", maxSVGDepth)
			}
			if rootClosed {
				return fmt.Errorf("SVG must have a single <svg> root element; remove the content after </svg> and retry")
			}
			if !seenRoot {
				if local != "svg" {
					return fmt.Errorf("SVG root element must be <svg>, got <%s>; provide complete <svg>...</svg> markup and retry", t.Name.Local)
				}
				seenRoot = true
			}
			if svgBlockedElements[local] {
				return fmt.Errorf("<%s> is not allowed in generated SVG because it can run script or load external content; remove it and retry", t.Name.Local)
			}
			for _, attr := range t.Attr {
				if err := checkSVGAttribute(local, attr); err != nil {
					return err
				}
			}
			stack = append(stack, local)
		case xml.EndElement:
			if n := len(stack); n > 0 {
				stack = stack[:n-1]
			}
			if len(stack) == 0 {
				rootClosed = true
			}
		case xml.CharData:
			text := string(t)
			if len(stack) == 0 {
				if strings.TrimSpace(text) != "" {
					return fmt.Errorf("content outside the <svg> root element is not allowed; provide only <svg>...</svg> markup")
				}
				continue
			}
			if stack[len(stack)-1] == "style" {
				if err := checkSVGStyle(text); err != nil {
					return err
				}
			}
		case xml.Directive:
			// DOCTYPE can define entities that expand when the file is
			// opened elsewhere; generated SVG never needs one.
			return fmt.Errorf("DOCTYPE and other markup declarations are not allowed in generated SVG; remove them and retry")
		case xml.ProcInst:
			if strings.EqualFold(t.Target, "xml-stylesheet") {
				return fmt.Errorf("<?xml-stylesheet?> loads an external stylesheet and is not allowed in generated SVG; use a <style> element instead")
			}
		}
	}
	if !seenRoot {
		return fmt.Errorf("missing <svg> root element; provide complete <svg>...</svg> markup and retry")
	}
	if len(stack) > 0 {
		return fmt.Errorf("unclosed <%s> element; close every element, including the <svg> root, and retry", stack[len(stack)-1])
	}
	return nil
}

func checkSVGAttribute(elem string, attr xml.Attr) error {
	local := strings.ToLower(attr.Name.Local)
	display := attr.Name.Local
	if strings.Contains(attr.Name.Space, "1999/xlink") {
		display = "xlink:" + local
	}
	value := strings.TrimSpace(attr.Value)
	if strings.HasPrefix(local, "on") {
		return fmt.Errorf("event handler attribute %q is not allowed in generated SVG; remove it and retry", attr.Name.Local)
	}
	if local == "href" {
		if !svgInternalRef(value) {
			return fmt.Errorf("external %s reference %q is not allowed in generated SVG; use an internal reference such as href=\"#id\" or draw the content directly", display, attr.Value)
		}
		return nil
	}
	if svgResourceAttrs[local] {
		return fmt.Errorf("attribute %q loads an external or embedded resource and is not allowed in generated SVG; remove it and retry", attr.Name.Local)
	}
	if local == "style" {
		return checkSVGStyle(attr.Value)
	}
	switch elem {
	case "animate", "set", "animatetransform", "animatemotion":
		target := strings.ToLower(strings.Join(strings.Fields(value), ""))
		if local == "attributename" && (target == "href" || target == "xlink:href" || strings.HasPrefix(target, "on")) {
			return fmt.Errorf("animation of %q is not allowed in generated SVG; remove the <%s> animation and retry", attr.Value, elem)
		}
		if (local == "values" || local == "to" || local == "from" || local == "by") &&
			strings.Contains(strings.ToLower(attr.Value), "javascript:") {
			return fmt.Errorf("animation value %q is not allowed in generated SVG; remove it and retry", attr.Value)
		}
	}
	return nil
}

// svgInternalRef reports whether value is a same-document fragment
// reference such as "#gradient"—the only URL a generated SVG may use.
func svgInternalRef(value string) bool {
	if len(value) < 2 || value[0] != '#' {
		return false
	}
	for _, c := range value {
		if c <= ' ' || c == 0x7f {
			return false
		}
	}
	return true
}

func checkSVGStyle(css string) error {
	lower := strings.ToLower(css)
	for _, bad := range []string{"@import", "expression(", "javascript:", "vbscript:", "-moz-binding", "behavior:"} {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("style content %q is not allowed in generated SVG; remove external or scripted CSS and retry", bad)
		}
	}
	for rest := lower; ; {
		i := strings.Index(rest, "url(")
		if i < 0 {
			return nil
		}
		rest = rest[i+len("url("):]
		end := strings.Index(rest, ")")
		if end < 0 {
			return fmt.Errorf("style url(...) is missing its closing ')'; fix the CSS and retry")
		}
		ref := strings.TrimSpace(strings.Trim(rest[:end], `"' `))
		rest = rest[end+1:]
		if !svgInternalRef(ref) {
			return fmt.Errorf("external style reference %q is not allowed in generated SVG; use an internal reference such as url(#id)", ref)
		}
	}
}
