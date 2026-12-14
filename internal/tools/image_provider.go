package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
)

var imageClient = &http.Client{
	Timeout:       5 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (g *imageGenerator) request(ctx context.Context, prompt, ratio string, refs []llm.Image) ([]byte, error) {
	var req *http.Request
	var err error
	switch g.provider {
	case "openai":
		req, err = g.openAIRequest(ctx, prompt, ratio, refs)
	case "gemini":
		req, err = g.geminiRequest(ctx, prompt, ratio, refs)
	default:
		return nil, fmt.Errorf("unsupported image provider")
	}
	if err != nil {
		return nil, fmt.Errorf("cannot prepare image request")
	}
	resp, err := imageClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("image submission status unknown; do not retry")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("image provider returned HTTP %d; do not retry", resp.StatusCode)
	}
	// Decode only image bytes. Never include upstream bodies or headers in errors.
	dec := json.NewDecoder(io.LimitReader(resp.Body, 32<<20))
	if g.provider == "openai" {
		var out struct {
			Data []struct {
				Image []byte `json:"b64_json"`
			}
		}
		if dec.Decode(&out) == nil && len(out.Data) == 1 {
			return out.Data[0].Image, nil
		}
	} else {
		var out struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						InlineData struct{ Data []byte }
						Thought    bool
					}
				}
			}
		}
		if dec.Decode(&out) == nil && len(out.Candidates) > 0 {
			for _, part := range out.Candidates[0].Content.Parts {
				if !part.Thought && len(part.InlineData.Data) > 0 {
					return part.InlineData.Data, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("no usable image returned; do not retry")
}

func (g *imageGenerator) openAIRequest(ctx context.Context, prompt, ratio string, refs []llm.Image) (*http.Request, error) {
	endpoint := "https://api.openai.com/v1/images/"
	fields := map[string]any{"model": g.model, "prompt": prompt, "n": 1}
	if ratio != "" {
		fields["size"] = map[string]string{"1:1": "1024x1024", "3:2": "1536x1024", "2:3": "1024x1536"}[ratio]
	}
	var buf bytes.Buffer
	contentType := "application/json"
	if len(refs) == 0 {
		endpoint += "generations"
		if err := json.NewEncoder(&buf).Encode(fields); err != nil {
			return nil, err
		}
	} else {
		endpoint += "edits"
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			if err := w.WriteField(k, fmt.Sprint(v)); err != nil {
				return nil, err
			}
		}
		field := "image"
		if len(refs) > 1 {
			field = "image[]"
		}
		for i, ref := range refs {
			ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"}[ref.MediaType]
			header := textproto.MIMEHeader{}
			header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="reference-%d.%s"`, field, i+1, ext))
			header.Set("Content-Type", ref.MediaType)
			part, err := w.CreatePart(header)
			if err != nil {
				return nil, err
			}
			if _, err = part.Write(ref.Data); err != nil {
				return nil, err
			}
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		contentType = w.FormDataContentType()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+g.key)
	return req, nil
}

func (g *imageGenerator) geminiRequest(ctx context.Context, prompt, ratio string, refs []llm.Image) (*http.Request, error) {
	parts := []map[string]any{{"text": prompt}}
	for _, ref := range refs {
		parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": ref.MediaType, "data": ref.Data}})
	}
	options := map[string]any{"responseModalities": []string{"IMAGE"}, "candidateCount": 1}
	if ratio != "" {
		options["imageConfig"] = map[string]string{"aspectRatio": ratio}
	}
	data, err := json.Marshal(map[string]any{"contents": []map[string]any{{"parts": parts}}, "generationConfig": options})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://generativelanguage.googleapis.com/v1beta/models/"+url.PathEscape(g.model)+":generateContent", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.key)
	return req, nil
}
