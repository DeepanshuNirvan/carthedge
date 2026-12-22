package messaging

import (
	"errors"
	"strings"
	"testing"

	"carthedge/internal/notify"
)

func TestOfferParam(t *testing.T) {
	if got := offerParam("New drop!\n\nFlat 20%   off\ttill Sunday", 100); got != "New drop! Flat 20% off till Sunday" {
		t.Fatalf("flatten: %q", got)
	}
	long := strings.Repeat("ab ", 500)
	if got := []rune(offerParam(long, notify.MaxOfferText)); len(got) != notify.MaxOfferText || got[len(got)-1] != '…' {
		t.Fatalf("cut: %d runes", len(got))
	}
	if offerParam(" \n ", 10) != "-" {
		t.Fatal("an empty parameter is refused by Meta")
	}
	// the template body itself must not start or end on a variable
	if strings.HasPrefix(offerBody, "{{") || strings.HasSuffix(offerBody, "}}") || len(offerBody) > 1024 {
		t.Fatal("template body Meta would refuse")
	}
}

func TestTemplateErr(t *testing.T) {
	for status, want := range map[string]error{
		"APPROVED": nil, "PENDING": notify.ErrOfferTemplateWait, "": notify.ErrOfferTemplateWait,
		"IN_APPEAL": notify.ErrOfferTemplateWait, "REJECTED": notify.ErrOfferTemplateOff,
		"PAUSED": notify.ErrOfferTemplateOff, "DISABLED": notify.ErrOfferTemplateOff,
	} {
		if got := templateErr(status); !errors.Is(got, want) && got != want {
			t.Errorf("%s: %v", status, got)
		}
	}
}
