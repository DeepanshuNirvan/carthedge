package plan

import (
	"testing"

	"carthedge/internal/config"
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
		if rate == 18 && q.Total != 165082+70682+708 {
			t.Fatalf("18%%: total %d", q.Total)
		}
		if rate == 0 && q.Total != q.Subtotal {
			t.Fatal("no GST must add nothing")
		}
	}
}

func TestMeterSpend(t *testing.T) {
	// allowance 10 replies = 20 halves
	cases := []struct {
		name              string
		m                 aiMeter
		h                 int
		used, extra, over int
		left              int
	}{
		{"inside plan", aiMeter{used: 4, allowance: 10}, 2, 6, 0, 0, 14},
		{"crosses into top-up", aiMeter{used: 19, extra: 10, allowance: 10}, 2, 21, 9, 0, 9},
		{"top-up only", aiMeter{used: 25, extra: 3, allowance: 10}, 2, 27, 1, 0, 1},
		{"past everything", aiMeter{used: 25, extra: 1, allowance: 10}, 2, 27, 0, 1, 0},
		{"grace", aiMeter{used: 30, over: 3, allowance: 10}, 1, 31, 0, 4, 0},
		{"plan spent exactly", aiMeter{used: 18, allowance: 10}, 2, 20, 0, 0, 0},
	}
	for _, c := range cases {
		got := c.m.spend(c.h)
		if got.used != c.used || got.extra != c.extra || got.over != c.over || got.left() != c.left {
			t.Errorf("%s: got used %d extra %d over %d left %d", c.name, got.used, got.extra, got.over, got.left())
		}
		// nothing is created or lost: what was spent is plan + top-up + grace
		fromPlan := min(c.h, max(0, 2*c.m.allowance-c.m.used))
		if (c.m.extra-got.extra)+(got.over-c.m.over)+fromPlan != c.h {
			t.Errorf("%s: halves do not add up", c.name)
		}
	}
}

func TestTrialAllowance(t *testing.T) {
	s := &Service{cfg: &config.Config{TrialAIReplies: 200}}
	if s.aiAllowance(1000, "trial") != 200 || s.aiAllowance(150, "trial") != 150 || s.aiAllowance(0, "trial") != 200 {
		t.Fatal("trial must be capped at the trial allowance")
	}
	if s.aiAllowance(1000, "active") != 1000 || s.aiAllowance(0, "active") != 0 {
		t.Fatal("paid plans keep their own allowance (0 = no cap)")
	}
	s.cfg.TrialAIReplies = 0
	if s.aiAllowance(1000, "trial") != 1000 {
		t.Fatal("TRIAL_AI_REPLIES=0 turns the trial cap off")
	}
}

func TestPacks(t *testing.T) {
	for _, code := range []string{"ai", "wa"} {
		p, ok := packFor(code)
		if !ok || p.Qty <= 0 || p.Price <= 0 {
			t.Fatalf("pack %s missing", code)
		}
	}
	if _, ok := packFor("free"); ok {
		t.Fatal("unknown pack accepted")
	}
	// a top-up reply must cost more than the plan's own (≈₹1.30 a reply to serve)
	ai, _ := packFor("ai")
	if ai.Price/ai.Qty < 130 {
		t.Fatalf("AI pack under cost: %d paise a reply", ai.Price/ai.Qty)
	}
	wa, _ := packFor("wa")
	if wa.Price/wa.Qty < 90 {
		t.Fatalf("WhatsApp pack under Meta's rate: %d paise a message", wa.Price/wa.Qty)
	}
}
