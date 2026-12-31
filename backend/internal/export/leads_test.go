package export

import (
	"strings"
	"testing"
	"time"
)

func TestLeadsFrom(t *testing.T) {
	d := func(n int) time.Time { return time.Date(2026, 12, n, 9, 0, 0, 0, time.UTC) }
	chat := func(conv, phone, handle string, first, last int, wants ...string) signal {
		return signal{conv: conv, source: "Instagram chat", phone: phone, handle: handle, first: d(first), last: d(last), wants: wants}
	}
	ask := func(conv, phone, status string, quoted, on int, wants ...string) signal {
		return signal{conv: conv, source: "Enquiry", name: "N" + phone, phone: phone, status: status, quoted: quoted, first: d(on), last: d(on), wants: wants}
	}
	rest := func(source, phone string, on int, wants ...string) signal {
		return signal{source: source, phone: phone, first: d(on), last: d(on), wants: wants}
	}
	got := leadsFrom(
		[]signal{
			chat("a", "", "asha", 1, 20, "Kurti"), // her number is only in her enquiry
			chat("b", "2", "bina", 2, 3),          // a customer by number
			chat("c", "", "chitra", 2, 3),         // a customer by chat: ordered with another number
			chat("d", "", "divya", 2, 3),          // booked: her enquiry was won
			chat("e", "", "esha", 5, 6),           // no number anywhere
			chat("f", "", "farah", 5, 6),          // nor here: still two people
			chat("g", "7", "gita", 8, 9),
		},
		[]signal{ask("a", "1", "new", 0, 2, "Mehendi"), ask("a", "1", "quoted", 500, 4, "Mehendi", "Nails"), ask("d", "4", "won", 900, 3),
			ask("d", "4", "new", 0, 5), ask("", "4", "new", 0, 6), ask("c", "9", "new", 0, 3), ask("", "", "new", 0, 1), ask("", "", "lost", 0, 1)},
		[]signal{rest("Dropped checkout", "7", 7, "Saree"), rest("Waiting for stock", "7", 10, "Saree"), rest("Waiting for stock", "2", 9, "Saree"),
			rest("Dropped checkout", "8", 25, "Ring")},
		map[string]bool{"2": true, "3": true}, map[string]bool{"c": true})
	var lines []string
	for _, l := range got {
		lines = append(lines, strings.Join([]string{l.phone, l.handle, strings.Join(l.sources, "+"), strings.Join(l.wants, "+"), l.status,
			l.first.Format("02"), l.last.Format("02")}, "|"))
	}
	want := []string{
		"8||Dropped checkout|Ring||25|25",
		"1|asha|Enquiry+Instagram chat|Mehendi+Nails+Kurti|quoted|01|20",
		"7|gita|Instagram chat+Dropped checkout+Waiting for stock|Saree||07|10",
		"|esha|Instagram chat|||05|06",
		"|farah|Instagram chat|||05|06",
		"||Enquiry||new|01|01",
		"||Enquiry||lost|01|01",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 149900: "1499", 79950: "799.50", 5: "0.05"} {
		if got := rupees(in); got != want {
			t.Errorf("rupees(%d) = %s, want %s", in, got, want)
		}
	}
	// 31 Dec 18:45 in London time is already the new year in India
	if got := day("2026-12-31T18:45:00Z"); got != "2027-01-01" {
		t.Errorf("day: %s", got)
	}
	if day("") != "" || title("rto") != "RTO" || title("token paid") != "Token paid" || title("") != "" {
		t.Error("words")
	}
}
