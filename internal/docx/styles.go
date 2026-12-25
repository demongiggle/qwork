package docx

import (
	"fmt"
	"strings"
)

const numbering = `<w:numbering xmlns:w="` + wordNS + `">
 <w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0">
 <w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="•"/><w:lvlJc w:val="left"/>
 <w:pPr><w:ind w:left="420" w:hanging="300"/></w:pPr></w:lvl></w:abstractNum>
 <w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0">
 <w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/><w:lvlJc w:val="left"/>
 <w:pPr><w:ind w:left="420" w:hanging="300"/></w:pPr></w:lvl></w:abstractNum>
 <w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>`

func styles() string {
	var w strings.Builder
	w.WriteString(`<w:styles xmlns:w="` + wordNS + `">
 <w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/>
 <w:pPr><w:spacing w:after="120" w:line="312" w:lineRule="auto"/></w:pPr>
 <w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Microsoft JhengHei"/><w:color w:val="25374B"/><w:sz w:val="22"/></w:rPr></w:style>`)
	for _, s := range []struct {
		id, name, color     string
		size, before, after int
		bold, keep          bool
		outline             string
	}{
		{"Title", "Title", "12334F", 48, 0, 100, true, true, ""},
		{"Subtitle", "Subtitle", "506781", 24, 0, 200, false, true, ""},
		{"Heading1", "heading 1", "006F75", 32, 260, 100, true, true, "0"},
		{"Heading2", "heading 2", "174663", 26, 200, 80, true, true, "1"},
		{"HeaderCell", "Header Cell", "FFFFFF", 21, 0, 0, true, false, ""},
		{"Cell", "Cell", "25374B", 21, 0, 0, false, false, ""},
	} {
		fmt.Fprintf(&w, `<w:style w:type="paragraph" w:styleId="%s"><w:name w:val="%s"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr>`, s.id, s.name)
		if s.keep {
			w.WriteString(`<w:keepNext/>`)
		}
		fmt.Fprintf(&w, `<w:spacing w:before="%d" w:after="%d"/>`, s.before, s.after)
		if s.outline != "" {
			w.WriteString(`<w:outlineLvl w:val="` + s.outline + `"/>`)
		}
		w.WriteString(`</w:pPr><w:rPr>`)
		if s.bold {
			w.WriteString(`<w:b/>`)
		}
		fmt.Fprintf(&w, `<w:color w:val="%s"/><w:sz w:val="%d"/></w:rPr></w:style>`, s.color, s.size)
	}
	w.WriteString(`</w:styles>`)
	return w.String()
}
