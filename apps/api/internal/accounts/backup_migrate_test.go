package accounts

import (
	"strings"
	"testing"
)

func TestMailHashCost(t *testing.T) {
	for cost, want := range map[string]bool{"04": true, "10": true, "12": true, "03": false, "13": false, "31": false} {
		if got := mailHashRe.MatchString("$2a$" + cost + "$" + strings.Repeat("a", 53)); got != want {
			t.Errorf("cost %s: %v", cost, got)
		}
	}
	if h, err := hashMailPassword("MailPass12345"); err != nil || !mailHashRe.MatchString(h) {
		t.Errorf("own hash rejected: %q %v", h, err)
	}
}
