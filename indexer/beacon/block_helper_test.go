package beacon

import (
	"bytes"
	"testing"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
	"github.com/ethpandaops/go-eth2-client/spec/gloas"
	"github.com/ethpandaops/go-eth2-client/spec/heze"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/holiman/uint256"
	dynssz "github.com/pk910/dynamic-ssz"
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
	izarHeader := &all.SignedBeaconBlockHeader{Version: spec.DataVersionIzar, Message: message}

	for i := range phase0.SignatureLength {
		blsHeader.Signature[i] = byte(i + 1)
	}

	for i := range izarHeader.Signature {
		izarHeader.Signature[i] = byte(i%251 + 1)
	}

	for _, tc := range []struct {
		name        string
		header      *all.SignedBeaconBlockHeader
		wantVersion uint64
		wantSize    int
	}{
		{"bls", blsHeader, headerVersionBLS, signedHeaderSizeBLS},
		{"izar", izarHeader, headerVersionIzar, signedHeaderSizeIzar},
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

func TestSignedExecutionPayloadEnvelopeRoundTripsByVersion(t *testing.T) {
	ds := dynssz.GetGlobalDynSsz()

	var valPQ [80]byte
	valPQ[0], valPQ[63] = 0xaa, 0xbb
	var bldPQ [40]byte
	bldPQ[0], bldPQ[31] = 0xcc, 0xdd

	makeEnvelope := func(version spec.DataVersion) *all.SignedExecutionPayloadEnvelope {
		reqs := &all.ExecutionRequests{Version: version}
		if version == spec.DataVersionHeze {
			reqs.ValidatorPQRegistrations = []*heze.ValidatorPQRegistrationRequest{{
				SourceAddress:   bellatrix.ExecutionAddress{0x11},
				ValidatorPubkey: phase0.BLSPubKey{0x22},
				PQData:          valPQ,
			}}
			reqs.BuilderPQRegistrations = []*heze.BuilderPQRegistrationRequest{{
				SourceAddress: bellatrix.ExecutionAddress{0x33},
				BuilderPubkey: phase0.BLSPubKey{0x44},
				PQData:        bldPQ,
			}}
		}

		env := &all.SignedExecutionPayloadEnvelope{
			Version: version,
			Message: &all.ExecutionPayloadEnvelope{
				Version: version,
				Payload: &all.ExecutionPayload{
					Version:       version,
					BaseFeePerGas: uint256.NewInt(10),
					BlockNumber:   42,
					SlotNumber:    99,
					BlockHash:     phase0.Hash32{0x55},
				},
				ExecutionRequests:     reqs,
				BuilderIndex:          gloas.BuilderIndex(7),
				BeaconBlockRoot:       phase0.Root{0x66},
				ParentBeaconBlockRoot: phase0.Root{0x77},
			},
		}
		env.Signature[0] = 0x99
		return env
	}

	for _, version := range []spec.DataVersion{spec.DataVersionGloas, spec.DataVersionHeze} {
		for _, compress := range []bool{false, true} {
			env := makeEnvelope(version)
			storedVer, encoded, err := MarshalVersionedSignedExecutionPayloadEnvelopeSSZ(ds, env, compress)
			if err != nil {
				t.Fatalf("%v compress=%v marshal: %v", version, compress, err)
			}

			wantVer := uint64(version)
			if compress {
				wantVer |= compressionFlag
			}
			if storedVer != wantVer {
				t.Fatalf("%v compress=%v version = %#x, want %#x", version, compress, storedVer, wantVer)
			}

			restored, err := UnmarshalVersionedSignedExecutionPayloadEnvelopeSSZ(ds, storedVer, encoded)
			if err != nil {
				t.Fatalf("%v compress=%v unmarshal: %v", version, compress, err)
			}

			if restored.Version != version {
				t.Fatalf("%v compress=%v restored version = %v, want %v", version, compress, restored.Version, version)
			}

			if version == spec.DataVersionHeze {
				if len(restored.Message.ExecutionRequests.ValidatorPQRegistrations) != 1 ||
					restored.Message.ExecutionRequests.ValidatorPQRegistrations[0].PQData != valPQ {
					t.Fatalf("Heze validator PQ registration request lost in round-trip: %+v", restored.Message.ExecutionRequests.ValidatorPQRegistrations)
				}
				if len(restored.Message.ExecutionRequests.BuilderPQRegistrations) != 1 ||
					restored.Message.ExecutionRequests.BuilderPQRegistrations[0].PQData != bldPQ {
					t.Fatalf("Heze builder PQ registration request lost in round-trip: %+v", restored.Message.ExecutionRequests.BuilderPQRegistrations)
				}
			}
		}
	}
}

func TestHezeSignedBeaconBlockRoundTrip(t *testing.T) {
	ds := dynssz.GetGlobalDynSsz()
	var valPQ [80]byte
	valPQ[0] = 0xab
	var bldPQ [40]byte
	bldPQ[0] = 0xcd

	block := &all.SignedBeaconBlock{
		Version: spec.DataVersionHeze,
		Message: &all.BeaconBlock{
			Version:       spec.DataVersionHeze,
			Slot:          64,
			ProposerIndex: 3,
			Body: &all.BeaconBlockBody{
				Version: spec.DataVersionHeze,
				SignedExecutionPayloadBid: &all.SignedExecutionPayloadBid{
					Version: spec.DataVersionHeze,
					Message: &all.ExecutionPayloadBid{
						Version:      spec.DataVersionHeze,
						Slot:         64,
						BuilderIndex: 5,
						BlockHash:    phase0.Hash32{0xee},
					},
				},
				ParentExecutionRequests: &all.ExecutionRequests{
					Version: spec.DataVersionHeze,
					ValidatorPQRegistrations: []*heze.ValidatorPQRegistrationRequest{{
						SourceAddress:   bellatrix.ExecutionAddress{0x01},
						ValidatorPubkey: phase0.BLSPubKey{0x02},
						PQData:          valPQ,
					}},
					BuilderPQRegistrations: []*heze.BuilderPQRegistrationRequest{{
						SourceAddress: bellatrix.ExecutionAddress{0x03},
						BuilderPubkey: phase0.BLSPubKey{0x04},
						PQData:        bldPQ,
					}},
				},
			},
		},
	}

	ver, ssz, err := MarshalSignedBeaconBlockSSZ(ds, block, true, true)
	if err != nil {
		t.Fatalf("marshal heze block: %v", err)
	}

	restored, err := UnmarshalSignedBeaconBlockSSZ(ds, ver, ssz)
	if err != nil {
		t.Fatalf("unmarshal heze block: %v", err)
	}

	if restored.Version != spec.DataVersionHeze {
		t.Fatalf("restored version = %v, want heze", restored.Version)
	}
	if restored.Message.Body.SignedExecutionPayloadBid.Message.BlockHash != (phase0.Hash32{0xee}) {
		t.Fatalf("restored bid block hash mismatch")
	}
	if len(restored.Message.Body.ParentExecutionRequests.ValidatorPQRegistrations) != 1 ||
		len(restored.Message.Body.ParentExecutionRequests.BuilderPQRegistrations) != 1 {
		t.Fatalf("restored Heze parent execution requests missing PQ registrations")
	}
}
