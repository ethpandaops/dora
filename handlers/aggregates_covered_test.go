package handlers

import (
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestCoveredBefore(t *testing.T) {
	committee := []phase0.ValidatorIndex{10, 11, 12, 13}
	arrivals := map[phase0.ValidatorIndex]uint32{10: 900, 11: 1000, 12: 5100, 13: 8900}
	first := []receivedAggregate{{seenMs: 7400, members: []bool{true, true, false, false}}}

	cases := []struct {
		name     string
		received []receivedAggregate
		arrivals map[phase0.ValidatorIndex]uint32
		cutoffMs uint32
		sendMs   uint32
		want     bool
	}{
		{"late attester after every cutoff does not count", first, map[phase0.ValidatorIndex]uint32{10: 900, 11: 1000, 13: 8900}, 6600, 9000, true},
		{"attester before the cutoff is missing", first, arrivals, 5400, 7800, false},
		{"attester only after this cutoff", first, map[phase0.ValidatorIndex]uint32{10: 900, 11: 1000, 12: 5500, 13: 8900}, 5400, 7800, true},
		{"aggregate received after the send time", []receivedAggregate{{seenMs: 8000, members: []bool{true, true, false, false}}}, arrivals, 4800, 7800, false},
		{"no arrival data needs every member", first, nil, 6600, 9000, false},
		{"nothing received", nil, arrivals, 4800, 7200, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := coveredBefore(tc.received, committee, tc.arrivals, tc.cutoffMs, tc.sendMs, true); got != tc.want {
				t.Fatalf("coveredBefore = %v, want %v", got, tc.want)
			}
		})
	}
}
