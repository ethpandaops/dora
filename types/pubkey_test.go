package types

import (
	"bytes"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
)

func TestPubKeyForms(t *testing.T) {
	xmss := izar.XMSSPubKey{0xff, 0x01, 0x02}
	xmss[35] = 0x7a

	var stateKey all.PubKey

	copy(stateKey[:], xmss[:])

	key := PubKeyFromState(spec.DataVersionIzar, stateKey)
	if !key.IsXMSS() || key != PubKey(xmss.DepositPubKey()) {
		t.Fatalf("izar state key = %x, want the deposit form", key[:])
	}

	if key.StateKey() != stateKey || !bytes.Equal(key.Native(), xmss[:]) {
		t.Errorf("state key %x, native %x", key.StateKey(), key.Native())
	}

	for _, input := range [][]byte{xmss[:], key[:]} {
		parsed, ok := PubKeyFromBytes(input)
		if !ok || parsed != key {
			t.Errorf("parsing %d bytes = %x, %v", len(input), parsed[:], ok)
		}
	}

	if _, ok := PubKeyFromBytes(make([]byte, 20)); ok {
		t.Error("a 20 byte key was accepted")
	}

	bls := all.PubKey{0x8f, 0x11}

	blsKey := PubKeyFromState(spec.DataVersionGloas, bls)
	if blsKey.IsXMSS() || blsKey != PubKey(bls) || blsKey.StateKey() != bls || len(blsKey.Native()) != 48 {
		t.Errorf("bls key = %x", blsKey[:])
	}
}
