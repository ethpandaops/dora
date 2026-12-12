package utils

import (
	"bytes"
	"testing"
)

func TestParsePubKeyFilter(t *testing.T) {
	xmss := bytes.Repeat([]byte{0xab}, 36)
	stored := append(make([]byte, 12), xmss...)
	bls := bytes.Repeat([]byte{0x8f}, 48)

	for _, tc := range []struct {
		name  string
		input string
		want  []byte
	}{
		{"xmss key", "0x" + FormatPubKey(stored), stored},
		{"stored xmss key", "0x000000000000000000000000000000ab", []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xab}},
		{"bls key", "0x" + FormatPubKey(bls), bls},
		{"prefix", "0xabcd", []byte{0xab, 0xcd}},
		{"empty", "", nil},
	} {
		if got := ParsePubKeyFilter(tc.input); !bytes.Equal(got, tc.want) {
			t.Errorf("%s: got %x, want %x", tc.name, got, tc.want)
		}
	}

	if FormatPubKey(stored) != FormatPubKey(xmss) {
		t.Errorf("stored xmss key printed as %s", FormatPubKey(stored))
	}
}
