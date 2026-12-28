// Package docx writes a small, editable subset of WordprocessingML.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
)

var ErrMissingText = errors.New("requires text")

type Document struct {
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle"`
	Blocks   []Block `json:"blocks"`
}

type Block struct {
	Type  string     `json:"type"`
	Text  string     `json:"text"`
	Align string     `json:"align"`
	Rows  [][]string `json:"rows"`
}

const (
	wordNS       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	relNS        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	contentTypes = `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
 <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
 <Default Extension="xml" ContentType="application/xml"/>
 <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
 <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
 <Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>
</Types>`
	rels         = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	page         = `<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1134" w:right="1134" w:bottom="1134" w:left="1134" w:header="567" w:footer="567" w:gutter="0"/></w:sectPr>`
	contentWidth = 11906 - 2*1134 // A4, 2 cm margins in twentieths of a point.
)

func (d Document) Encode() ([]byte, error) {
	if len(d.Blocks) == 0 {
		return nil, fmt.Errorf("provide at least one document block")
	}
	var body, nums strings.Builder
	body.WriteString(`<w:document xmlns:w="` + wordNS + `"><w:body>`)
	nums.WriteString(numbering)
	if d.Title != "" {
		paragraph(&body, "Title", d.Title, "", 0)
	}
	if d.Subtitle != "" {
		paragraph(&body, "Subtitle", d.Subtitle, "", 0)
	}
	listID := 1
	for i, b := range d.Blocks {
		switch b.Align {
		case "", "left", "right", "center":
		case "justify":
			b.Align = "both"
		default:
			return nil, fmt.Errorf("block %d: unsupported alignment %q", i+1, b.Align)
		}
		if b.Type != "table" && b.Rows != nil {
			return nil, fmt.Errorf("block %d: rows require a table", i+1)
		}
		switch b.Type {
		case "table":
			if b.Text != "" {
				return nil, fmt.Errorf("block %d: put table content in rows", i+1)
			}
			if err := table(&body, b); err != nil {
				return nil, fmt.Errorf("block %d: %w", i+1, err)
			}
		case "page_break":
			if b.Text != "" {
				return nil, fmt.Errorf("block %d: page_break cannot contain text", i+1)
			}
			body.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
		case "heading", "subheading", "paragraph", "bullet", "number":
			if strings.TrimSpace(b.Text) == "" {
				return nil, fmt.Errorf("block %d: %s %w", i+1, b.Type, ErrMissingText)
			}
			style, id := "Normal", 0
			switch b.Type {
			case "heading":
				style = "Heading1"
			case "subheading":
				style = "Heading2"
			case "bullet":
				id = 1
			case "number":
				if i == 0 || d.Blocks[i-1].Type != "number" {
					listID++
					fmt.Fprintf(&nums, `<w:num w:numId="%d"><w:abstractNumId w:val="1"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride></w:num>`, listID)
				}
				id = listID
			}
			paragraph(&body, style, b.Text, b.Align, id)
		default:
			return nil, fmt.Errorf("block %d: unsupported type %q", i+1, b.Type)
		}
	}
	body.WriteString(page + `</w:body></w:document>`)
	nums.WriteString(`</w:numbering>`)
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, part := range []struct{ name, data string }{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rels + `<Relationship Id="rId1" Type="` + relNS + `/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/_rels/document.xml.rels", rels + `<Relationship Id="rId1" Type="` + relNS + `/styles" Target="styles.xml"/><Relationship Id="rId2" Type="` + relNS + `/numbering" Target="numbering.xml"/></Relationships>`},
		{"word/styles.xml", styles()},
		{"word/numbering.xml", nums.String()},
		{"word/document.xml", body.String()},
	} {
		w, err := z.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(xml.Header + part.data)); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Only text is supplied by callers. Attribute values are fixed or validated.
func paragraph(w *strings.Builder, style, text, align string, id int) {
	w.WriteString(`<w:p><w:pPr><w:pStyle w:val="` + style + `"/>`)
	if id != 0 {
		fmt.Fprintf(w, `<w:numPr><w:ilvl w:val="0"/><w:numId w:val="%d"/></w:numPr>`, id)
	}
	if align != "" {
		w.WriteString(`<w:jc w:val="` + align + `"/>`)
	}
	w.WriteString(`</w:pPr>`)
	for len(text) > 0 {
		before, rest, ok := strings.Cut(text, "**")
		bold, after, closed := strings.Cut(rest, "**")
		if !ok || !closed {
			run(w, text, false)
			break
		}
		if before != "" {
			run(w, before, false)
		}
		run(w, bold, true)
		text = after
	}
	w.WriteString(`</w:p>`)
}

func run(w *strings.Builder, text string, bold bool) {
	w.WriteString(`<w:r>`)
	if bold {
		w.WriteString(`<w:rPr><w:b/></w:rPr>`)
	}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if i > 0 {
			w.WriteString(`<w:br/>`)
		}
		w.WriteString(`<w:t xml:space="preserve">`)
		xml.EscapeText(w, []byte(line))
		w.WriteString(`</w:t>`)
	}
	w.WriteString(`</w:r>`)
}

func table(w *strings.Builder, b Block) error {
	if len(b.Rows) == 0 || len(b.Rows[0]) == 0 || len(b.Rows[0]) > 63 {
		return fmt.Errorf("provide a table header with 1 to 63 cells")
	}
	cols := len(b.Rows[0])
	width := contentWidth / cols
	fmt.Fprintf(w, `<w:tbl><w:tblPr><w:tblW w:w="%d" w:type="dxa"/>
 <w:tblCellMar><w:top w:w="90" w:type="dxa"/><w:left w:w="120" w:type="dxa"/><w:bottom w:w="90" w:type="dxa"/><w:right w:w="120" w:type="dxa"/></w:tblCellMar></w:tblPr><w:tblGrid>`, contentWidth)
	for range cols {
		fmt.Fprintf(w, `<w:gridCol w:w="%d"/>`, width)
	}
	w.WriteString(`</w:tblGrid>`)
	for i, row := range b.Rows {
		if len(row) != cols {
			return fmt.Errorf("row %d has %d cells, expected %d", i+1, len(row), cols)
		}
		w.WriteString(`<w:tr><w:trPr><w:cantSplit/>`)
		style, fill := "Cell", "F0F5FA"
		if i == 0 {
			style, fill = "HeaderCell", "174663"
			w.WriteString(`<w:tblHeader/>`)
		} else if i%2 == 0 {
			fill = "FAFCFE"
		}
		w.WriteString(`</w:trPr>`)
		for _, cell := range row {
			fmt.Fprintf(w, `<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/><w:shd w:val="clear" w:fill="%s"/></w:tcPr>`, width, fill)
			paragraph(w, style, cell, b.Align, 0)
			w.WriteString(`</w:tc>`)
		}
		w.WriteString(`</w:tr>`)
	}
	w.WriteString(`</w:tbl>`)
	return nil
}
