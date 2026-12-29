package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/previewenv"
	"github.com/ledongthuc/pdf"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type webParsed struct {
	Text  string
	PNG   []byte
	Error string
}

// The same executable handles untrusted binary parsers, including in tests.
// No paths, networking options, environment credentials or browser state are
// passed to the parser. The parent owns the deadline and discards failures.
func init() {
	if len(os.Args) != 3 || os.Args[1] != "--qwork-web-parser" || os.Getenv("QWORK_WEB_PARSER") != "1" {
		return
	}
	debug.SetMemoryLimit(192 * mib)
	debug.SetMaxStack(4 * mib)
	go func() {
		for range time.Tick(25 * time.Millisecond) {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if m.Alloc > 256*mib {
				os.Exit(2)
			}
		}
	}()
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 25*mib+1))
	if err != nil || len(data) > 25*mib {
		os.Exit(2)
	}
	result, err := parseBinary(os.Args[2], data)
	if err != nil {
		result = webParsed{Error: limitChars(err.Error(), 300)}
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func parseWebResource(ctx context.Context, media string, data []byte) (webParsed, error) {
	var result webParsed
	exe, err := os.Executable()
	if err != nil {
		return result, err
	}
	dir, err := os.MkdirTemp("", "qwork-web-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd, err := previewenv.Command(ctx, dir, exe, "--qwork-web-parser", media)
	if err != nil {
		return result, err
	}
	cmd.Env = append(cmd.Env, "QWORK_WEB_PARSER=1")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return result, err
	}
	if err = cmd.Start(); err != nil {
		return result, err
	}
	b, err := io.ReadAll(io.LimitReader(out, 24*mib))
	out.Close()
	if cmd.Wait() != nil || err != nil || json.Unmarshal(b, &result) != nil {
		return result, fmt.Errorf("invalid or overly complex web document")
	}
	if result.Error != "" {
		return result, fmt.Errorf("web document: %s", result.Error)
	}
	return result, nil
}

func parseBinary(media string, data []byte) (webParsed, error) {
	var result webParsed
	kind, _ := webKind(media)
	switch kind {
	case "image":
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || "image/"+format != media || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 16000000 {
			return result, fmt.Errorf("invalid image format or dimensions")
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return result, err
		}
		if side := max(cfg.Width, cfg.Height); side > 1600 {
			small := image.NewNRGBA(image.Rect(0, 0, max(1, cfg.Width*1600/side), max(1, cfg.Height*1600/side)))
			draw.ApproxBiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
			img = small
		}
		var b bytes.Buffer
		if err = png.Encode(&b, img); err != nil {
			return result, err
		}
		result.PNG = b.Bytes()
		result.Text = fmt.Sprintf("Image: %d × %d pixels", cfg.Width, cfg.Height)
	case "pdf":
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			return result, fmt.Errorf("unsupported web content type or invalid PDF signature")
		}
		doc, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return result, fmt.Errorf("unsupported web content type or invalid PDF")
		}
		pages := doc.NumPage()
		if pages < 1 || pages > 2000 {
			return result, fmt.Errorf("invalid PDF page count or page limit exceeded")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "PDF: %d pages\n", pages)
		for i := 1; i <= min(100, pages) && b.Len() <= maxOutput; i++ {
			text := pdfPageText(doc.Page(i))
			if strings.TrimSpace(text) != "" {
				fmt.Fprintf(&b, "\nPage %d\n%s\n", i, text)
			}
		}
		if b.Len() <= maxOutput && pages > 100 {
			b.WriteString("[First 100 pages only]")
		}
		result.Text = webOutput(b.String())
	case "archive":
		text, err := webArchive(media, data)
		if err != nil {
			return result, err
		}
		result.Text = text
	default:
		return result, fmt.Errorf("unsupported binary type")
	}
	return result, nil
}

func webArchive(media string, data []byte) (string, error) {
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) && !bytes.HasPrefix(data, []byte("PK\x05\x06")) {
		return "", fmt.Errorf("invalid ZIP signature")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 2048 {
		return "", fmt.Errorf("invalid ZIP or more than 2048 entries")
	}
	var b strings.Builder
	var total uint64
	files := map[string]*zip.File{}
	for _, f := range z.File {
		name := f.Name
		if !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\r\n") || f.Mode()&os.ModeSymlink != 0 || files[name] != nil || f.Flags&1 != 0 {
			return "", fmt.Errorf("unsafe or encrypted archive entry")
		}
		if f.UncompressedSize64 > 64*mib-total {
			return "", fmt.Errorf("archive expansion exceeds 64 MiB")
		}
		total += f.UncompressedSize64
		files[name] = f
	}
	if media != docWord && media != docSheet && media != docSlides {
		fmt.Fprintf(&b, "ZIP: %d entries, %d bytes unpacked\n", len(z.File), total)
		for _, f := range z.File {
			if b.Len() > maxOutput {
				break
			}
			fmt.Fprintf(&b, "%s\t%d bytes\n", f.Name, f.UncompressedSize64)
		}
		return webOutput(b.String()), nil
	}
	if files["[Content_Types].xml"] == nil {
		return "", fmt.Errorf("missing Office content types")
	}
	var parts []string
	switch media {
	case docWord:
		parts = []string{"word/document.xml"}
	case docSheet, docSlides:
		prefix := "xl/worksheets/sheet"
		if media == docSlides {
			prefix = "ppt/slides/slide"
		}
		for name := range files {
			if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".xml") {
				parts = append(parts, name)
			}
		}
		sort.Slice(parts, func(i, j int) bool {
			if len(parts[i]) != len(parts[j]) {
				return len(parts[i]) < len(parts[j])
			}
			return parts[i] < parts[j]
		})
	}
	if len(parts) == 0 || len(parts) > 256 {
		return "", fmt.Errorf("invalid Office package or part limit exceeded")
	}
	fmt.Fprintf(&b, "Office: %d content parts\n", len(parts))
	var shared []string
	if media == docSheet && files["xl/sharedStrings.xml"] != nil {
		parts = append([]string{"xl/sharedStrings.xml"}, parts...)
	}
	for _, name := range parts {
		f := files[name]
		if f == nil || f.UncompressedSize64 > 16*mib {
			return "", fmt.Errorf("missing or oversized Office XML")
		}
		reader, err := f.Open()
		if err != nil {
			return "", err
		}
		raw, err := io.ReadAll(io.LimitReader(reader, 16*mib+1))
		reader.Close()
		if err != nil || len(raw) > 16*mib {
			return "", fmt.Errorf("invalid compressed Office XML")
		}
		table := name == "xl/sharedStrings.xml"
		if !table {
			fmt.Fprintf(&b, "\n%s\n", name)
		}
		var value strings.Builder
		ref := false
		err = readWebXML(raw, func(token xml.Token, stack []string) {
			if len(stack) == 0 || b.Len() > maxOutput {
				return
			}
			key := stack[len(stack)-1]
			switch t := token.(type) {
			case xml.StartElement:
				if key == "c" {
					ref = false
					for _, a := range t.Attr {
						if a.Name.Local == "t" && a.Value == "s" {
							ref = true
						}
					}
				}
			case xml.CharData:
				if key == "t" || key == "v" {
					value.Write(t)
				}
			case xml.EndElement:
				if table {
					if key == "si" {
						shared = append(shared, value.String())
						value.Reset()
					}
				} else if key == "t" || key == "v" {
					v := value.String()
					if key == "v" && ref {
						if n, e := strconv.Atoi(v); e == nil && n >= 0 && n < len(shared) {
							v = shared[n]
						}
					}
					b.WriteString(v)
					value.Reset()
				} else if key == "p" || key == "row" || key == "br" {
					b.WriteByte('\n')
				} else if key == "c" || key == "tab" {
					b.WriteByte('\t')
				}
			}
		})
		if err != nil {
			return "", err
		}
		if b.Len() > maxOutput {
			break
		}
	}
	return webOutput(b.String()), nil
}

// PDF producers often place words by moving the text cursor instead of
// encoding spaces. Preserve drawing order and use gaps relative to font size
// to distinguish word spacing from kerning and line breaks.
func pdfPageText(page pdf.Page) (text string) {
	defer func() {
		if recover() != nil {
			text, _ = page.GetPlainText(nil)
		}
	}()
	var out strings.Builder
	var prev pdf.Text
	space := false
	for _, g := range page.Content().Text {
		if out.Len() > maxOutput {
			break
		}
		// Content emits a synthetic newline after every TJ array, even when the
		// next array continues on the same baseline.
		if g.S == "\n" || g.S == "" {
			continue
		}
		if strings.TrimSpace(g.S) == "" {
			space = true
			continue
		}
		if prev.S != "" {
			em := max(1, math.Abs(prev.FontSize), math.Abs(g.FontSize))
			gap := g.X - (prev.X + prev.W)
			switch {
			case math.Abs(g.Y-prev.Y) > 0.75*em || (gap < -em && math.Abs(g.Y-prev.Y) > 0.2*em):
				out.WriteByte('\n')
			case space || gap > 0.15*em:
				out.WriteByte(' ')
			}
		}
		space = false
		out.WriteString(g.S)
		prev = g
	}
	return out.String()
}
