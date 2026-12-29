package tools

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Only the server can mint a preview. No user-provided URL, path or request
// headers are forwarded by the handler. Entries have a fixed lifetime.
type webEntry struct {
	resource  *webResource
	expires   time.Time
	remaining int64
	requests  int
	seq       uint64
}
type webCache struct {
	mu      sync.Mutex
	entries map[string]*webEntry
	used    int
	seq     uint64
}

func (c *webCache) remove(key string) {
	if e := c.entries[key]; e != nil {
		c.used -= cap(e.resource.data)
		delete(c.entries, key)
	}
}

func (c *webCache) add(res *webResource) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*webEntry)
	}
	for len(c.entries) >= 48 || c.used+cap(res.data) > 128*mib {
		// Oldest is by insertion seq, not expires: equal Now() ticks
		// (coarse on Windows) would otherwise evict an arbitrary entry.
		var oldest string
		for k, e := range c.entries {
			if oldest == "" || e.seq < c.entries[oldest].seq {
				oldest = k
			}
		}
		c.remove(oldest)
	}
	key := rand.Text()
	const ttl = 20 * time.Minute
	c.seq++
	c.entries[key] = &webEntry{resource: res, expires: time.Now().Add(ttl), remaining: 4 * res.size, requests: 256, seq: c.seq}
	c.used += cap(res.data)
	time.AfterFunc(ttl, func() { c.mu.Lock(); defer c.mu.Unlock(); c.remove(key) })
	return key
}

func inspectMedia(r *webResource) (string, error) {
	b := r.data
	if len(b) < 12 {
		return "", fmt.Errorf("truncated media header")
	}
	good := false
	switch r.media {
	case "video/mp4", "audio/mp4":
		good = string(b[4:8]) == "ftyp" && !strings.Contains("avif avis heic mif1", string(b[8:12]))
	case "video/webm", "audio/webm":
		good = string(b[:4]) == "\x1a\x45\xdf\xa3" && bytes.Contains(b[:min(len(b), 4096)], []byte("webm"))
	case "video/ogg", "audio/ogg":
		good = string(b[:4]) == "OggS"
	case "audio/wav", "audio/x-wav":
		good = string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE"
	case "audio/flac":
		good = string(b[:4]) == "fLaC"
	case "audio/mpeg":
		good = string(b[:3]) == "ID3" || b[0] == 0xff && b[1]&0xe0 == 0xe0
	}
	if !good {
		return "", fmt.Errorf("media header does not match %s", r.media)
	}
	return fmt.Sprintf("Media: %s, inspected %d bytes", r.media, len(b)), nil
}

func (r *Registry) ServeWebPreview(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.WriteHeader(405)
		return
	}
	if site := req.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(req.URL.Path, "/api/web-preview/")
	cache := &r.web.previews
	cache.mu.Lock()
	entry := cache.entries[key]
	cache.mu.Unlock()
	if entry == nil || time.Now().After(entry.expires) {
		http.NotFound(w, req)
		return
	}
	res := entry.resource
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Type", res.media)
	if strings.Contains(req.Header.Get("Range"), ",") {
		w.WriteHeader(416)
		return
	}
	if res.kind != "media" || int64(len(res.data)) == res.size {
		if res.kind == "pdf" {
			h.Set("Content-Disposition", `attachment; filename="preview.pdf"`)
		}
		http.ServeContent(w, req, "preview", time.Time{}, bytes.NewReader(res.data))
		return
	}
	h.Set("Accept-Ranges", "bytes")
	if req.Method == "HEAD" {
		h.Set("Content-Length", strconv.FormatInt(res.size, 10))
		return
	}
	start, end, ok := mediaRange(req.Header.Get("Range"), res.size)
	if !ok {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", res.size))
		w.WriteHeader(416)
		return
	}
	cache.mu.Lock()
	cost := end - start + 1
	if entry.requests <= 0 || entry.remaining < cost {
		cache.mu.Unlock()
		w.WriteHeader(429)
		return
	}
	entry.requests--
	entry.remaining -= cost
	cache.mu.Unlock()
	ctx, done, err := r.beginWeb(req.Context())
	if err != nil {
		w.WriteHeader(503)
		return
	}
	defer done()
	resp, err := r.web.request(ctx, res.url, fmt.Sprintf("bytes=%d-%d", start, end), res.etag)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	defer resp.Body.Close()
	actual, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	span := fmt.Sprintf("bytes %d-%d/%d", start, end, res.size)
	if actual != res.media || resp.Request.URL.String() != res.url || resp.Header.Get("Content-Encoding") != "" || (res.etag != "" && resp.Header.Get("ETag") != res.etag) {
		w.WriteHeader(502)
		return
	}
	if resp.StatusCode == 200 {
		// Origins without ranges may serve the entire file on first play.
		if start != 0 || resp.ContentLength != res.size {
			w.WriteHeader(502)
			return
		}
		cache.mu.Lock()
		entry.remaining -= res.size - cost
		allowed := entry.remaining >= 0
		cache.mu.Unlock()
		if !allowed {
			w.WriteHeader(429)
			return
		}
		end = res.size - 1
	} else if resp.Header.Get("Content-Range") != span {
		w.WriteHeader(502)
		return
	}
	n := end - start + 1
	var stream io.Reader = resp.Body
	if start == 0 {
		prefix := make([]byte, min(n, int64(len(res.data))))
		if _, err := io.ReadFull(resp.Body, prefix); err != nil || !bytes.Equal(prefix, res.data[:len(prefix)]) {
			w.WriteHeader(502)
			return
		}
		stream = io.MultiReader(bytes.NewReader(prefix), resp.Body)
	}
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	if req.Header.Get("Range") != "" && resp.StatusCode == 206 {
		h.Set("Content-Range", span)
		w.WriteHeader(206)
	}
	io.CopyN(w, stream, n)
}

func mediaRange(header string, size int64) (int64, int64, bool) {
	if header == "" {
		return 0, size - 1, true
	}
	spec, ok := strings.CutPrefix(header, "bytes=")
	left, right, split := strings.Cut(spec, "-")
	if !ok || !split {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(left, 10, 64)
	end := size - 1
	if left == "" {
		suffix, e := strconv.ParseInt(right, 10, 64)
		if e != nil || suffix <= 0 {
			return 0, 0, false
		}
		start = max(0, size-suffix)
	} else {
		if err != nil || start < 0 || start >= size {
			return 0, 0, false
		}
		if right != "" {
			end, err = strconv.ParseInt(right, 10, 64)
			if err != nil || end < start {
				return 0, 0, false
			}
		}
	}
	return start, min(end, size-1, start+4*mib-1), true
}
