package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const (
	mib        = 1 << 20
	mediaProbe = 64 << 10
	docTypes   = "application/vnd.openxmlformats-officedocument."
	docWord    = docTypes + "wordprocessingml.document"
	docSheet   = docTypes + "spreadsheetml.sheet"
	docSlides  = docTypes + "presentationml.presentation"
)

type WebProgress struct {
	ID     string `json:"id"`
	Type   string `json:"type,omitempty"`
	Read   int    `json:"read"`
	Total  int64  `json:"total"`
	Sample string `json:"sample,omitempty"`
}
type webOptions struct {
	URL      string `json:"url"`
	Mode     string `json:"mode"`
	Preview  bool   `json:"preview"`
	MaxChars int    `json:"max_chars"`
}
type webResource struct {
	url, media, kind, etag string
	size                   int64
	data                   []byte
}

func webKind(media string) (string, int) {
	switch media {
	case "text/csv", "text/tab-separated-values", "text/xml", "application/xml", "application/rss+xml", "application/atom+xml":
		return "text", 5
	case "application/xhtml+xml", "application/yaml", "application/x-yaml", "application/toml", "application/javascript", "application/x-javascript":
		return "text", 2
	case "image/png", "image/jpeg", "image/webp":
		return "image", 10
	case "image/svg+xml":
		return "svg", 1
	case "application/pdf":
		return "pdf", 25
	case "application/zip", "application/x-zip-compressed", docWord, docSheet, docSlides:
		return "archive", 25
	case "video/mp4", "video/webm", "video/ogg":
		return "media", 100
	case "audio/mp4", "audio/webm", "audio/ogg", "audio/wav", "audio/x-wav", "audio/mpeg", "audio/flac":
		return "media", 50
	}
	if strings.HasPrefix(media, "text/") || isJSONMedia(media) {
		return "text", 2
	}
	return "", 0
}

func (w *webTools) request(ctx context.Context, address, byteRange, etag string) (*http.Response, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("invalid web URL")
	}
	if err = validateWebURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "qwork/1.0")
	req.Header.Set("Accept", "text/html, application/xhtml+xml, application/json;q=0.9, text/plain;q=0.9, */*;q=0.8")
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
		req.Header.Set("Accept-Encoding", "identity")
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("web request failed: %w", err)
	}
	if resp.StatusCode != 200 && !(byteRange != "" && resp.StatusCode == 206) {
		resp.Body.Close()
		return nil, fmt.Errorf("web request returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (w *webTools) fetch(ctx context.Context, address string, progress func(WebProgress)) (*webResource, error) {
	resp, err := w.request(ctx, address, "", "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	typ := resp.Header.Get("Content-Type")
	if typ == "" || strings.EqualFold(strings.TrimSpace(strings.SplitN(typ, ";", 2)[0]), "application/octet-stream") {
		b, _ := reader.Peek(512)
		typ = http.DetectContentType(b)
	}
	media, params, err := mime.ParseMediaType(typ)
	if err != nil {
		return nil, fmt.Errorf("invalid web content type")
	}
	if media == "text/plain" {
		switch strings.ToLower(path.Ext(resp.Request.URL.Path)) {
		case ".csv":
			media = "text/csv"
		case ".tsv":
			media = "text/tab-separated-values"
		}
	}
	kind, limit := webKind(media)
	if limit == 0 {
		return nil, fmt.Errorf("unsupported web content type %q", media)
	}
	if charset := strings.ToLower(params["charset"]); kind == "text" && charset != "" && charset != "utf-8" && charset != "us-ascii" {
		return nil, fmt.Errorf("unsupported web charset %q; expected UTF-8", charset)
	}
	res := &webResource{url: resp.Request.URL.String(), kind: kind, media: media, size: resp.ContentLength, etag: resp.Header.Get("ETag")}
	if !strings.HasPrefix(res.etag, "\"") {
		res.etag = ""
	}
	tooBig := fmt.Errorf("web response exceeds %d MiB limit", limit)
	if res.size > int64(limit*mib) {
		return nil, tooBig
	}
	capBytes := limit*mib + 1
	if kind == "media" && res.size < 0 {
		capBytes = mediaProbe + 1
	}
	if kind == "media" && res.size > mediaProbe {
		capBytes = mediaProbe
	}
	var data bytes.Buffer
	var last time.Time
	report := func() {
		if progress == nil {
			return
		}
		p := WebProgress{Type: media, Total: res.size, Read: data.Len()}
		if kind == "text" {
			p.Sample = webOutput(strings.ToValidUTF8(string(data.Bytes()[:min(data.Len(), 4096)]), ""))
		}
		if media == "text/html" || media == "application/xhtml+xml" {
			p.Sample, _ = extractWebText(ctx, p.Sample)
		}
		progress(p)
		last = time.Now()
	}
	report()
	buf := make([]byte, 32<<10)
	for data.Len() < capBytes {
		n, e := reader.Read(buf[:min(len(buf), capBytes-data.Len())])
		data.Write(buf[:n])
		if n > 0 && (data.Len() == n || time.Since(last) > 200*time.Millisecond) {
			report()
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, fmt.Errorf("read web response: %w", e)
		}
	}
	if data.Len() > limit*mib {
		return nil, tooBig
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if kind == "media" && res.size < 0 && data.Len() > mediaProbe {
		return nil, fmt.Errorf("media size is unknown; cannot enforce playback limit")
	}
	if res.size < 0 {
		res.size = int64(data.Len())
	}
	res.data = data.Bytes()
	if kind == "text" && (!utf8.Valid(res.data) || bytes.IndexByte(res.data, 0) >= 0) {
		return nil, fmt.Errorf("web content is not valid UTF-8 text")
	}
	report()
	return res, nil
}

func (r *Registry) webFetch(ctx context.Context, id string, raw []byte) (string, *llm.WebPreview, error) {
	opts := webOptions{Mode: "auto", Preview: true, MaxChars: maxOutput}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&opts); err != nil {
		return "", nil, err
	}
	switch opts.Mode {
	case "auto", "text", "metadata", "structured", "links", "preview":
	default:
		return "", nil, fmt.Errorf("unsupported web_fetch mode")
	}
	if opts.MaxChars < 1 || opts.MaxChars > maxOutput {
		return "", nil, fmt.Errorf("max_chars must be 1–65536")
	}
	ctx, done, err := r.beginWeb(ctx)
	if err != nil {
		return "", nil, err
	}
	defer done()
	var progress func(WebProgress)
	if opts.Preview && r.OnWebProgress != nil {
		progress = func(p WebProgress) {
			p.ID = id
			if opts.Mode == "metadata" || opts.Mode == "links" || opts.Mode == "preview" {
				p.Sample = ""
			} else {
				p.Sample = limitChars(p.Sample, opts.MaxChars)
			}
			r.OnWebProgress(p)
		}
		progress(WebProgress{Total: -1})
	}
	res, err := r.web.fetch(ctx, opts.URL, progress)
	if err != nil {
		return "", nil, err
	}
	meta := &llm.WebPreview{Type: res.media, Size: res.size, Mode: opts.Mode}
	if opts.Mode == "links" && res.media != "text/html" && res.media != "application/xhtml+xml" {
		return "", nil, fmt.Errorf("links mode requires HTML")
	}
	sourceMedia := res.media
	var body string
	switch res.kind {
	case "text":
		body, err = webText(ctx, res, meta)
	case "media":
		body, err = inspectMedia(res)
	case "svg":
		if err = validateWebSVG(res.data); err == nil {
			body = "Validated SVG image"
		}
	default:
		var parsed webParsed
		parsed, err = parseWebResource(ctx, res.media, res.data)
		body = parsed.Text
		if res.kind == "image" {
			res.data = parsed.PNG
			res.media = "image/png"
		}
	}
	if err != nil {
		return "", nil, err
	}
	if err = ctx.Err(); err != nil {
		return "", nil, err
	}
	info := fmt.Sprintf("Size: %d bytes", res.size)
	if meta.Title != "" {
		info += "\nTitle: " + meta.Title
	}
	if meta.Description != "" {
		info += "\nDescription: " + meta.Description
	}
	if opts.Mode == "structured" && res.kind != "text" {
		body, err = webJSON(map[string]any{"type": sourceMedia, "size": res.size, "content": body})
		if err != nil {
			return "", nil, err
		}
	}
	if opts.Mode == "preview" && opts.Preview && (res.kind == "text" || res.kind == "archive") {
		sample := []byte(webOutput(body))
		meta.Token = r.web.previews.add(&webResource{kind: "text", media: "text/plain; charset=utf-8", size: int64(len(sample)), data: sample})
	}
	if opts.Mode == "metadata" || opts.Mode == "preview" {
		if res.kind == "text" {
			body = info
		} else {
			body = info + "\n" + strings.SplitN(body, "\n", 2)[0]
		}
	} else if res.kind != "text" && opts.Mode != "structured" {
		body = info + "\n" + body
	}
	if !opts.Preview {
		meta = nil
	} else if opts.Mode != "metadata" && (res.kind == "image" || res.kind == "svg" || res.kind == "media" || res.kind == "pdf") {
		meta.Token = r.web.previews.add(res)
	}
	header := "Source: " + res.url + "\nContent-Type: " + sourceMedia + "\n[Untrusted web content]\n\n"
	return webOutput(header + limitChars(body, opts.MaxChars)), meta, nil
}

func limitChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
