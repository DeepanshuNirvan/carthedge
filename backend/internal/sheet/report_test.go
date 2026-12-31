package sheet

import (
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	long := strings.Repeat("x", maxCell+10)
	data, err := Write([]Out{
		{Name: "Orders", Report: true, Columns: []Column{{Title: "Name", Width: 10}, {Title: "Phone", Width: 16}, {Title: "Total", Number: true, Width: 14}, {Title: "Date", Date: true}},
			Rows: [][]string{{"=1+1", "9876543210", "1499", "2026-12-31"}, {"Asha Verma of Jaipur", "", "799.50", ""}, {long, "x", "", "2027-01-01"}}},
		{Name: "Leads", Report: true, Empty: "No leads yet", Columns: []Column{{Title: "Name", Width: 10}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row, col int
		want     string
	}{{0, 2, "Total"}, {1, 0, "=1+1"}, {1, 1, "9876543210"}, {1, 2, "1499"}, {2, 2, "799.5"}, {2, 3, ""}} {
		if got := strings.TrimSuffix(tabs[0].Rows[c.row].At(c.col).Text, "0"); got != strings.TrimSuffix(c.want, "0") {
			t.Errorf("row %d column %d: %q, want %q", c.row, c.col, got, c.want)
		}
	}
	if got := tabs[1].Rows[1].At(0).Text; got != "No leads yet" {
		t.Errorf("empty sheet: %q", got)
	}
	xml := report(Out{Columns: []Column{{Title: "Date", Date: true}, {Title: "N", Width: 5}}, Rows: [][]string{{"2026-12-31", long}}})
	if !strings.Contains(xml, "<v>46387</v>") { // =DATE(2026,12,31)
		t.Error("the date is not Excel's day number")
	}
	if strings.Contains(xml, long) {
		t.Error("a cell longer than Excel takes")
	}
	for s, want := range map[string]int{"": 1, "short": 1, "one two three": 2, "abcdefghijklmnopqrstu": 3, "a\nb": 2} {
		if got := linesIn(s, 10); got != want {
			t.Errorf("linesIn(%q) = %d, want %d", s, got, want)
		}
	}
}
