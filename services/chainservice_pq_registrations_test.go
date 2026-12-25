package services

import (
	"testing"

	"github.com/ethpandaops/dora/dbtypes"
)

func TestPQRegistrationMatchesFilter(t *testing.T) {
	owner := uint64(7)
	consolidationData := make([]byte, 80)
	consolidationData[40] = 0x80

	target, otherIndex, zeroIndex := uint64(0), uint64(9), uint64(0)

	registration := &dbtypes.PQRegistration{
		TargetIndex:   &target,
		SourceAddress: []byte{0xaa},
		PublicKey:     []byte{0x80, 0x01},
		OwnerIndex:    &owner,
		PQData:        consolidationData,
		Result:        dbtypes.PQRegistrationResultRegistered,
	}
	unowned := &dbtypes.PQRegistration{PublicKey: []byte{0x80, 0x02}, PQData: []byte{0x11}}

	bs := &ChainService{}

	for _, tc := range []struct {
		name         string
		registration *dbtypes.PQRegistration
		filter       *dbtypes.PQRegistrationFilter
		matches      bool
	}{
		{"no filter", registration, &dbtypes.PQRegistrationFilter{}, true},
		{"index range", registration, &dbtypes.PQRegistrationFilter{MinIndex: 7, MaxIndex: 7}, true},
		{"index below range", registration, &dbtypes.PQRegistrationFilter{MinIndex: 8}, false},
		{"index range without owner", unowned, &dbtypes.PQRegistrationFilter{MinIndex: 1}, false},
		{"source address", registration, &dbtypes.PQRegistrationFilter{SourceAddress: []byte{0xaa}}, true},
		{"other source address", registration, &dbtypes.PQRegistrationFilter{SourceAddress: []byte{0xbb}}, false},
		{"public key", registration, &dbtypes.PQRegistrationFilter{PublicKey: []byte{0x80, 0x01}}, true},
		{"other public key", unowned, &dbtypes.PQRegistrationFilter{PublicKey: []byte{0x80, 0x01}}, false},
		{"consolidation target", registration, &dbtypes.PQRegistrationFilter{PQData: consolidationData}, true},
		{"other consolidation target", unowned, &dbtypes.PQRegistrationFilter{PQData: consolidationData}, false},
		{"owner index", registration, &dbtypes.PQRegistrationFilter{OwnerIndex: &owner}, true},
		{"other owner index", registration, &dbtypes.PQRegistrationFilter{OwnerIndex: &otherIndex}, false},
		{"owner index zero without owner", unowned, &dbtypes.PQRegistrationFilter{OwnerIndex: &zeroIndex}, false},
		{"target index zero", registration, &dbtypes.PQRegistrationFilter{TargetIndex: &zeroIndex}, true},
		{"other target index", registration, &dbtypes.PQRegistrationFilter{TargetIndex: &otherIndex}, false},
		{"target index without target", unowned, &dbtypes.PQRegistrationFilter{TargetIndex: &zeroIndex}, false},
		{"result", registration, &dbtypes.PQRegistrationFilter{Results: []uint8{dbtypes.PQRegistrationResultRegistered}}, true},
		{"other result", registration, &dbtypes.PQRegistrationFilter{Results: []uint8{dbtypes.PQRegistrationResultExited}}, false},
	} {
		if matches := bs.pqRegistrationMatchesFilter(tc.registration, tc.filter); matches != tc.matches {
			t.Errorf("%s: matches = %v, want %v", tc.name, matches, tc.matches)
		}
	}
}
