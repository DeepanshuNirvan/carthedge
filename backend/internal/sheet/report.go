package sheet

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxCell is the most text Excel takes in one cell; more and it calls the file damaged.
const maxCell = 32_767

// margin is the air beside the longest value of a column, in characters.
const margin = 4

// report writes a sheet to read, sort and print: a quiet green heading that
// stays in view, columns as wide as what is in them, and every value whole.
// Column.Width is the widest a column may grow before its text wraps.
func report(t Out) string {
	styles, widths := make([]int, len(t.Columns)), make([]int, len(t.Columns))
	for i, c := range t.Columns {
		styles[i], widths[i] = styleReportText, utf8.RuneCountInString(c.Title)
		switch {
		case c.Number:
			styles[i] = styleReportNumber
		case c.Date:
			styles[i], widths[i] = styleReportDate, max(widths[i], len("31 Dec 2026"))
		}
		for _, row := range t.Rows {
			v := row[i]
			if c.Number && strings.Contains(v, ".") {
				styles[i] = styleReportMoney // one amount with paise: the whole column shows them
			}
			if !c.Date {
				widths[i] = max(widths[i], min(utf8.RuneCountInString(v), c.Width))
			}
		}
		if c.Number {
			widths[i] += 2 // the commas
		}
		if styles[i] == styleReportMoney {
			widths[i] += 2 // 1200 shows as 1,200.00 beside 799.50
		}
	}

	var b strings.Builder
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetPr><pageSetUpPr fitToPage="1"/></sheetPr><sheetViews><sheetView showGridLines="0" workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols>`)
	for i, w := range widths {
		fmt.Fprintf(&b, `<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, w+margin)
	}
	b.WriteString(`</cols><sheetData><row r="1" ht="27" customHeight="1">`)
	for i, c := range t.Columns {
		style := styleReportHead
		if c.Number {
			style = styleReportHeadNumber
		}
		writeText(&b, letters(i)+"1", style, c.Title)
	}
	b.WriteString(`</row>`)
	if len(t.Rows) == 0 && t.Empty != "" {
		b.WriteString(`<row r="2" ht="27" customHeight="1">`)
		writeText(&b, "A2", styleReportEmpty, t.Empty)
		b.WriteString(`</row>`)
	}
	for r, row := range t.Rows {
		lines := 1
		for i, c := range t.Columns {
			if !c.Number && !c.Date {
				lines = max(lines, linesIn(row[i], widths[i]+margin))
			}
		}
		// Excel takes no row taller than 409 points
		fmt.Fprintf(&b, `<row r="%d" ht="%d" customHeight="1">`, r+2, min(15*lines+7, 409))
		for i, c := range t.Columns {
			v, ref := row[i], letters(i)+strconv.Itoa(r+2)
			if c.Date && v != "" {
				if day, err := time.Parse(time.DateOnly, v); err == nil {
					v = strconv.Itoa(int(day.Sub(dayZero).Hours() / 24))
				}
			}
			_, err := strconv.ParseFloat(v, 64)
			switch {
			case v == "":
				fmt.Fprintf(&b, `<c r="%s" s="%d"/>`, ref, styles[i]) // the line under the row runs on
			case err == nil && (c.Number || c.Date):
				fmt.Fprintf(&b, `<c r="%s" s="%d"><v>%s</v></c>`, ref, styles[i], v)
			default:
				if len(v) > maxCell {
					v = strings.ToValidUTF8(v[:maxCell], "")
				}
				writeText(&b, ref, styles[i], v)
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData><pageMargins left="0.4" right="0.4" top="0.5" bottom="0.5" header="0.3" footer="0.3"/><pageSetup paperSize="9" orientation="landscape" fitToHeight="0"/>`)
	// a phone number is text on purpose: without this Excel puts a green
	// warning corner on every one
	fmt.Fprintf(&b, `<ignoredErrors><ignoredError sqref="A1:%s%d" numberStoredAsText="1"/></ignoredErrors></worksheet>`,
		letters(max(len(t.Columns)-1, 0)), len(t.Rows)+2)
	return b.String()
}

// dayZero is the day Excel counts dates from.
var dayZero = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

// linesIn is how many lines a text takes in a column that many characters wide.
func linesIn(s string, width int) int {
	if len(s) <= width && !strings.Contains(s, "\n") {
		return 1
	}
	total := 0
	for _, line := range strings.Split(s, "\n") {
		used := 0
		total++
		for _, word := range strings.Fields(line) {
			n := utf8.RuneCountInString(word)
			if used > 0 && used+1+n > width {
				total, used = total+1, 0
			}
			if used > 0 {
				used++
			}
			used += n
			for ; used > width; used -= width {
				total++
			}
		}
	}
	return total
}
