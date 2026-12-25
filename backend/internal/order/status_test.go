package order

import "testing"

func TestTransitions(t *testing.T) {
	allowed := [][2]string{
		{"new", "confirmed"}, {"new", "cancelled"},
		{"confirmed", "packed"}, {"confirmed", "shipped"}, {"packed", "shipped"},
		{"shipped", "delivered"}, {"shipped", "rto"},
	}
	for _, tr := range allowed {
		if !CanTransition(tr[0], tr[1]) {
			t.Fatalf("%s -> %s should be allowed", tr[0], tr[1])
		}
	}
	blocked := [][2]string{
		{"new", "delivered"}, {"delivered", "rto"}, {"rto", "delivered"},
		{"cancelled", "confirmed"}, {"shipped", "cancelled"}, {"delivered", "new"},
	}
	for _, tr := range blocked {
		if CanTransition(tr[0], tr[1]) {
			t.Fatalf("%s -> %s must be blocked", tr[0], tr[1])
		}
	}
}

// The courier, the packing slip and the buyer's page must all name the same cash.
func TestCodDue(t *testing.T) {
	for _, c := range []struct {
		method, payment string
		want            int
	}{
		{"prepaid", "pending", 0},
		{"cod", "pending", 30000},
		{"cod", "token_paid", 20100},
		{"cod", "refunded", 30000}, // the token was sent back, so all of it is due again
		{"cod", "paid", 0},
	} {
		o := Order{PaymentMethod: c.method, PaymentStatus: c.payment, Total: 30000, TokenAmount: 9900}
		if got := o.CodDue(); got != c.want {
			t.Errorf("%s, %s: due %d, want %d", c.method, c.payment, got, c.want)
		}
	}
}
