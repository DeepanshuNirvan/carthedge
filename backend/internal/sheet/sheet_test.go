package sheet

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

// book is an .xlsx with one tab, written the way Excel does.
func book(t testing.TB, sheetXML string, extra map[string]string) []byte {
	t.Helper()
	parts := map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="My list" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` + sheetXML + `</worksheet>`,
	}
	for k, v := range extra {
		parts[k] = v
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range parts {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func show(rows []Row) string {
	var out []string
	for _, r := range rows {
		cells := []string{}
		for _, c := range r.Cells {
			s := c.Text
			if c.Flaw != "" {
				s += "!" + c.Flaw
			}
			if c.Joined {
				s += "&"
			}
			cells = append(cells, s)
		}
		out = append(out, fmt.Sprintf("%d:%s", r.N, strings.Join(cells, "|")))
	}
	return strings.Join(out, "\n")
}

func mustRead(t *testing.T, data []byte) string {
	t.Helper()
	tabs, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	return show(tabs[0].Rows)
}

func TestReadExcel(t *testing.T) {
	styles := `<styleSheet><numFmts><numFmt numFmtId="164" formatCode="dd/mm/yy"/><numFmt numFmtId="165" formatCode="00000"/><numFmt numFmtId="166" formatCode="[$₹-4009] #,##0.00"/><numFmt numFmtId="167" formatCode="&quot;days&quot; 0"/></numFmts>
		<cellXfs><xf numFmtId="0"/><xf numFmtId="16"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="166"/><xf numFmtId="167"/></cellXfs></styleSheet>`
	shared := `<sst><si><t>Kurti</t></si><si><r><t>Rose </t></r><r><t>Pink</t></r><rPh><t>ignored</t></rPh></si><si><t>a_x000D_b</t></si></sst>`
	cells := `<sheetData>
		<row r="2"><c r="A2" t="s"><v>0</v></c><c r="C2" t="s"><v>1</v></c><c r="D2" t="inlineStr"><is><t>in line</t></is></c></row>
		<row r="4"><c r="A4"><v>1499</v></c><c r="B4"><v>499.98999999999995</v></c><c r="C4" s="1"><v>45084</v></c><c r="D4" s="2"><v>45084</v></c><c r="E4" s="3"><v>7</v></c><c r="F4" s="4"><v>1499.5</v></c><c r="G4" s="5"><v>3</v></c></row>
		<row><c><f>A1+1</f><v>12</v></c><c><f>A1+1</f></c><c t="e"><v>#REF!</v></c><c t="b"><v>1</v></c><c t="str"><f>x</f><v>made</v></c><c><v>8.901234567890123e+17</v></c><c t="s"><v>99</v></c></row>
		<row r="9"><c r="A9" t="s"><v>2</v></c></row><row r="10"/></sheetData>`
	got := mustRead(t, book(t, cells, map[string]string{"xl/styles.xml": styles, "xl/sharedStrings.xml": shared}))
	want := "2:Kurti||Rose Pink|in line\n" +
		"4:1499|499.99|7 Jun 2023!date|7 Jun 2023!date|00007|1499.5|3\n" +
		"5:12|formula!error|#REF!!error|yes|made|890123456789012352!long\n" +
		"9:a\nb"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReadMergedCells(t *testing.T) {
	cells := `<sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Kurti</t></is></c><c r="B1"><v>1</v></c></row>
		<row r="2"><c r="B2"><v>2</v></c></row><row r="3"><c r="B3"><v>3</v></c></row><row r="5"><c r="B5"><v>5</v></c></row></sheetData>
		<mergeCells><mergeCell ref="A1:A3"/><mergeCell ref="B1:C1"/><mergeCell ref="nonsense"/><mergeCell ref="Z9:Z1"/></mergeCells>`
	if got, want := mustRead(t, book(t, cells, nil)), "1:Kurti&|1\n2:Kurti&|2\n3:Kurti&|3\n5:|5"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReadCSV(t *testing.T) {
	utf16le := func(s string) []byte {
		out := []byte{0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			out = append(out, byte(u), byte(u>>8))
		}
		return out
	}
	for name, c := range map[string]struct {
		in   []byte
		want string
	}{
		"plain":                {[]byte("Name,Price\nKurti,499\n"), "1:Name|Price\n2:Kurti|499"},
		"byte order mark":      {[]byte("\xEF\xBB\xBFName,Price\r\nKurti,499\r\n"), "1:Name|Price\n2:Kurti|499"},
		"semicolons":           {[]byte("Name;Price\nKurti, blue;499\n"), "1:Name|Price\n2:Kurti, blue|499"},
		"excel hint line":      {[]byte("sep=;\nName;Price\nKurti;499"), "2:Name|Price\n3:Kurti|499"},
		"tabs, utf-16":         {utf16le("Name\tPrice\nकुर्ती\t499\n"), "1:Name|Price\n2:कुर्ती|499"},
		"western letters":      {[]byte("Name,Price\nCaf\xE9 \x96 mug,499\n"), "1:Name|Price\n2:Café – mug|499"},
		"line in a cell":       {[]byte("Name,About\nKurti,\"soft\ncotton\"\n\nSaree,silk\n"), "1:Name|About\n2:Kurti|soft\ncotton\n4:Saree|silk"},
		"semicolons in a cell": {[]byte("Name,Ask\nMakeup,a;b;c;d\nDecor,x;y;z\n"), "1:Name|Ask\n2:Makeup|a;b;c;d\n3:Decor|x;y;z"},
		"blank rows":           {[]byte("Name,Price\n,,\n\n\nKurti,499\n"), "1:Name|Price\n5:Kurti|499"},
		"old mac endings":      {[]byte("Name,Price\rKurti,499\r"), "1:Name|Price\n2:Kurti|499"},
		"excel error":          {[]byte("Name,Price\nKurti,#REF!\n"), "1:Name|Price\n2:Kurti|#REF!!error"},
		"hidden marks":         {[]byte("Name,Price\n\u200BKurti\u200B ,\u0007499\n"), "1:Name|Price\n2:Kurti|499"},
		"quoted separator":     {[]byte("Name,Price\n\"Red, white\",\"1,499\"\n"), "1:Name|Price\n2:Red, white|1,499"},
	} {
		if got := mustRead(t, c.in); got != c.want {
			t.Errorf("%s: got:\n%q\nwant:\n%q", name, got, c.want)
		}
	}
}

func TestReadRefuses(t *testing.T) {
	bomb := book(t, `<sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>`+strings.Repeat("a", maxUnpacked+10)+`</t></is></c></row></sheetData>`, nil)
	if len(bomb) > 1<<20 {
		t.Fatalf("the test bomb should pack small, is %d", len(bomb))
	}
	numbers := func(name string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		zw.Create(name)
		zw.Close()
		return buf.Bytes()
	}
	good := book(t, `<sheetData><row r="1"><c r="A1"><v>1</v></c></row></sheetData>`, nil)
	for name, c := range map[string]struct {
		in   []byte
		want string
	}{
		"nothing":        {nil, "empty"},
		"only spaces":    {[]byte(" \n\n "), "empty"},
		"old excel":      {[]byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1 rest"), "old Excel file"},
		"pdf":            {[]byte("%PDF-1.7 rest"), "PDF"},
		"photo":          {[]byte("\x89PNG\x0D\x0A\x1A\x0A rest"), "photo"},
		"web page":       {[]byte("<html><table><tr><td>x"), "web page"},
		"program":        {[]byte("MZ\x00\x01\x02\x00"), "could not be read"},
		"numbers":        {numbers("Index/Document.iwa"), "Numbers"},
		"openoffice":     {numbers("content.xml"), "OpenOffice"},
		"binary excel":   {numbers("xl/workbook.bin"), "xlsb"},
		"some zip":       {numbers("photos/1.jpg"), "not a sheet"},
		"cut short":      {good[:len(good)/2], "damaged"},
		"bad xml":        {book(t, `<sheetData><row r="1"><c`, nil), "damaged"},
		"zip bomb":       {bomb, "too big"},
		"stray quote":    {[]byte("Name,Price\nKurti 5\" wide,499\n"), "quote mark"},
		"open quote":     {[]byte("Name,Price\n\"Kurti,499\nSaree,899\n"), "quote mark"},
		"too many rows":  {[]byte(strings.Repeat("a,b\n", MaxRows+1)), "filled rows"},
		"too many cells": {[]byte("Name,Price\nKurti," + strings.Repeat("\x00", 10)), "could not be read"},
	} {
		tabs, err := Read(c.in)
		if err == nil {
			t.Errorf("%s: read as %v", name, show(tabs[0].Rows))
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %q, want it to mention %q", name, err, c.want)
		}
	}
}

// What we write comes back as it was, including what Excel would like to change.
func TestWriteThenRead(t *testing.T) {
	rows := [][]string{
		{"Kurti <b>&\"soft\"", "007", "1499"},
		{"6-7", "=1+1", "899.5"},
		{"two\nlines", "", "yes"},
		{"कुर्ती 👗", "_x000D_", ""},
	}
	data, err := Write([]Out{{Name: "A & B", Columns: []Column{{Title: "Name", Width: 20, Required: true}, {Title: "Code", Width: 9, Hint: `say "hi"`}, {Title: "Price", Width: 9, Number: true, Choices: []string{"a", "b"}}}, Rows: rows}, {Name: "Second", Columns: []Column{{Title: "X", Width: 5}}}})
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 2 || tabs[0].Name != "A & B" || tabs[1].Name != "Second" {
		t.Fatalf("tabs: %+v", tabs)
	}
	if got := show(tabs[0].Rows[:1]); got != "1:Name *|Code|Price" {
		t.Errorf("head: %s", got)
	}
	for i, want := range rows {
		for c, v := range want {
			if got := tabs[0].Rows[i+1].At(c); got.Text != v || got.Flaw != "" {
				t.Errorf("row %d cell %d: got %+v, want %q", i+2, c, got, v)
			}
		}
	}
	if letters(0) != "A" || letters(25) != "Z" || letters(26) != "AA" || column("AB12") != 27 {
		t.Error("column letters")
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte("Name,Price\nKurti,499\n"))
	f.Add([]byte("sep=;\n\"a;b\n"))
	f.Add(book(f, `<sheetData><row r="1"><c r="A1" t="s"><v>0</v></c></row></sheetData><mergeCells><mergeCell ref="A1:A3"/></mergeCells>`, nil))
	f.Fuzz(func(t *testing.T, data []byte) {
		tabs, err := Read(data)
		if err != nil {
			return
		}
		for _, tab := range tabs {
			last := 0
			for _, r := range tab.Rows {
				if r.N <= last || len(r.Cells) > maxCols {
					t.Fatalf("row %d after %d, %d cells", r.N, last, len(r.Cells))
				}
				last = r.N
			}
		}
	})
}

// The XML inside is where a damaged file goes wrong, and the fuzzer cannot get
// through the zip around it on its own.
func FuzzTabXML(f *testing.F) {
	f.Add(`<sheetData><row r="1"><c r="A1"><v>1</v></c></row></sheetData>`)
	f.Add(`<sheetData><row r="-5"><c r="ZZZZ9" t="s"><v>-1</v></c></row><row r="99999999999"/></sheetData><mergeCells><mergeCell ref="A0:A9"/></mergeCells>`)
	f.Add(`<sheetData><c r="B2"><v>1e999</v></c><row><c s="-1" t="d"><v>x</v></c></row></sheetData>`)
	f.Fuzz(func(t *testing.T, body string) { Read(book(t, body, nil)) })
}
