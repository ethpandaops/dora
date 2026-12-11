package utils

import (
	"bytes"
	"testing"
)

func TestParseDelegationCode(t *testing.T) {
	target := bytes.Repeat([]byte{0x12}, 20)

	tests := []struct {
		name         string
		code         []byte
		ok           bool
		ecdsaRetired bool
	}{
		{"eip7702", append([]byte{0xef, 0x01, 0x00}, target...), true, false},
		{"eip7851", append([]byte{0xef, 0x01, 0x01}, target...), true, true},
		{"empty", nil, false, false},
		{"too short", []byte{0xef, 0x01, 0x00, 0xaa}, false, false},
		{"too long", append(append([]byte{0xef, 0x01, 0x00}, target...), 0x00), false, false},
		{"unknown version", append([]byte{0xef, 0x01, 0x02}, target...), false, false},
		{"contract code", append([]byte{0x60, 0x80, 0x60}, target...), false, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotTarget, ecdsaRetired, ok := ParseDelegationCode(test.code)
			if ok != test.ok || ecdsaRetired != test.ecdsaRetired {
				t.Fatalf("got ok=%v ecdsaRetired=%v, want ok=%v ecdsaRetired=%v", ok, ecdsaRetired, test.ok, test.ecdsaRetired)
			}

			if test.ok && !bytes.Equal(gotTarget, target) {
				t.Fatalf("got target %x, want %x", gotTarget, target)
			}
		})
	}
}
