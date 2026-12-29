package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 60" width="100" height="60">
<defs><linearGradient id="g"><stop offset="0" stop-color="red"/></linearGradient></defs>
<rect x="5" y="10" width="40" height="40" fill="url(#g)"/>
<use href="#g"/>
<text x="10" y="20">Hi</text>
</svg>`

func runSVG(t *testing.T, r *Registry, args map[string]any) (string, bool) {
	t.Helper()
	res, err := r.ExecuteDetailed(context.Background(), call("generate_svg", args))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return res.Content, res.IsError
}

func workspaceFiles(t *testing.T, r *Registry) []string {
	t.Helper()
	entries, err := os.ReadDir(r.workspace.path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestGenerateSVGSavesValidMarkup(t *testing.T) {
	r, _ := newTestRegistry(t)
	content, isErr := runSVG(t, r, map[string]any{"svg": validSVG})
	if isErr {
		t.Fatalf("generate_svg failed: %s", content)
	}
	if !generatedSVGName.MatchString(content) {
		t.Fatalf("content = %q, want a generated svg-<random>.svg name", content)
	}
	data, err := os.ReadFile(filepath.Join(r.workspace.path, content))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != validSVG {
		t.Fatalf("saved file = %q, want the validated source verbatim", data)
	}
}

func TestGenerateSVGCustomFilenameAndOverwrite(t *testing.T) {
	r, _ := newTestRegistry(t)
	content, isErr := runSVG(t, r, map[string]any{"svg": validSVG, "filename": "bar-chart.svg"})
	if isErr || content != "bar-chart.svg" {
		t.Fatalf("content = %q err=%v", content, isErr)
	}
	revised := strings.Replace(validSVG, ">Hi<", ">Bye<", 1)
	content, isErr = runSVG(t, r, map[string]any{"svg": revised, "filename": "bar-chart.svg"})
	if isErr || content != "bar-chart.svg" {
		t.Fatalf("overwrite: content = %q err=%v", content, isErr)
	}
	data, err := os.ReadFile(filepath.Join(r.workspace.path, "bar-chart.svg"))
	if err != nil || string(data) != revised {
		t.Fatalf("saved = %q, err %v", data, err)
	}
	for _, name := range []string{"../evil.svg", "sub/chart.svg", "chart.png", ".svg", "chart", "a..svg", `back\slash.svg`} {
		content, isErr = runSVG(t, r, map[string]any{"svg": validSVG, "filename": name})
		if !isErr {
			t.Errorf("filename %q accepted, content = %q", name, content)
		}
	}
}

func TestGenerateSVGWithoutViewBoxStillSaves(t *testing.T) {
	r, _ := newTestRegistry(t)
	content, isErr := runSVG(t, r, map[string]any{
		"svg": `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>`,
	})
	if isErr {
		t.Fatalf("missing viewBox should not fail generation: %s", content)
	}
	if !generatedSVGName.MatchString(content) {
		t.Fatalf("content = %q", content)
	}
}

func TestGenerateSVGRejectsBadMarkupAndWritesNoFile(t *testing.T) {
	for _, tc := range []struct {
		name, svg, want string
	}{
		{"empty", "  \n ", "svg is required"},
		{"malformed", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><rect></svg>`, "line"},
		{"unclosed root", `<svg xmlns="http://www.w3.org/2000/svg"><rect/>`, "line"},
		{"wrong root", `<html><body>x</body></html>`, "root element must be <svg>"},
		{"no root", `<!-- just a comment -->`, "missing <svg> root"},
		{"script", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><script>alert(1)</script></svg>`, "script"},
		{"foreignObject", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><foreignObject><body xmlns="http://www.w3.org/1999/xhtml">x</body></foreignObject></svg>`, "foreignObject"},
		{"event handler", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" onload="alert(1)"><rect width="1" height="1"/></svg>`, "event handler"},
		{"external href", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><image href="https://example.com/x.png"/></svg>`, "external href"},
		{"external xlink", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 1 1"><image xlink:href="other.svg"/></svg>`, "external xlink:href"},
		{"javascript href", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><a href="javascript:alert(1)"><text>x</text></a></svg>`, "external href"},
		{"external src", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><image src="x.png"/></svg>`, `"src"`},
		{"style url", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><rect width="1" height="1" style="fill:url(https://example.com/g)"/></svg>`, "external style reference"},
		{"style element import", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><style>@import "https://example.com/x.css";</style></svg>`, "@import"},
		{"doctype", `<!DOCTYPE svg [<!ENTITY x "y">]><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><text>&x;</text></svg>`, "DOCTYPE"},
		{"two roots", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"/><svg xmlns="http://www.w3.org/2000/svg"/>`, "single <svg> root"},
		{"animate href", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><a href="#x"><animate attributeName="href" values="https://example.com/"/><text>x</text></a></svg>`, "animation of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestRegistry(t)
			content, isErr := runSVG(t, r, map[string]any{"svg": tc.svg})
			if !isErr {
				t.Fatalf("accepted dangerous/invalid SVG, content = %q", content)
			}
			if !strings.Contains(content, tc.want) {
				t.Fatalf("content = %q, want substring %q", content, tc.want)
			}
			if files := workspaceFiles(t, r); len(files) != 0 {
				t.Fatalf("rejected SVG wrote files: %v", files)
			}
		})
	}
}

func TestGenerateSVGSizeCap(t *testing.T) {
	r, _ := newTestRegistry(t)
	big := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><!--` +
		strings.Repeat("x", maxSVGSize) + `--></svg>`
	content, isErr := runSVG(t, r, map[string]any{"svg": big})
	if !isErr || !strings.Contains(content, "MiB limit") {
		t.Fatalf("oversized SVG: content = %q err=%v", content, isErr)
	}
	if files := workspaceFiles(t, r); len(files) != 0 {
		t.Fatalf("oversized SVG wrote files: %v", files)
	}
}

func TestGenerateSVGUnknownOptionAndMissingSource(t *testing.T) {
	r, _ := newTestRegistry(t)
	content, isErr := runSVG(t, r, map[string]any{"svg": validSVG, "seed": 5})
	if !isErr || !strings.Contains(content, "unsupported generate_svg option") {
		t.Fatalf("unknown option: %q err=%v", content, isErr)
	}
	content, isErr = runSVG(t, r, map[string]any{"filename": "x.svg"})
	if !isErr || !strings.Contains(content, "svg is required") {
		t.Fatalf("missing source: %q err=%v", content, isErr)
	}
}

func TestGenerateSVGToggle(t *testing.T) {
	r, _ := newTestRegistry(t)
	for _, s := range r.Schemas() {
		if s.Name == "generate_svg" && !strings.Contains(s.Description, "generate_image") {
			t.Fatal("schema should steer raster requests to generate_image")
		}
	}
	r.ToggleTool("generate_svg", false)
	for _, s := range r.EnabledSchemas() {
		if s.Name == "generate_svg" {
			t.Fatal("disabled generate_svg still in EnabledSchemas")
		}
	}
	if _, err := r.ExecuteDetailed(context.Background(), call("generate_svg", map[string]any{"svg": validSVG})); err == nil {
		t.Fatal("disabled generate_svg call should be blocked")
	}
	// Other tools are unaffected by the svg toggle.
	if content, isErr := func() (string, bool) {
		res, err := r.ExecuteDetailed(context.Background(), call("write", map[string]any{"path": "note.txt", "content": "hi"}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Content, res.IsError
	}(); isErr {
		t.Fatalf("write affected by generate_svg toggle: %s", content)
	}
	r.ToggleTool("generate_svg", true)
	if content, isErr := runSVG(t, r, map[string]any{"svg": validSVG}); isErr || !generatedSVGName.MatchString(content) {
		t.Fatalf("re-enabled generate_svg: %q err=%v", content, isErr)
	}
}

func TestGenerateSVGNeedsNoApprovalGate(t *testing.T) {
	r, _ := newTestRegistry(t)
	if r.RequiresToolApproval("generate_svg") {
		t.Fatal("generate_svg is local text output and must not enter the paid-image approval path")
	}
}

func TestSVGPreview(t *testing.T) {
	const prefix = `{"filename":"chart.svg","svg":"<svg xmlns=\"http://www.w3.org/2000/svg\"><g>`
	const want = `<svg xmlns="http://www.w3.org/2000/svg"><g><rect/></g></svg>`
	for _, suffix := range []string{`<rect/>`, `<rect/><path d=\"M10 20`, `<rect/><text><tspan>abc</tspan>`, `<rect/>\u00`, `\u003crect/\u003e\`, `<rect/></g></svg>","filename":"x.svg"}`} {
		if got := SVGPreview(prefix + suffix); got != want {
			t.Errorf("suffix %q: got %q", suffix, got)
		}
	}
	for _, suffix := range []string{`<path d=\"M0`, `<script/>`, `<g onload=\"bad()\"><rect/>`, `<image href=\"https://example.com\"/>`, `<rect></circle>`, `<style>@import 'bad';</style>`} {
		if got := SVGPreview(prefix + suffix); got != "" {
			t.Errorf("unexpected preview %q", got)
		}
	}
}
