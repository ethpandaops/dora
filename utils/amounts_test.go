package utils

import (
	"math"
	"testing"
)

func TestEthToGwei(t *testing.T) {
	tests := []struct{ eth, want uint64 }{
		{0, 0},
		{1, 1_000_000_000},
		{32, 32_000_000_000},
		{9_223_372_036, 9_223_372_036_000_000_000},
		{9_223_372_037, math.MaxInt64},  // exceeds int64
		{32_000_000_000, math.MaxInt64}, // wraps around in uint64
		{math.MaxUint64, math.MaxInt64},
	}

	for _, tt := range tests {
		if got := EthToGwei(tt.eth); got != tt.want {
			t.Errorf("EthToGwei(%d) = %d, want %d", tt.eth, got, tt.want)
		}
	}
}
