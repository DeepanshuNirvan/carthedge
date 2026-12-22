package admin

import "testing"

func TestCostPaise(t *testing.T) {
	p := aiPricing{UsdInr: 100}
	// gpt-4.1: 1M fresh in = $2, 1M out = $8
	if got := p.costPaise("gpt-4.1-2025-04-14", 1_000_000, 0, 1_000_000); got != 100000 {
		t.Fatalf("gpt-4.1: %d", got)
	}
	// half the input cached at $0.50
	if got := p.costPaise("gpt-4.1", 1_000_000, 500_000, 0); got != 12500 {
		t.Fatalf("cached: %d", got)
	}
	// gpt-4.1-mini must not be priced as gpt-4.1
	if got := p.costPaise("gpt-4.1-mini", 1_000_000, 0, 0); got != 4000 {
		t.Fatalf("mini: %d", got)
	}
	// gpt-5.1 falls under gpt-5 prices: $1.25 in, $0.125 cached
	if got := p.costPaise("gpt-5.1", 1_000_000, 1_000_000, 0); got != 1250 {
		t.Fatalf("gpt-5.1 cached: %d", got)
	}
	// cached can never exceed input, or go negative
	if p.costPaise("gpt-4.1", 100, 900, 0) != p.costPaise("gpt-4.1", 100, 100, 0) {
		t.Fatal("cached clamped")
	}
	// an override of two numbers prices cached input as fresh
	p.Models = map[string][]float64{"custom": {1, 2}}
	if got := p.costPaise("custom", 1_000_000, 1_000_000, 0); got != 10000 {
		t.Fatalf("override: %d", got)
	}
}
