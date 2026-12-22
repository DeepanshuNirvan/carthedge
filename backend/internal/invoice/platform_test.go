package invoice

import "testing"

func TestInvoiceLines(t *testing.T) {
	name := func(string) string { return "Growth" }
	parts := []ChargeLine{{"CartHedge Growth plan, 30 days", 165082}, {"Own WhatsApp number, 30 days", 70682}, {"3 orders above the plan quota", 708}}
	got := invoiceLines(parts, 236472, "growth", name, "998314", 18)
	if len(got) != 3 || got[1].Gross != 70682 || got[2].Description != "3 orders above the plan quota" {
		t.Fatalf("itemised lines: %+v", got)
	}
	// parts that do not add up to what was paid never reach the invoice
	got = invoiceLines(parts, 236000, "growth", name, "998314", 18)
	if len(got) != 1 || got[0].Gross != 236000 || got[0].Description != "CartHedge Growth plan, 30 days" {
		t.Fatalf("mismatch fallback: %+v", got)
	}
	// a payment from before itemised notes
	if got = invoiceLines(nil, 49900, "starter", name, "998314", 0); len(got) != 1 || got[0].Gross != 49900 {
		t.Fatalf("legacy: %+v", got)
	}
}
