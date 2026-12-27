package server

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// public are the /api/v1 routes anyone may call: what a visitor, a buyer or
// Meta needs before there is a login. Everything else says who may use it.
var public = []string{
	"GET /api/v1/auth/store-code", "POST /api/v1/auth/signup/otp", "POST /api/v1/auth/signup/otp/verify",
	"POST /api/v1/auth/register", "POST /api/v1/auth/login", "POST /api/v1/auth/refresh", "POST /api/v1/auth/logout",
	"POST /api/v1/auth/forgot-password", "POST /api/v1/auth/reset-password",
	"GET /api/v1/join", "POST /api/v1/join", "GET /api/v1/marketing/{token}", "POST /api/v1/marketing/{token}", "GET /api/v1/plans", "GET /api/v1/site", "POST /api/v1/contact",
	"POST /api/v1/admin/login",
}

var (
	routeLine = regexp.MustCompile(`(?m)^\s*handle\("((?:GET|POST|PUT|PATCH|DELETE) /api/v1/[^"]*)", (.*)$`)
	guard     = regexp.MustCompile(`\b(can\(|owner\b|admin\b|anyone\b|adminAuthed\b)`)
)

// A route added without saying who may use it, or a change the activity log
// has no name for, fails here.
func TestEveryRouteIsGuarded(t *testing.T) {
	src, err := os.ReadFile("router.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := routeLine.FindAllStringSubmatch(string(src), -1)
	if len(routes) < 100 {
		t.Fatalf("read only %d routes from router.go", len(routes))
	}
	seen := map[string]bool{}
	for _, m := range routes {
		pattern, rest := m[1], m[2]
		seen[pattern] = true
		guarded := guard.MatchString(rest)
		if open := slices.Contains(public, pattern); open == guarded {
			t.Errorf("%s: public %v, guarded %v", pattern, open, guarded)
		}
		if !guarded || strings.Contains(rest, "adminAuthed") || strings.HasPrefix(pattern, "GET ") {
			continue
		}
		if actions[pattern] == "" && !quiet[pattern] {
			t.Errorf("%s changes something but has no name in actions.go", pattern)
		}
	}
	words, err := os.ReadFile("../../../frontend/src/strings/activity.ts")
	if err != nil {
		t.Fatal(err)
	}
	for pattern, name := range actions {
		if !seen[pattern] {
			t.Errorf("actions.go names %s, which is no route", pattern)
		}
		if !strings.Contains(string(words), "'"+name+"'") {
			t.Errorf("activity.ts has no words for %s", name)
		}
	}
}
