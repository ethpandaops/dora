package utils

import (
	"strings"
	"testing"
)

func TestFormatUpgradeMarker(t *testing.T) {
	if got := FormatUpgradeMarker("", "", ""); got != "" {
		t.Fatalf("expected nothing without a marker, got %q", got)
	}

	window := UpgradeWindow{Lease: "ls-1", Host: "prysm-geth-1", URL: "https://upgradoor.example", Work: "image"}

	got := string(FormatUpgradeMarker(window.Marker()))
	for _, want := range []string{
		`href="https://upgradoor.example/#lease/ls-1"`,
		"a container upgrade on prysm-geth-1",
		"fa-code-merge",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}

	window = UpgradeWindow{Host: "teku-besu-1", URL: "https://upgradoor.example", Work: "reboot", Failed: true}

	got = string(FormatUpgradeMarker(window.Marker()))
	for _, want := range []string{
		`href="https://upgradoor.example/?host=teku-besu-1&amp;view=history"`,
		"a reboot on teku-besu-1 (the upgrade failed)",
		"fa-power-off",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}
