package utils

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestShouldSkipSignatureLookupPQSystemContracts(t *testing.T) {
	valPQAddr := common.HexToAddress("0x0000A087e18201ADFAb5f03b33Cb571F7E158344")
	bldPQAddr := common.HexToAddress("0x00001d225e8c1148b8f9C412a514727f9808ee20")
	depositAddr := common.HexToAddress("0x00000000219ab540356cBB839Cbe05303d7705Fa")
	normalAddr := common.HexToAddress("0x1111111111111111111111111111111111111111")

	sysContracts := map[common.Address]string{
		valPQAddr:   "Validator PQ Registration (EIP-8483)",
		bldPQAddr:   "Builder PQ Registration (EIP-8483)",
		depositAddr: "Deposit Contract",
	}

	skip, name := ShouldSkipSignatureLookup(valPQAddr.Bytes(), false, sysContracts)
	if !skip || name != "Validator PQ Registration (EIP-8483)" {
		t.Fatalf("validator PQ contract: got (%v, %q), want (true, %q)", skip, name, "Validator PQ Registration (EIP-8483)")
	}

	skip, name = ShouldSkipSignatureLookup(bldPQAddr.Bytes(), false, sysContracts)
	if !skip || name != "Builder PQ Registration (EIP-8483)" {
		t.Fatalf("builder PQ contract: got (%v, %q), want (true, %q)", skip, name, "Builder PQ Registration (EIP-8483)")
	}

	// Deposit contract uses standard ABI selectors and must NOT skip signature lookup.
	if skip, _ := ShouldSkipSignatureLookup(depositAddr.Bytes(), false, sysContracts); skip {
		t.Fatalf("deposit contract should not skip signature lookup")
	}

	// Regular contract addresses must not skip signature lookup.
	if skip, _ := ShouldSkipSignatureLookup(normalAddr.Bytes(), false, sysContracts); skip {
		t.Fatalf("normal contract should not skip signature lookup")
	}
}

func TestDecodePQRegistrationInput(t *testing.T) {
	pubkey := bytes.Repeat([]byte{0xaa}, 48)
	pqPubkey := bytes.Repeat([]byte{0xbb}, 40)
	vrfRoot := bytes.Repeat([]byte{0xcc}, 40)
	target := bytes.Repeat([]byte{0xdd}, 48)
	signature := bytes.Repeat([]byte{0xee}, 2264)

	pubkeyHex := "0x" + string(bytes.Repeat([]byte("aa"), 48))
	pqPubkeyHex := "0x" + string(bytes.Repeat([]byte("bb"), 40))
	vrfRootHex := "0x" + string(bytes.Repeat([]byte("cc"), 40))
	targetHex := "0x" + string(bytes.Repeat([]byte("dd"), 48))

	concat := func(parts ...[]byte) []byte {
		return bytes.Join(parts, nil)
	}

	tests := []struct {
		name    string
		builder bool
		input   []byte
		want    []DecodedCalldataParam
	}{
		{
			name:  "validator registration with sweep threshold",
			input: concat(pubkey, pqPubkey, vrfRoot, []byte{0x00, 0x08}, signature),
			want: []DecodedCalldataParam{
				{Name: "request_kind", Type: "string", Value: "Validator PQ registration"},
				{Name: "validator_pubkey", Type: "bytes48", Value: pubkeyHex},
				{Name: "pq_pubkey", Type: "bytes40", Value: pqPubkeyHex},
				{Name: "vrf_root", Type: "bytes40", Value: vrfRootHex},
				{Name: "sweep_threshold", Type: "uint16", Value: "2048 ETH"},
				{Name: "signature_size", Type: "uint", Value: "2264 bytes"},
			},
		},
		{
			name:  "validator registration without sweep threshold",
			input: concat(pubkey, pqPubkey, vrfRoot, []byte{0x00, 0x00}, signature),
			want: []DecodedCalldataParam{
				{Name: "request_kind", Type: "string", Value: "Validator PQ registration"},
				{Name: "validator_pubkey", Type: "bytes48", Value: pubkeyHex},
				{Name: "pq_pubkey", Type: "bytes40", Value: pqPubkeyHex},
				{Name: "vrf_root", Type: "bytes40", Value: vrfRootHex},
				{Name: "signature_size", Type: "uint", Value: "2264 bytes"},
			},
		},
		{
			name:  "validator consolidation registration",
			input: concat(pubkey, make([]byte, 32), target),
			want: []DecodedCalldataParam{
				{Name: "request_kind", Type: "string", Value: "PQ consolidation registration"},
				{Name: "validator_pubkey", Type: "bytes48", Value: pubkeyHex},
				{Name: "target_pubkey", Type: "bytes48", Value: targetHex},
			},
		},
		{
			name:  "validator consolidation registration with non-zero prefix",
			input: concat(pubkey, bytes.Repeat([]byte{0x01}, 32), target),
		},
		{
			name:  "validator registration too short",
			input: concat(pubkey, pqPubkey, vrfRoot, []byte{0x00, 0x08}, signature[:2263]),
		},
		{
			name:  "validator registration too long",
			input: concat(pubkey, pqPubkey, vrfRoot, []byte{0x00, 0x08}, signature, []byte{0x00}),
		},
		{
			name:  "validator contract with builder length",
			input: concat(pubkey, pqPubkey, signature),
		},
		{
			name: "validator fee getter",
		},
		{
			name:    "builder registration",
			builder: true,
			input:   concat(pubkey, pqPubkey, signature),
			want: []DecodedCalldataParam{
				{Name: "request_kind", Type: "string", Value: "Builder PQ registration"},
				{Name: "builder_pubkey", Type: "bytes48", Value: pubkeyHex},
				{Name: "pq_pubkey", Type: "bytes40", Value: pqPubkeyHex},
				{Name: "signature_size", Type: "uint", Value: "2264 bytes"},
			},
		},
		{
			name:    "builder registration too short",
			builder: true,
			input:   concat(pubkey, pqPubkey, signature[:2263]),
		},
		{
			name:    "builder contract with validator length",
			builder: true,
			input:   concat(pubkey, pqPubkey, vrfRoot, []byte{0x00, 0x08}, signature),
		},
		{
			name:    "builder contract with consolidation length",
			builder: true,
			input:   concat(pubkey, make([]byte, 32), target),
		},
		{
			name:    "builder fee getter",
			builder: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []*DecodedCalldataParam
			if tt.builder {
				got = DecodeBuilderPQRegistrationInput(tt.input)
			} else {
				got = DecodeValidatorPQRegistrationInput(tt.input)
			}

			if len(got) != len(tt.want) {
				t.Fatalf("got %d params, want %d", len(got), len(tt.want))
			}

			for i, want := range tt.want {
				if *got[i] != want {
					t.Errorf("param %d: got %+v, want %+v", i, *got[i], want)
				}
			}
		})
	}
}
