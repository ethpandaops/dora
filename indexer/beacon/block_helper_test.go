package beacon

import (
	"bytes"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

func TestSignedHeaderRoundTripsInBothEncodings(t *testing.T) {
	message := &phase0.BeaconBlockHeader{
		Slot:          1234,
		ProposerIndex: 56,
		ParentRoot:    phase0.Root{0x01},
		StateRoot:     phase0.Root{0x02},
		BodyRoot:      phase0.Root{0x03},
	}

	blsHeader := &all.SignedBeaconBlockHeader{Version: spec.DataVersionGloas, Message: message}
	pqHeader := &all.SignedBeaconBlockHeader{Version: spec.DataVersionPQ, Message: message}

	for i := range phase0.SignatureLength {
		blsHeader.Signature[i] = byte(i + 1)
	}

	for i := range pqHeader.Signature {
		pqHeader.Signature[i] = byte(i%251 + 1)
	}

	for _, tc := range []struct {
		name        string
		header      *all.SignedBeaconBlockHeader
		wantVersion uint64
		wantSize    int
	}{
		{"bls", blsHeader, headerVersionBLS, signedHeaderSizeBLS},
		{"pq", pqHeader, headerVersionPQ, signedHeaderSizePQ},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version, ssz, err := MarshalSignedBeaconBlockHeaderSSZ(tc.header)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			if version != tc.wantVersion || len(ssz) != tc.wantSize {
				t.Fatalf("version %d, %d bytes, want version %d, %d bytes", version, len(ssz), tc.wantVersion, tc.wantSize)
			}

			restored, err := UnmarshalSignedBeaconBlockHeaderSSZ(ssz)
			if err != nil {
				t.Fatalf("unmarshal: %v", err)
			}

			if *restored.Message != *message {
				t.Errorf("message = %+v, want %+v", restored.Message, message)
			}

			if restored.Signature != tc.header.Signature {
				t.Error("signature did not survive the round trip")
			}

			againVersion, againSSZ, err := MarshalSignedBeaconBlockHeaderSSZ(restored)
			if err != nil {
				t.Fatalf("marshal restored: %v", err)
			}

			if againVersion != version || !bytes.Equal(againSSZ, ssz) {
				t.Error("restored header does not marshal back to what was stored")
			}
		})
	}

	// BLS encoding matches phase0.SignedBeaconBlockHeader.
	_, ssz, err := MarshalSignedBeaconBlockHeaderSSZ(blsHeader)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	legacy := &phase0.SignedBeaconBlockHeader{Message: message}
	copy(legacy.Signature[:], blsHeader.Signature[:])

	legacySSZ, err := legacy.MarshalSSZ()
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}

	if !bytes.Equal(ssz, legacySSZ) {
		t.Error("BLS header encoding differs from the phase0 container")
	}

	if _, err := UnmarshalSignedBeaconBlockHeaderSSZ(ssz[:len(ssz)-1]); err == nil {
		t.Error("a header of an unknown size was accepted")
	}
}
