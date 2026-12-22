package analytics

import (
	"testing"
	"time"
)

// A buyer-typed name must not run as a formula in the seller's spreadsheet.
func TestCellDefusesFormulas(t *testing.T) {
	for _, in := range []string{`=HYPERLINK("http://x","refund")`, "+91 cmd", "-2+3", "@SUM(A1)", "\tx"} {
		if got := cell(in); got != "'"+in {
			t.Errorf("cell(%q) = %q, want it prefixed", in, got)
		}
	}
	for _, in := range []string{"Riya Sharma", "", "Jaipur"} {
		if got := cell(in); got != in {
			t.Errorf("cell(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestMonthAndPercent(t *testing.T) {
	// 31 Dec 18:30 UTC is already 1 January in India
	from, to := monthOf(time.Date(2026, 12, 31, 18, 30, 0, 0, time.UTC))
	if from.Format("2006-01-02") != "2027-01-01" || to.Format("2006-01-02") != "2027-02-01" {
		t.Fatalf("%s to %s", from, to)
	}
	if percent(1, 3) != 33 || percent(2, 3) != 67 || percent(0, 0) != 0 {
		t.Fatal("percent rounds to the nearest")
	}
}
