package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
)

const mainPart = "word/document.xml"
const maxXML = 32 << 20

// Keep the original XML byte ranges. Re-encoding a Word document with encoding/xml
// would drop namespace prefixes used by extensions such as mc:Ignorable.
type piece struct {
	start, end, offset int
	text               string
	prefix             string
	preserve           bool
}
type bodyParagraph struct {
	pieces       []piece
	text         string
	locked, cell bool
	insert       int
	prefix       string
	emptyTag     bool
}

type Template struct {
	archive    *zip.Reader
	source     []byte
	paragraphs []bodyParagraph
}

func Open(data []byte) (*Template, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid or encrypted DOCX: %w", err)
	}
	// Bound raw part copying even if a damaged central directory references
	// the same byte range repeatedly.
	remaining := uint64(len(data))
	t := &Template{archive: z}
	for _, f := range z.File {
		if f.CompressedSize64 > remaining {
			return nil, fmt.Errorf("invalid DOCX part sizes")
		}
		remaining -= f.CompressedSize64
		if f.Name != mainPart {
			continue
		}
		if t.source != nil || f.UncompressedSize64 > maxXML {
			return nil, fmt.Errorf("duplicate or oversized %s", mainPart)
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		t.source, err = io.ReadAll(io.LimitReader(r, maxXML+1))
		r.Close()
		if err != nil {
			return nil, err
		}
	}
	if t.source == nil || len(t.source) > maxXML {
		return nil, fmt.Errorf("missing or oversized %s", mainPart)
	}
	if err := t.index(); err != nil {
		return nil, err
	}
	return t, nil
}

func prefix(tag []byte) string {
	if i := bytes.IndexAny(tag, " :/>\t\r\n"); i > 0 && tag[i] == ':' {
		return string(tag[1 : i+1])
	}
	return ""
}

func (t *Template) index() error {
	dec := xml.NewDecoder(bytes.NewReader(t.source))
	var p *bodyParagraph
	var text strings.Builder
	var cells, fields, nested, props int
	var controls []bool
	root := false
	for {
		start := int(dec.InputOffset())
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		end := int(dec.InputOffset())
		switch e := token.(type) {
		case xml.StartElement:
			if !root {
				if e.Name.Space != wordNS || e.Name.Local != "document" {
					return fmt.Errorf("unsupported Word document")
				}
				root = true
			}
			if e.Name.Space != wordNS {
				continue
			}
			switch e.Name.Local {
			case "pPr":
				props++
			case "tc":
				cells++
			case "sdt":
				controls = append(controls, len(controls) > 0 && controls[len(controls)-1])
			case "lock", "dataBinding", "showingPlcHdr", "docPartObj":
				if len(controls) > 0 {
					controls[len(controls)-1] = true
				}
				if p != nil {
					p.locked = true
				}
			case "fldChar":
				for _, a := range e.Attr {
					if a.Name.Local == "fldCharType" {
						if a.Value == "begin" {
							fields++
						}
						if a.Value == "end" && fields > 0 {
							fields--
						}
					}
				}
				if p != nil {
					p.locked = true
				}
			case "p":
				if p != nil {
					nested++
					p.locked = true
					continue
				}
				p = &bodyParagraph{cell: cells > 0, locked: fields > 0 || len(controls) > 0 && controls[len(controls)-1],
					prefix: prefix(t.source[start:end]), emptyTag: t.source[end-2] == '/'}
				text.Reset()
			case "fldSimple", "instrText", "drawing", "pict", "del", "ins", "object", "footnoteReference", "endnoteReference":
				if p != nil {
					p.locked = true
				}
			case "tab", "br", "cr":
				if p != nil && nested == 0 && props == 0 {
					text.WriteByte('\t')
					for _, a := range e.Attr {
						if a.Name.Local == "type" && (a.Value == "page" || a.Value == "column") {
							p.locked = true
						}
					}
				}
			case "t":
				if p == nil || nested != 0 {
					continue
				}
				var value string
				if err := dec.DecodeElement(&value, &e); err != nil {
					return err
				}
				if value == "" {
					continue
				}
				part := piece{start: end, end: int(dec.InputOffset()), offset: text.Len(), text: value, prefix: prefix(t.source[start:end])}
				for _, a := range e.Attr {
					if a.Name.Local == "space" {
						part.preserve = true
					}
				}
				p.pieces = append(p.pieces, part)
				text.WriteString(value)
			}
		case xml.EndElement:
			if e.Name.Space != wordNS {
				continue
			}
			switch e.Name.Local {
			case "pPr":
				props--
			case "tc":
				cells--
			case "sdt":
				controls = controls[:len(controls)-1]
			case "p":
				if nested > 0 {
					nested--
					continue
				}
				p.text = text.String()
				p.insert = start
				if p.emptyTag {
					p.insert -= 2
				}
				t.paragraphs = append(t.paragraphs, *p)
				p = nil
			}
		}
	}
	if len(t.paragraphs) == 0 {
		return fmt.Errorf("DOCX contains no body paragraphs")
	}
	return nil
}

// Lines use stable one-based paragraph numbers, including empty table cells.
func (t *Template) Lines() string {
	var out strings.Builder
	clean := strings.NewReplacer("\r", " ", "\n", " ")
	for i, p := range t.paragraphs {
		if i > 0 {
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "[%d]", i+1)
		if p.cell {
			out.WriteString("[cell]")
		}
		if p.locked {
			out.WriteString("[read-only]")
		}
		out.WriteByte(' ')
		out.WriteString(clean.Replace(p.text))
	}
	return out.String()
}

type Edit struct {
	Paragraph int     `json:"paragraph"`
	Old       *string `json:"old_text"`
	New       *string `json:"new_text"`
}

type patch struct {
	start, end  int
	replacement string
}

// Insert only escaped character data. Explicit breaks stay in the same run.
func runText(value, pre string) string {
	var buf strings.Builder
	for i, line := range strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n") {
		if i != 0 {
			fmt.Fprintf(&buf, `</%st><%sbr/><%st xml:space="preserve">`, pre, pre, pre)
		}
		xml.EscapeText(&buf, []byte(line))
	}
	return buf.String()
}

func (t *Template) changes(e Edit, runs map[*piece][]patch) ([]patch, error) {
	if e.Old == nil || e.New == nil || e.Paragraph < 0 || e.Paragraph > len(t.paragraphs) {
		return nil, fmt.Errorf("provide old_text, new_text and a valid optional paragraph number")
	}
	old, value := *e.Old, *e.New
	if old == "" && e.Paragraph == 0 {
		return nil, fmt.Errorf("an empty cell or paragraph needs a paragraph number")
	}
	var match *bodyParagraph
	var at int
	for i := range t.paragraphs {
		p := &t.paragraphs[i]
		if e.Paragraph != 0 && i+1 != e.Paragraph {
			continue
		}
		if old == "" && p.text != "" {
			continue
		}
		pos := strings.Index(p.text, old)
		if pos < 0 {
			continue
		}
		if p.locked {
			if e.Paragraph != 0 {
				return nil, fmt.Errorf("paragraph %d contains a field or unsupported content and is read-only", i+1)
			}
			continue
		}
		if match != nil || old != "" && strings.Contains(p.text[pos+1:], old) {
			return nil, fmt.Errorf("ambiguous old_text: specify paragraph or include more text")
		}
		match, at = p, pos
	}
	if match == nil {
		return nil, fmt.Errorf("no editable match: read the DOCX and copy the exact text")
	}
	if old == "" {
		pre := match.prefix
		insert := fmt.Sprintf(`<%sr><%st xml:space="preserve">%s</%st></%sr>`, pre, pre, runText(value, pre), pre, pre)
		pos := match.insert
		if match.emptyTag {
			return []patch{{pos, pos + 2, ">" + insert + "</" + pre + "p>"}}, nil
		}
		return []patch{{pos, pos, insert}}, nil
	}
	if strings.ContainsAny(old, "\t\r\n") {
		return nil, fmt.Errorf("target each side of a tab or line break separately")
	}
	for i := range match.pieces {
		part := &match.pieces[i]
		pos := part.offset
		if pos+len(part.text) > at && pos < at+len(old) {
			runs[part] = append(runs[part], patch{max(0, at-pos), min(len(part.text), at+len(old)-pos), value})
			// A replacement spanning several runs inherits the first run's style.
			value = ""
		}
	}
	return nil, nil
}

func splice(data []byte, changes []patch) ([]byte, error) {
	sort.Slice(changes, func(i, j int) bool { return changes[i].start < changes[j].start })
	var buf bytes.Buffer
	pos := 0
	for i, c := range changes {
		if c.start < pos || i > 0 && changes[i-1].start == c.start {
			return nil, fmt.Errorf("overlapping edits")
		}
		buf.Write(data[pos:c.start])
		buf.WriteString(c.replacement)
		pos = c.end
	}
	buf.Write(data[pos:])
	return buf.Bytes(), nil
}

// Apply validates a whole batch against one snapshot before creating any output.
func (t *Template) Apply(edits []Edit) ([]byte, error) {
	if len(edits) == 0 || len(edits) > 256 {
		return nil, fmt.Errorf("provide 1 to 256 edits")
	}
	var changes []patch
	runs := map[*piece][]patch{}
	for i, e := range edits {
		parts, err := t.changes(e, runs)
		if err != nil {
			return nil, fmt.Errorf("edit %d: %w", i+1, err)
		}
		changes = append(changes, parts...)
	}
	for part, edits := range runs {
		content, err := splice([]byte(part.text), edits)
		if err != nil {
			return nil, err
		}
		txt := string(content)
		start := part.start
		end := bytes.LastIndexByte(t.source[start:part.end], '<')
		if end < 0 {
			return nil, fmt.Errorf("unsupported text markup")
		}
		end += start
		replacement := runText(txt, part.prefix)
		if !part.preserve && (strings.TrimSpace(txt) != txt || strings.Contains(txt, "\n")) {
			replacement = ` xml:space="preserve">` + replacement
			start--
		}
		changes = append(changes, patch{start, end, replacement})
	}
	body, err := splice(t.source, changes)
	if err != nil {
		return nil, err
	}
	if len(body) > maxXML {
		return nil, fmt.Errorf("edited document exceeds size limit")
	}
	if err := xml.Unmarshal(body, new(struct{})); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range t.archive.File {
		if f.Name != mainPart {
			if err := z.Copy(f); err != nil {
				return nil, err
			}
			continue
		}
		w, err := z.Create(mainPart)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(body); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
