package tools

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestViewImageLoadsSupportedImage(t *testing.T) {
	r, _ := newTestRegistry(t)
	data := testPNG(t)
	if err := os.WriteFile(filepath.Join(r.workspace.path, "pixel.png"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := r.ExecuteDetailed(context.Background(), call("view_image", map[string]any{"path": "pixel.png"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("view_image failed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Loaded image") || !strings.Contains(res.Content, "image/png") {
		t.Fatalf("content = %q", res.Content)
	}
	if len(res.Images) != 1 || res.Images[0].MediaType != "image/png" || !bytes.Equal(res.Images[0].Data, data) {
		t.Fatalf("images = %+v", res.Images)
	}
}

func TestViewImageScratchPath(t *testing.T) {
	r, _ := newTestRegistry(t)
	data := testPNG(t)
	if err := os.WriteFile(filepath.Join(r.tmp.path, "pixel.png"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := r.ExecuteDetailed(context.Background(), call("view_image", map[string]any{"path": "../tmp/pixel.png"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || len(res.Images) != 1 {
		t.Fatalf("view_image = %+v, %v", res, err)
	}
}

func TestViewImageRejectsNonImage(t *testing.T) {
	r, _ := newTestRegistry(t)
	if _, err := r.write("notes.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	res, err := r.ExecuteDetailed(context.Background(), call("view_image", map[string]any{"path": "notes.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "unsupported image type") {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Images) != 0 {
		t.Fatalf("images = %+v", res.Images)
	}
}

func TestViewImageRejectsEscape(t *testing.T) {
	r, _ := newTestRegistry(t)
	if _, err := r.write("pixel.png", string(testPNG(t))); err != nil {
		t.Fatal(err)
	}
	res, err := r.ExecuteDetailed(context.Background(), call("view_image", map[string]any{"path": "../outside.png"}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("escape accepted: %+v", res)
	}
}
