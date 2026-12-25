package docx

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func openTestTemplate(t *testing.T, body string) *Template {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, content := range map[string]string{
		mainPart:              `<w:document xmlns:w="` + wordNS + `" xmlns:custom="urn:custom" custom:flag="yes"><w:body>` + body + `</w:body></w:document>`,
		"word/header1.xml":    "header data",
		"word/media/demo.png": "binary data",
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	doc, err := Open(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func replace(n int, old, value string) Edit { return Edit{Paragraph: n, Old: &old, New: &value} }

func TestEditKeepsUntouchedPartsAndRuns(t *testing.T) {
	const body = `<w:p><w:r><w:rPr><w:b/></w:rPr><w:t>前 [Na</w:t></w:r><w:r><w:t>me] 後</w:t></w:r></w:p>
 <w:p><w:r><w:t>ABC &amp; DEF</w:t></w:r></w:p>
 <w:tbl><w:tr><w:tc><w:p/></w:tc><w:tc><w:p><w:pPr/></w:p></w:tc></w:tr></w:tbl>
 <w:p><w:r><w:t>One</w:t><w:br/><w:t>Two</w:t></w:r></w:p>`
	doc := openTestTemplate(t, body)
	result, err := doc.Apply([]Edit{
		replace(0, "[Name]", "甲 & <乙>"), replace(2, "DEF", "right"), replace(2, "ABC", "left"),
		replace(3, "", "內文"), replace(4, "", "Line 1\nLine 2"), replace(5, "Two", "Both"),
	})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := Open(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[1] 前 甲 & <乙> 後", "[2] left & right", "[3][cell] 內文", "[4][cell] Line 1\tLine 2", "[5] One\tBoth"} {
		if !strings.Contains(edited.Lines(), want) {
			t.Errorf("missing %q in %q", want, edited.Lines())
		}
	}
	for _, want := range []string{`custom:flag="yes"`, `<w:rPr><w:b/></w:rPr>`, `甲 &amp; &lt;乙&gt;`, `xml:space="preserve"> 後`, `<w:pPr/>`} {
		if !bytes.Contains(edited.source, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	for name, want := range map[string]string{"word/header1.xml": "header data", "word/media/demo.png": "binary data"} {
		f, err := edited.archive.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(data) != want {
			t.Fatalf("%s was changed", name)
		}
	}
}

func TestEditRejectsFieldsAmbiguityAndOverlap(t *testing.T) {
	doc := openTestTemplate(t, `<w:p><w:r><w:t>Text</w:t></w:r></w:p><w:p><w:r><w:t>Text</w:t></w:r></w:p>
 <w:p><w:r><w:fldChar w:fldCharType="begin"/><w:instrText> TOC </w:instrText></w:r></w:p>
 <w:p><w:r><w:t>Contents</w:t></w:r></w:p>
 <w:p><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>
 <w:sdt><w:sdtPr><w:dataBinding/></w:sdtPr><w:sdtContent><w:p><w:r><w:t>Bound</w:t></w:r></w:p></w:sdtContent></w:sdt>`)
	for _, batch := range [][]Edit{
		{replace(0, "Text", "x")}, {replace(0, "", "x")}, {replace(4, "Contents", "x")}, {replace(6, "Bound", "x")},
		{replace(1, "Text", "first"), replace(1, "ex", "second")}, {replace(8, "abc", "x")},
	} {
		if data, err := doc.Apply(batch); err == nil || data != nil {
			t.Error("should reject invalid edit")
		}
	}
}
