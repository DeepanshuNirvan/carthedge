// Package sheet reads the spreadsheets sellers upload (Excel .xlsx and CSV)
// into rows of text, and writes the ones they download. It knows nothing about
// products: it reports what each cell says and what the spreadsheet program did
// to it, and the caller decides what that means.
package sheet

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// What a spreadsheet program did to a value the seller typed.
const (
	Date  = "date"  // "6-7" became 7 June
	Error = "error" // #REF!, or a formula that was never worked out
	Long  = "long"  // more digits than Excel keeps: the last ones are already zeros
)

// Cell is one value as the seller sees it. A blank cell has no text.
type Cell struct {
	Text   string
	Flaw   string // Date, Error or Long: the text is not what was typed
	Joined bool   // copied down from a cell merged across rows
}

// Row is one line that has something in it. N is the row number the
// spreadsheet shows, so a problem can name the row the seller sees.
type Row struct {
	N     int
	Cells []Cell
}

// At is the cell in a column, blank when the row is shorter.
func (r Row) At(col int) Cell {
	if col < 0 || col >= len(r.Cells) {
		return Cell{}
	}
	return r.Cells[col]
}

type Tab struct {
	Name     string
	Rows     []Row
	Pictures bool // photos are pasted in the file: Read does not return them
}

const (
	maxUnpacked = 24 << 20 // all the tabs and texts of one .xlsx, unpacked: a zip bomb stops here
	maxSmall    = 4 << 20  // its list of tabs, its links and its styles, each
	maxText     = 16 << 20 // what all the cells say, together
	maxTabs     = 50
	maxTime     = 10 * time.Second // the longest honest sheet takes one: this is millions of empty cells
	maxCols     = 100
	// MaxRows is the most filled rows one tab can have.
	MaxRows = 10_000
)

var (
	errUnreadable = errors.New("this file could not be read. Upload an Excel file (.xlsx) or a CSV file")
	errTooBig     = errors.New("this sheet is too big. Split it into smaller sheets and upload them one by one")
	errTabs       = fmt.Errorf("this file has more than %d tabs. Keep the one with your list, delete the others and upload it again", maxTabs)
	errTooMany    = fmt.Errorf("this sheet has more than %d filled rows. Split it into smaller sheets", MaxRows)
)

// Read opens an uploaded spreadsheet, whatever its file name claims it is.
// Every error is worded for the seller.
func Read(data []byte) ([]Tab, error) {
	head := bytes.ToLower(bytes.TrimSpace(data[:min(len(data), 512)]))
	switch {
	case len(head) == 0:
		return nil, errors.New("this file is empty")
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return readXLSX(data)
	case bytes.HasPrefix(data, []byte("\xD0\xCF\x11\xE0")):
		return nil, errors.New("this is an old Excel file or it has a password. In Excel choose Save as, pick Excel Workbook (.xlsx) with no password, and upload that")
	case bytes.HasPrefix(head, []byte("%pdf")):
		return nil, errors.New("this is a PDF. Upload the Excel file (.xlsx) or a CSV file")
	case strings.HasPrefix(http.DetectContentType(data), "image/"):
		return nil, errors.New("this is a photo. Upload your sheet here first, then add photos in the next step")
	case bytes.HasPrefix(head, []byte("<")):
		return nil, errors.New("this file is a web page, not a sheet. Open it in Excel, choose Save as, and pick Excel Workbook (.xlsx)")
	}
	return readCSV(data)
}

// clean is a cell's text without the marks a screen never shows: control
// characters, byte order marks and zero-width spaces. Line breaks stay.
func clean(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\r\n", "\n"), "\uFFFD")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\r':
			return '\n'
		case r == '\uFEFF' || r == '\u200B' || r != '\n' && r != '\t' && unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// ---- CSV

func readCSV(data []byte) ([]Tab, error) {
	text, err := decodeText(data)
	if err != nil {
		return nil, err
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	offset := 0
	comma := separator(text)
	// Excel's own hint line: "sep=;"
	if first, rest, _ := strings.Cut(text, "\n"); len(first) == 5 && strings.HasPrefix(strings.ToLower(first), "sep=") {
		comma, text, offset = rune(first[4]), rest, 1
	}
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = comma
	reader.FieldsPerRecord = -1
	var rows []Row
	// the row Excel shows counts records and blank lines, not the lines inside a quoted cell
	n, nextLine := offset, 1
	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var bad *csv.ParseError
			if errors.As(err, &bad) {
				return nil, fmt.Errorf("a quote mark (\") is out of place near line %d. Save the sheet as an Excel file (.xlsx) and upload that", bad.StartLine+offset)
			}
			return nil, errUnreadable
		}
		line, _ := reader.FieldPos(0)
		n += line - nextLine + 1
		last, _ := reader.FieldPos(len(rec) - 1)
		nextLine = last + strings.Count(rec[len(rec)-1], "\n") + 1
		cells := make([]Cell, 0, min(len(rec), maxCols))
		for _, v := range rec[:min(len(rec), maxCols)] {
			c := Cell{Text: clean(v)}
			if strings.HasPrefix(c.Text, "#") && excelErrors[strings.ToUpper(c.Text)] {
				c.Flaw = Error
			}
			cells = append(cells, c)
		}
		if rows, err = keep(rows, Row{N: n, Cells: cells}); err != nil {
			return nil, err
		}
	}
	return []Tab{{Rows: rows}}, nil
}

var excelErrors = map[string]bool{"#REF!": true, "#N/A": true, "#VALUE!": true, "#NAME?": true, "#DIV/0!": true, "#NUM!": true, "#NULL!": true, "#ERROR!": true, "#SPILL!": true}

// keep adds a row that has something in it.
func keep(rows []Row, r Row) ([]Row, error) {
	if !slices.ContainsFunc(r.Cells, func(c Cell) bool { return c.Text != "" }) {
		return rows, nil
	}
	if len(rows) >= MaxRows {
		return nil, errTooMany
	}
	return append(rows, r), nil
}

// decodeText turns what Excel, Google Sheets and WPS save as CSV into UTF-8.
func decodeText(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte("\xEF\xBB\xBF")):
		data = data[3:]
	case bytes.HasPrefix(data, []byte("\xFF\xFE")), bytes.HasPrefix(data, []byte("\xFE\xFF")):
		big := data[0] == 0xFE
		data = data[2:]
		units := make([]uint16, len(data)/2)
		for i := range units {
			a, b := uint16(data[2*i]), uint16(data[2*i+1])
			if big {
				a, b = b, a
			}
			units[i] = a | b<<8
		}
		return string(utf16.Decode(units)), nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", errUnreadable // a program, a video, a database: not text
	}
	if utf8.Valid(data) {
		return string(data), nil
	}
	// Excel on Windows saves plain "CSV" in the Western code page
	var b strings.Builder
	for _, c := range data {
		if c >= 0x80 && c < 0xA0 {
			b.WriteRune(cp1252[c-0x80])
		} else {
			b.WriteRune(rune(c))
		}
	}
	return b.String(), nil
}

var cp1252 = [32]rune{'€', 0xFFFD, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0xFFFD, 'Ž', 0xFFFD,
	0xFFFD, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0xFFFD, 'ž', 'Ÿ'}

// separator is the mark between columns: the one the most of the first lines
// have. A comma or semicolon inside a sentence shows up in only some of them.
func separator(text string) rune {
	marks := []rune{',', ';', '\t'}
	lines, first, here := map[rune]int{}, map[rune]int{}, map[rune]int{}
	quoted, n := false, 0
	for _, r := range text + "\n" {
		switch {
		case r == '"':
			quoted = !quoted
		case !quoted && r == '\n':
			for _, m := range marks {
				if here[m] > 0 {
					lines[m]++
				}
				if n == 0 {
					first[m] = here[m]
				}
			}
			clear(here)
			n++
		case !quoted:
			here[r]++
		}
		if n == 20 {
			break
		}
	}
	best := marks[0]
	for _, m := range marks[1:] {
		if lines[m] > lines[best] || lines[m] == lines[best] && first[m] > first[best] {
			best = m
		}
	}
	return best
}

// ---- Excel

func readXLSX(data []byte) ([]Tab, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.New("this Excel file is damaged or did not finish downloading. Save it again and upload the new copy")
	}
	parts := map[string]*zip.File{}
	for _, f := range zr.File {
		parts[strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/"))] = f
	}
	if parts["xl/workbook.xml"] == nil {
		switch {
		case parts["index/document.iwa"] != nil || parts["index.zip"] != nil:
			return nil, errors.New("this is an Apple Numbers file. In Numbers choose Export to, then Excel, and upload that")
		case parts["content.xml"] != nil:
			return nil, errors.New("this is an OpenOffice sheet. Choose Save as, pick Excel (.xlsx), and upload that")
		case parts["xl/workbook.bin"] != nil:
			return nil, errors.New("this is a binary Excel file (.xlsb). Choose Save as, pick Excel Workbook (.xlsx), and upload that")
		}
		return nil, errors.New("this is not a sheet. Upload an Excel file (.xlsx) or a CSV file")
	}
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			// the relationship id is the one attribute whose namespace differs between Excel's two dialects
			Attrs []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		Rel []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	var styles xStyles
	if err := decodePart(parts["xl/workbook.xml"], &book); err != nil {
		return nil, err
	}
	if err := decodePart(parts["xl/_rels/workbook.xml.rels"], &rels); err != nil {
		return nil, err
	}
	if err := decodePart(parts["xl/styles.xml"], &styles); err != nil {
		return nil, err
	}
	if len(book.Sheets) > maxTabs {
		return nil, errTabs
	}
	m := &meter{unpacked: maxUnpacked, text: maxText, until: time.Now().Add(maxTime)}
	shared, err := sharedStrings(parts["xl/sharedstrings.xml"], m)
	if err != nil {
		return nil, err
	}
	formats := styles.formats()
	pictures := false
	for name := range parts {
		pictures = pictures || strings.HasPrefix(name, "xl/media/")
	}
	var tabs []Tab
	for _, s := range book.Sheets {
		id := ""
		for _, a := range s.Attrs {
			if a.Name.Local == "id" {
				id = a.Value
			}
		}
		for _, r := range rels.Rel {
			if r.ID != id {
				continue
			}
			target := strings.TrimPrefix(r.Target, "/")
			if !strings.HasPrefix(r.Target, "/") {
				target = path.Join("xl", r.Target)
			}
			f := parts[strings.ToLower(target)]
			if f == nil || !strings.Contains(strings.ToLower(target), "worksheets/") {
				break // a chart sheet
			}
			rows, err := readTab(f, shared, formats, m)
			if err != nil {
				return nil, err
			}
			tabs = append(tabs, Tab{Name: strings.TrimSpace(s.Name), Rows: rows, Pictures: pictures})
			break
		}
	}
	if len(tabs) == 0 {
		return nil, errUnreadable
	}
	return tabs, nil
}

// meter is what one file may still cost. Every tab counts against the same
// two numbers, because a small file can list one tab a thousand times, or put
// one long text in a million cells.
type meter struct {
	unpacked, text int
	until          time.Time
}

// capped fails instead of ending early: half a sheet must never look whole.
type capped struct {
	r     io.Reader
	left  *int
	until time.Time
}

func (c *capped) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if *c.left -= n; *c.left < 0 || time.Now().After(c.until) {
		return 0, errTooBig
	}
	return n, err
}

func openPart(f *zip.File, left *int, until time.Time) (*xml.Decoder, func(), error) {
	rc, err := f.Open()
	if err != nil {
		return nil, nil, errUnreadable
	}
	return xml.NewDecoder(&capped{r: rc, left: left, until: until}), func() { rc.Close() }, nil
}

func partError(err error) error {
	if errors.Is(err, errTooBig) {
		return errTooBig
	}
	return errors.New("this Excel file is damaged. Open it, save it again, and upload the new copy")
}

// decodePart reads a small part; one the file does not have reads as empty.
func decodePart(f *zip.File, into any) error {
	if f == nil {
		return nil
	}
	left := maxSmall
	dec, done, err := openPart(f, &left, time.Now().Add(maxTime))
	if err != nil {
		return err
	}
	defer done()
	if err := dec.Decode(into); err != nil {
		return partError(err)
	}
	return nil
}

// xText is a string item: plain, or in runs of different styling.
type xText struct {
	T []string `xml:"t"`
	R []struct {
		T []string `xml:"t"`
	} `xml:"r"`
}

func (x xText) text() string {
	var b strings.Builder
	for _, t := range x.T {
		b.WriteString(t)
	}
	for _, r := range x.R {
		for _, t := range r.T {
			b.WriteString(t)
		}
	}
	return unescape(b.String())
}

var escapeRe = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)

// unescape undoes Excel's way of writing characters XML cannot hold.
func unescape(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	return escapeRe.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.ParseUint(m[2:6], 16, 32)
		return string(rune(n))
	})
}

func sharedStrings(f *zip.File, m *meter) ([]string, error) {
	if f == nil {
		return nil, nil
	}
	dec, done, err := openPart(f, &m.unpacked, m.until)
	if err != nil {
		return nil, err
	}
	defer done()
	var out []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, partError(err)
		}
		if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "si" {
			var x xText
			if err := dec.DecodeElement(&x, &el); err != nil {
				return nil, partError(err)
			}
			out = append(out, clean(x.text()))
		}
	}
}

type xStyles struct {
	NumFmts []struct {
		ID   int    `xml:"numFmtId,attr"`
		Code string `xml:"formatCode,attr"`
	} `xml:"numFmts>numFmt"`
	Xfs []struct {
		ID int `xml:"numFmtId,attr"`
	} `xml:"cellXfs>xf"`
}

// format is the part of a cell's number format that changes what is read.
type format struct {
	date bool
	pad  int // "00000" shows 123 as 00123
}

var (
	quotedFmt = regexp.MustCompile(`"[^"]*"|\\.|\[[^\]]*\]|_.|\*.`)
	padFmt    = regexp.MustCompile(`^0{2,}$`)
)

func (s xStyles) formats() []format {
	custom := map[int]format{}
	for _, f := range s.NumFmts {
		code, _, _ := strings.Cut(quotedFmt.ReplaceAllString(f.Code, ""), ";")
		code = strings.TrimSpace(code)
		if padFmt.MatchString(code) {
			custom[f.ID] = format{pad: len(code)}
		} else if !strings.Contains(strings.ToLower(code), "general") {
			custom[f.ID] = format{date: strings.ContainsAny(strings.ToLower(code), "dmyhs")}
		}
	}
	out := make([]format, len(s.Xfs))
	for i, xf := range s.Xfs {
		id := xf.ID
		if f, ok := custom[id]; ok {
			out[i] = f
		} else {
			out[i].date = id >= 14 && id <= 22 || id >= 27 && id <= 36 || id >= 45 && id <= 47 || id >= 50 && id <= 58
		}
	}
	return out
}

type xCell struct {
	Ref   string  `xml:"r,attr"`
	Type  string  `xml:"t,attr"`
	Style string  `xml:"s,attr"`
	F     *string `xml:"f"`
	V     string  `xml:"v"`
	Is    xText   `xml:"is"`
}

func (c xCell) read(shared []string, formats []format) Cell {
	out := Cell{}
	switch c.Type {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(c.V))
		if err != nil || i < 0 || i >= len(shared) {
			return out
		}
		return Cell{Text: shared[i]} // cleaned once, however many cells use it
	case "inlineStr":
		out.Text = c.Is.text()
	case "str":
		out.Text = unescape(c.V)
	case "b":
		out.Text = "no"
		if strings.TrimSpace(c.V) == "1" {
			out.Text = "yes"
		}
	case "e":
		out = Cell{Text: c.V, Flaw: Error}
	case "d":
		out = Cell{Text: c.V, Flaw: Date}
	default:
		if strings.TrimSpace(c.V) == "" {
			if c.F != nil { // saved by a program that never worked the formula out
				return Cell{Text: "formula", Flaw: Error}
			}
			return out
		}
		var f format
		if i, err := strconv.Atoi(c.Style); err == nil && i >= 0 && i < len(formats) {
			f = formats[i]
		}
		out = number(strings.TrimSpace(c.V), f)
	}
	out.Text = clean(out.Text)
	return out
}

// number writes a numeric cell the way the seller sees it: 1499, not 1499.0,
// and 499.99, not the 499.98999999999995 a formula leaves behind.
func number(v string, f format) Cell {
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return Cell{Text: v, Flaw: Error}
	}
	if f.date {
		// days since 30 December 1899
		if n < 0 || n > 2_958_465 {
			return Cell{Text: v, Flaw: Date}
		}
		day := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(n))
		return Cell{Text: day.Format("2 Jan 2006"), Flaw: Date}
	}
	if math.Abs(n) >= 1e15 {
		return Cell{Text: strconv.FormatFloat(n, 'f', 0, 64), Flaw: Long}
	}
	if math.Abs(n) < 1e9 {
		n = math.Round(n*1e6) / 1e6
	}
	text := strconv.FormatFloat(n, 'f', -1, 64)
	if pad := f.pad - len(text); pad > 0 && n >= 0 && !strings.Contains(text, ".") {
		text = strings.Repeat("0", pad) + text
	}
	return Cell{Text: text}
}

// column is the index a cell reference names ("AB12" is 27), or -1.
func column(ref string) int {
	n := 0
	for i := 0; i < len(ref) && i < 4; i++ {
		c := ref[i] | 0x20
		if c < 'a' || c > 'z' {
			break
		}
		n = n*26 + int(c-'a') + 1
	}
	return n - 1
}

func rowOf(ref string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(strings.ToUpper(ref), "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
	return n
}

const maxRowNumber = 1_048_576

func readTab(f *zip.File, shared []string, formats []format, m *meter) ([]Row, error) {
	dec, done, err := openPart(f, &m.unpacked, m.until)
	if err != nil {
		return nil, err
	}
	defer done()
	var (
		rows   []Row
		row    Row
		col    int
		merges int
	)
	n := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil {
			return nil, partError(err)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "row":
				n++
				for _, a := range el.Attr {
					if a.Name.Local == "r" {
						if r, err := strconv.Atoi(a.Value); err == nil && r >= n && r <= maxRowNumber {
							n = r
						}
					}
				}
				row, col = Row{N: n}, -1
			case "c":
				var c xCell
				for _, a := range el.Attr {
					if a.Name.Local == "r" {
						c.Ref = a.Value
					}
				}
				if at := column(c.Ref); at >= 0 {
					col = at
				} else {
					col++
				}
				if col >= maxCols || row.N == 0 {
					if err := dec.Skip(); err != nil {
						return nil, partError(err)
					}
					continue
				}
				if err := dec.DecodeElement(&c, &el); err != nil {
					return nil, partError(err)
				}
				if cell := c.read(shared, formats); cell.Text != "" {
					if m.text -= len(cell.Text); m.text < 0 {
						return nil, errTooBig
					}
					for len(row.Cells) <= col {
						row.Cells = append(row.Cells, Cell{})
					}
					row.Cells[col] = cell
				}
			case "mergeCell":
				if merges++; merges > MaxRows {
					continue
				}
				for _, a := range el.Attr {
					if a.Name.Local == "ref" {
						fillMerged(rows, a.Value, m)
					}
				}
				if m.text < 0 {
					return nil, errTooBig
				}
			}
		case xml.EndElement:
			if el.Name.Local == "row" {
				if rows, err = keep(rows, row); err != nil {
					return nil, err
				}
				row = Row{}
			}
		}
	}
}

// fillMerged copies a cell merged down several rows into each of them: that is
// what the seller sees. Only rows with something else in them are filled.
func fillMerged(rows []Row, ref string, m *meter) {
	from, to, ok := strings.Cut(ref, ":")
	if !ok {
		return
	}
	col, first, last := column(from), rowOf(from), rowOf(to)
	if col < 0 || col >= maxCols || last <= first {
		return
	}
	i, found := slices.BinarySearchFunc(rows, first, func(r Row, n int) int { return r.N - n })
	if !found || rows[i].At(col).Text == "" {
		return
	}
	top := rows[i].At(col)
	top.Joined = true
	rows[i].Cells[col].Joined = true
	for i++; i < len(rows) && rows[i].N <= last && m.text >= 0; i++ {
		m.text -= len(top.Text)
		for len(rows[i].Cells) <= col {
			rows[i].Cells = append(rows[i].Cells, Cell{})
		}
		rows[i].Cells[col] = top
	}
}
