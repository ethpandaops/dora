package utils

import (
	"strings"
	"testing"
)

func TestFormatUpgradeWindow(t *testing.T) {
	defer func() { UpgradeWindowLookup = nil }()

	if got := FormatUpgradeWindow(1, 1); got != "" {
		t.Fatalf("expected nothing without a lookup, got %q", got)
	}

	UpgradeWindowLookup = func(slot, proposer uint64) *UpgradeWindow {
		if slot != 10 {
			return nil
		}
		return &UpgradeWindow{Host: "prysm-geth-1", URL: "https://upgradoor.example", Work: "image"}
	}

	if got := FormatUpgradeWindow(11, 1); got != "" {
		t.Fatalf("expected nothing outside a window, got %q", got)
	}

	got := string(FormatUpgradeWindow(10, 1))
	for _, want := range []string{
		`href="https://upgradoor.example/?host=prysm-geth-1&amp;view=history"`,
		"a container upgrade on prysm-geth-1",
		"fa-wrench",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}
