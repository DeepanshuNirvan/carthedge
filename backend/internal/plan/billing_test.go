package plan

import (
	"testing"

	"carthedge/internal/config"
	"carthedge/internal/credits"
	"carthedge/internal/gst"
)

func TestQuoteLinesAddUp(t *testing.T) {
	for _, rate := range []int{0, 5, 12, 18, 28} {
		q := Quote{GSTRate: rate}
		q.add("plan", 139900, rate)
		q.add("whatsapp", WhatsAppAddon, rate)
		q.add("overage", 3*200, rate)
		q.add("nothing", 0, rate) // a zero part prints no line
		sum := 0
		for _, l := range q.Lines {
			sum += l.Gross
			// each line's tax comes back out exactly on the invoice
			if base, _, _, _ := gst.Split(l.Gross, rate, true); rate > 0 && gst.AddTo(base, rate) != l.Gross {
				t.Fatalf("rate %d: line %q does not round-trip", rate, l.Description)
			}
		}
		if len(q.Lines) != 3 || sum != q.Total || q.Subtotal != 139900+WhatsAppAddon+600 {
			t.Fatalf("rate %d: lines %v sum %d total %d subtotal %d", rate, q.Lines, sum, q.Total, q.Subtotal)
		}
		if rate == 18 && q.Total != 165082+82482+708 {
			t.Fatalf("18%%: total %d", q.Total)
		}
		if rate == 0 && q.Total != q.Subtotal {
			t.Fatal("no GST must add nothing")
		}
	}
}

func TestMeterStops(t *testing.T) {
	cases := []struct {
		name            string
		m               chatMeter
		stopped, drafts bool
	}{
		{"inside the plan", chatMeter{used: 9, allowance: 10}, false, false},
		{"plan spent", chatMeter{used: 10, allowance: 10}, true, false},
		{"plan spent, pack left", chatMeter{used: 10, packs: 1, allowance: 10}, false, false},
		{"in the draft grace", chatMeter{used: 11, over: 1, allowance: 10}, true, false},
		{"grace spent", chatMeter{used: 12, over: 2, allowance: 10}, true, true},
		{"grace spent, then a pack", chatMeter{used: 12, over: 2, packs: 50, allowance: 10}, false, false},
		{"no cap", chatMeter{used: 9999}, false, false},
	}
	for _, c := range cases {
		if c.m.stopped() != c.stopped || c.m.draftsStopped() != c.drafts {
			t.Errorf("%s: stopped %v drafts stopped %v", c.name, c.m.stopped(), c.m.draftsStopped())
		}
	}
}

func TestPacks(t *testing.T) {
	s := &Service{cfg: &config.Config{}}
	for _, p := range s.Packs() {
		if p.Kind != credits.Chats {
			t.Fatalf("%s on sale while offers are off", p.ID)
		}
	}
	s.cfg.OffersEnabled = true
	seen := map[string]bool{}
	for _, p := range s.Packs() {
		if seen[p.ID] || p.Qty <= 0 || p.Days <= 0 {
			t.Fatalf("pack %+v", p)
		}
		seen[p.ID] = true
		// what a unit costs us at full use, in paise: 12 replies at 25 paise a
		// chat, Meta's marketing message with GST; and the 2.36% gateway fee
		cost := map[string]float64{credits.Chats: 300, credits.Offers: 103}[p.Kind]
		if got := float64(p.Price) * 0.9764 / float64(p.Qty); got < cost {
			t.Errorf("%s sells under cost: %.0f paise for %.0f", p.ID, got, cost)
		}
	}
	if len(seen) != 5 {
		t.Fatalf("%d packs", len(seen))
	}
}
