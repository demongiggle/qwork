package tools

import (
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/DemonGiggle/qwork/internal/llm"
)

const maxImageSize = 20 * 1024 * 1024

// viewImage loads a supported image from workspace/, tmp/, or tools/ and returns the
// binary for the next provider turn. The model sees the image through a
// follow-up user message added by the agent loop.
func (r *Registry) viewImage(p string) (string, []llm.Image, error) {
	root, name, err := r.openPath(p)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	img, err := readImage(file, p)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("Loaded image %q (%s, %d bytes).", p, img.MediaType, len(img.Data)), []llm.Image{img}, nil
}

func readImage(file *os.File, p string) (llm.Image, error) {
	info, err := file.Stat()
	if err != nil {
		return llm.Image{}, err
	}
	if !info.Mode().IsRegular() {
		return llm.Image{}, fmt.Errorf("image path %q is not a regular file", p)
	}
	if info.Size() > maxImageSize {
		return llm.Image{}, fmt.Errorf("image %q is larger than the %d MiB limit", p, maxImageSize/(1024*1024))
	}
	data, err := io.ReadAll(io.LimitReader(file, maxImageSize+1))
	if err != nil {
		return llm.Image{}, err
	}
	if len(data) > maxImageSize {
		return llm.Image{}, fmt.Errorf("image %q is larger than the %d MiB limit", p, maxImageSize/(1024*1024))
	}
	mediaType := http.DetectContentType(data)
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return llm.Image{}, fmt.Errorf("unsupported image type %q; use PNG, JPEG, WEBP, or GIF", mediaType)
	}
	return llm.Image{MediaType: mediaType, Data: data}, nil
}
