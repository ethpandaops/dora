package utils

import "testing"

func TestFormatEthWholeFromGwei(t *testing.T) {
	for gwei, want := range map[uint64]string{
		0:                "0 ETH",
		32000000000:      "32 ETH",
		2048000000000:    `2<span class="thousands-separator"></span>048 ETH`,
		1541933000000000: `1<span class="thousands-separator"></span>541<span class="thousands-separator"></span>933 ETH`,
		32500000000:      "32.5000 ETH",
	} {
		if got := string(FormatEthWholeFromGwei(gwei)); got != want {
			t.Errorf("FormatEthWholeFromGwei(%d) = %q, want %q", gwei, got, want)
		}
	}
}
