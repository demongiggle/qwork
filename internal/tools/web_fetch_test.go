package tools

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fixtureArchive(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, value := range parts {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRichWebFetch(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 12, 5))); err != nil {
		t.Fatal(err)
	}
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`
	files := map[string]struct{ typ, data string }{
		"/page":   {"text/html", `<head><title>News</title><meta name="description" content="Today"></head><a href="/item">Item</a><a href="javascript:alert()">test</a><a href="http://127.0.0.1">private</a>`},
		"/csv":    {"text/csv", "row,data\n1,\"x,y\"\n"},
		"/rss":    {"application/rss+xml", "<rss><item><title>New article</title></item></rss>"},
		"/xml":    {"application/xml", "<!DOCTYPE foo><foo/>"},
		"/image":  {"image/png", img.String()},
		"/bad":    {"image/jpeg", img.String()},
		"/svg":    {"image/svg+xml", svg},
		"/script": {"image/svg+xml", strings.Replace(svg, "<rect/>", "<script/>", 1)},
		"/zip":    {"application/zip", string(fixtureArchive(t, map[string]string{"data.txt": "secret bytes"}))},
		"/unsafe": {"application/zip", string(fixtureArchive(t, map[string]string{"../evil": "secret bytes"}))},
		"/doc":    {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", string(fixtureArchive(t, map[string]string{"[Content_Types].xml": "<Types/>", "word/document.xml": "<doc><p><t>Hello Word</t></p></doc>"}))},
		"/ppt":    {docSlides, string(fixtureArchive(t, map[string]string{"[Content_Types].xml": "<Types/>", "ppt/slides/slide1.xml": "<slide><p><t>Hello slides</t></p></slide>"}))},
		"/sheet":  {docSheet, string(fixtureArchive(t, map[string]string{"[Content_Types].xml": "<Types/>", "xl/sharedStrings.xml": "<sst><si><t>Value</t></si></sst>", "xl/worksheets/sheet1.xml": `<sheet><row><c t="s"><v>0</v></c><c><v>42</v></c></row></sheet>`}))},
		"/text":   {"text/plain", "世界hello"},
	}
	r := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		f := files[req.URL.Path]
		w.Header().Set("Content-Type", f.typ)
		fmt.Fprint(w, f.data)
	})
	var events []WebProgress
	r.OnWebProgress = func(p WebProgress) { events = append(events, p) }
	for _, tc := range []struct {
		path, mode, want string
		fail             bool
	}{
		{"/page", "links", "http://fixture.example/item", false}, {"/page", "metadata", "Title: News", false}, {"/csv", "structured", `["1","x,y"]`, false}, {"/rss", "auto", "New article", false}, {"/xml", "auto", "directives", true},
		{"/image", "auto", "12 × 5", false}, {"/bad", "auto", "invalid image", true}, {"/svg", "auto", "Validated SVG", false}, {"/script", "auto", "not allowed", true},
		{"/zip", "auto", "data.txt", false}, {"/unsafe", "auto", "unsafe", true}, {"/doc", "auto", "Hello Word", false}, {"/ppt", "auto", "Hello slides", false}, {"/sheet", "auto", "Value\t42", false}, {"/text", "preview", "Size:", false},
	} {
		t.Run(tc.path+tc.mode, func(t *testing.T) {
			events = nil
			res := webResult(t, r, "web_fetch", map[string]any{"url": "http://fixture.example" + tc.path, "mode": tc.mode})
			if res.IsError != tc.fail || !strings.Contains(res.Content, tc.want) || strings.Contains(res.Content, "secret bytes") || strings.Contains(res.Content, "127.0.0.1") {
				t.Fatalf("%+v", res)
			}
			if tc.fail {
				if res.WebPreview != nil {
					t.Fatal("preview for rejected file")
				}
				return
			}
			if res.WebPreview == nil || len(events) < 3 || events[len(events)-1].Read == 0 {
				t.Fatalf("missing preview progress: %+v", res)
			}
			if tc.path == "/image" || tc.path == "/svg" || tc.mode == "preview" {
				token := res.WebPreview.Token
				if token == "" || strings.Contains(res.Content, token) {
					t.Fatal("missing or leaked token")
				}
				w := httptest.NewRecorder()
				r.ServeWebPreview(w, httptest.NewRequest("GET", "/api/web-preview/"+token, nil))
				if w.Code != 200 || w.Body.Len() == 0 || w.Header().Get("X-Content-Type-Options") != "nosniff" {
					t.Fatal(w.Code, w.Header())
				}
				if tc.mode == "preview" && (!strings.Contains(w.Body.String(), "世界") || strings.Contains(res.Content, "世界")) {
					t.Fatal("preview leaked into context")
				}
			}
		})
	}
	events = nil
	result := webResult(t, r, "web_fetch", map[string]any{"url": "http://fixture.example/text", "max_chars": 2, "preview": false})
	if result.WebPreview != nil || len(events) != 0 || !strings.HasSuffix(result.Content, "世界") {
		t.Fatal(result, events)
	}
}

func TestWebMediaPlayback(t *testing.T) {
	data := append([]byte("\x00\x00\x00\x18ftypisom"), make([]byte, 2*mediaProbe)...)
	r := fixtureWeb(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Error("private headers forwarded")
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, req, "file.mp4", time.Time{}, bytes.NewReader(data))
	})
	var last WebProgress
	r.OnWebProgress = func(p WebProgress) { last = p }
	res := webResult(t, r, "web_fetch", map[string]any{"url": "http://fixture.example/file.mp4"})
	if res.IsError || res.WebPreview == nil || last.Read != mediaProbe || last.Total != int64(len(data)) {
		t.Fatalf("%+v %+v", res, last)
	}
	for _, tc := range []struct {
		span string
		code int
	}{{"bytes=0-499", 206}, {"bytes=100000-", 206}, {"bytes=0-2,4-6", 416}, {"bytes=999999-", 416}} {
		req := httptest.NewRequest("GET", "/api/web-preview/"+res.WebPreview.Token, nil)
		req.Header.Set("Range", tc.span)
		req.Header.Set("Cookie", "local=private")
		req.Header.Set("Authorization", "private")
		w := httptest.NewRecorder()
		r.ServeWebPreview(w, req)
		if w.Code != tc.code || tc.span == "bytes=0-499" && !bytes.Equal(w.Body.Bytes(), data[:500]) {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
}

func TestWebPreviewCacheBound(t *testing.T) {
	var c webCache
	first := c.add(&webResource{data: make([]byte, 1)})
	for range 48 {
		c.add(&webResource{data: make([]byte, 2)})
	}
	if len(c.entries) != 48 || c.used != 96 || c.entries[first] != nil {
		t.Fatal("old preview retained")
	}
}

// Typeset text can encode word breaks entirely as TJ positioning offsets.
func TestWebPDFWordSpacing(t *testing.T) {
	stream := "BT /F1 12 Tf 60 700 Td [(A) -300 (test)] TJ [(ing)] TJ 0 -16 Td (Next line) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var b, x bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	for i, obj := range objects {
		fmt.Fprintf(&x, "%010d 00000 n \n", b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&b, "xref\n0 6\n0000000000 65535 f \n%strailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", x.String(), b.Len())
	result, err := parseBinary("application/pdf", b.Bytes())
	if err != nil || !strings.Contains(result.Text, "A testing\nNext line") {
		t.Fatalf("PDF text %q (%v)", result.Text, err)
	}
}
