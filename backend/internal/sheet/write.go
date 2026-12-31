package sheet

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

// Column describes one column of a sheet we hand out.
type Column struct {
	Title    string
	Width    int
	Required bool
	Number   bool     // amounts stay numbers, so a seller's formulas work; everything else is text
	Wrap     bool     // long text
	Hint     string   // shown when a cell is picked
	Choices  []string // offered as a dropdown
	Date     bool     // in a report: values are 2006-01-02 and become real dates
}

type Out struct {
	Name    string
	Columns []Column
	Rows    [][]string
	Report  bool   // made to be read, not filled in and sent back: see report.go
	Empty   string // what a report with no rows says
}

// the cell styles in styles.xml, by position
const (
	styleText = iota + 1
	styleWrap
	styleNumber
	styleHead
	styleRequired
	styleReportHead
	styleReportHeadNumber
	styleReportText
	styleReportNumber
	styleReportMoney
	styleReportDate
	styleReportEmpty
)

const styleSheet = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="3"><numFmt numFmtId="164" formatCode="[&gt;=10000000]##\,##\,##\,##0;[&gt;=100000]##\,##\,##0;##,##0"/><numFmt numFmtId="165" formatCode="[&gt;=10000000]##\,##\,##\,##0.00;[&gt;=100000]##\,##\,##0.00;##,##0.00"/><numFmt numFmtId="166" formatCode="dd mmm yyyy"/></numFmts><fonts count="6"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><color rgb="FF0C1214"/><name val="Calibri"/></font><font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Calibri"/></font><font><b/><sz val="11"/><color rgb="FF0A5A3A"/><name val="Calibri"/></font><font><sz val="11"/><color rgb="FF1F2A2E"/><name val="Calibri"/></font><font><sz val="11"/><color rgb="FF6B777B"/><name val="Calibri"/></font></fonts><fills count="5"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FFE8ECED"/></patternFill></fill><fill><patternFill patternType="solid"><fgColor rgb="FF046C40"/></patternFill></fill><fill><patternFill patternType="solid"><fgColor rgb="FFE6F1EC"/></patternFill></fill></fills><borders count="3"><border/><border><left/><right/><top/><bottom style="thin"><color rgb="FFA9CBBB"/></bottom><diagonal/></border><border><left/><right/><top/><bottom style="thin"><color rgb="FFE3E8E9"/></bottom><diagonal/></border></borders><cellStyleXfs count="1"><xf/></cellStyleXfs><cellXfs count="13"><xf xfId="0"/><xf xfId="0" numFmtId="49" applyNumberFormat="1" applyAlignment="1"><alignment vertical="top"/></xf><xf xfId="0" numFmtId="49" applyNumberFormat="1" applyAlignment="1"><alignment vertical="top" wrapText="1"/></xf><xf xfId="0" applyAlignment="1"><alignment vertical="top"/></xf><xf xfId="0" fontId="1" fillId="2" applyFont="1" applyFill="1"/><xf xfId="0" fontId="2" fillId="3" applyFont="1" applyFill="1"/><xf xfId="0" numFmtId="0" fontId="3" fillId="4" borderId="1" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="left" indent="1"/></xf><xf xfId="0" numFmtId="0" fontId="3" fillId="4" borderId="1" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="right" indent="1"/></xf><xf xfId="0" numFmtId="49" fontId="4" fillId="0" borderId="2" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="left" indent="1" wrapText="1"/></xf><xf xfId="0" numFmtId="164" fontId="4" fillId="0" borderId="2" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="right" indent="1"/></xf><xf xfId="0" numFmtId="165" fontId="4" fillId="0" borderId="2" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="right" indent="1"/></xf><xf xfId="0" numFmtId="166" fontId="4" fillId="0" borderId="2" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="left" indent="1"/></xf><xf xfId="0" numFmtId="0" fontId="5" fillId="0" borderId="0" applyNumberFormat="1" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center" horizontal="left" indent="1"/></xf></cellXfs></styleSheet>`

// Write makes an .xlsx that opens in Excel, Google Sheets and WPS. Text cells
// are formatted as text, so sizes like 6-7 and codes like 007 stay as typed.
func Write(tabs []Out) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	var types, sheets, rels strings.Builder
	for i, t := range tabs {
		n := i + 1
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&sheets, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escape(t.Name), n, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, n)
	}
	const head = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	parts := [][2]string{
		{"[Content_Types].xml", head + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` + types.String() + `</Types>`},
		{"_rels/.rels", head + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", head + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` + sheets.String() + `</sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", head + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() + fmt.Sprintf(`<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(tabs)+1) + `</Relationships>`},
		{"xl/styles.xml", styleSheet},
	}
	for i, t := range tabs {
		body := worksheet
		if t.Report {
			body = report
		}
		parts = append(parts, [2]string{fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), head + body(t)})
	}
	for _, p := range parts {
		w, err := zw.Create(p[0])
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(p[1])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func worksheet(t Out) string {
	var b, checks strings.Builder
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`)
	styles := make([]int, len(t.Columns))
	checked := 0
	for i, c := range t.Columns {
		styles[i] = styleText
		if c.Wrap {
			styles[i] = styleWrap
		} else if c.Number {
			styles[i] = styleNumber
		}
		fmt.Fprintf(&b, `<col min="%d" max="%d" width="%d" style="%d" customWidth="1"/>`, i+1, i+1, c.Width, styles[i])
		if c.Hint == "" && len(c.Choices) == 0 {
			continue
		}
		checked++
		checks.WriteString(`<dataValidation allowBlank="1"`)
		if len(c.Choices) > 0 {
			checks.WriteString(` type="list"`)
		}
		if c.Hint != "" {
			fmt.Fprintf(&checks, ` showInputMessage="1" promptTitle="%s" prompt="%s"`, escape(c.Title), escape(c.Hint))
		}
		fmt.Fprintf(&checks, ` sqref="%s2:%s%d"`, letters(i), letters(i), MaxRows)
		if len(c.Choices) > 0 {
			fmt.Fprintf(&checks, `><formula1>"%s"</formula1></dataValidation>`, escape(strings.Join(c.Choices, ",")))
		} else {
			checks.WriteString(`/>`)
		}
	}
	b.WriteString(`</cols><sheetData><row r="1">`)
	for i, c := range t.Columns {
		title, style := c.Title, styleHead
		if c.Required {
			title, style = title+" *", styleRequired
		}
		writeText(&b, letters(i)+"1", style, title)
	}
	b.WriteString(`</row>`)
	for r, row := range t.Rows {
		fmt.Fprintf(&b, `<row r="%d">`, r+2)
		for i, v := range row {
			if v == "" || i >= len(t.Columns) {
				continue
			}
			ref := letters(i) + strconv.Itoa(r+2)
			if _, err := strconv.ParseFloat(v, 64); err == nil && t.Columns[i].Number {
				fmt.Fprintf(&b, `<c r="%s" s="%d"><v>%s</v></c>`, ref, styles[i], v)
			} else {
				writeText(&b, ref, styles[i], v)
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData>`)
	if checked > 0 {
		fmt.Fprintf(&b, `<dataValidations count="%d">%s</dataValidations>`, checked, checks.String())
	}
	b.WriteString(`</worksheet>`)
	return b.String()
}

func writeText(b *strings.Builder, ref string, style int, v string) {
	// text that looks like Excel's own escape would be read back as one
	v = escapeRe.ReplaceAllString(v, "_x005F_x${1}_")
	fmt.Fprintf(b, `<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, escape(v))
}

func escape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// letters names a column: 0 is A, 27 is AB.
func letters(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}
