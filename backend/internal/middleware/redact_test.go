package middleware

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	const doc = `{"orders":[{"total":154900,"customerPhone":"9876543210","paymentRef":"9876543210"}],` +
		`"contactId":"919876543210","customers":[{"totalSpent":500,"name":"A"}],"monthRevenue":900,"resellerPrice":100,"big":12345678901234567}`
	for _, c := range []struct {
		name        string
		p           *Person
		has, hasNot []string
	}{
		{"owner", &Person{Role: "owner"}, []string{"9876543210", "totalSpent", "monthRevenue", "resellerPrice"}, nil},
		{"packer", &Person{StaffID: "s", Role: "packer", Perms: []string{"orders"}},
			[]string{`"customerPhone":"9876543210"`, `"total":154900`, "12345678901234567"}, []string{"totalSpent", "monthRevenue", "resellerPrice"}},
		{"packer, numbers hidden", &Person{StaffID: "s", Role: "packer", Perms: []string{"orders"}, HidePhones: true},
			[]string{`"paymentRef":"9876543210"`, `"customerPhone":"98••••••10"`, `"contactId":"9198••••••10"`}, []string{"totalSpent"}},
		{"accountant", &Person{StaffID: "s", Role: "accountant", Perms: []string{"sales", "invoices"}},
			[]string{"totalSpent", "monthRevenue"}, []string{"resellerPrice"}},
	} {
		got := string(c.p.Redact([]byte(doc)))
		for _, s := range c.has {
			if !strings.Contains(got, s) {
				t.Errorf("%s: %s is missing from %s", c.name, s, got)
			}
		}
		for _, s := range c.hasNot {
			if strings.Contains(got, s) {
				t.Errorf("%s: %s was sent: %s", c.name, s, got)
			}
		}
	}
	if got := string((&Person{StaffID: "s", HidePhones: true}).Redact([]byte(`{"broken`))); got != `{}` {
		t.Errorf("an unreadable answer went out as %s", got)
	}
}
