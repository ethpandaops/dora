package handlers

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestParseDelegationCode(t *testing.T) {
	targetAddr := common.HexToAddress("0x1234567890abcdef1234567890abcdef12345678")

	// EIP-7702 delegation indicator: 0xef0100 + 20B target.
	code7702 := append([]byte{0xef, 0x01, 0x00}, targetAddr.Bytes()...)
	gotTarget, ecdsaDisabled, ok := parseDelegationCode(code7702)
	if !ok {
		t.Fatalf("expected EIP-7702 code to parse as delegation")
	}
	if ecdsaDisabled {
		t.Fatalf("expected EIP-7702 delegation to keep ECDSA enabled")
	}
	if !bytes.Equal(gotTarget, targetAddr.Bytes()) {
		t.Fatalf("EIP-7702 target = %x, want %x", gotTarget, targetAddr.Bytes())
	}

	// EIP-7851 delegation indicator: 0xef0101 + 20B target (ECDSA retired).
	code7851 := append([]byte{0xef, 0x01, 0x01}, targetAddr.Bytes()...)
	gotTarget, ecdsaDisabled, ok = parseDelegationCode(code7851)
	if !ok {
		t.Fatalf("expected EIP-7851 code to parse as delegation")
	}
	if !ecdsaDisabled {
		t.Fatalf("expected EIP-7851 delegation to report ECDSA disabled")
	}
	if !bytes.Equal(gotTarget, targetAddr.Bytes()) {
		t.Fatalf("EIP-7851 target = %x, want %x", gotTarget, targetAddr.Bytes())
	}

	// Non-delegation cases must return ok=false.
	nonDelegationCases := []struct {
		name string
		code []byte
	}{
		{"empty", nil},
		{"too short", []byte{0xef, 0x01, 0x00, 0xaa}},
		{"too long", append(append([]byte{0xef, 0x01, 0x00}, targetAddr.Bytes()...), 0x00)},
		{"unknown version byte", append([]byte{0xef, 0x01, 0x02}, targetAddr.Bytes()...)},
		{"regular contract bytecode", append([]byte{0x60, 0x80, 0x60}, targetAddr.Bytes()...)},
	}
	for _, tc := range nonDelegationCases {
		t.Run(tc.name, func(t *testing.T) {
			if target, disabled, ok := parseDelegationCode(tc.code); ok || target != nil || disabled {
				t.Fatalf("parseDelegationCode(%s) = (%x, %v, %v), want (nil, false, false)", tc.name, target, disabled, ok)
			}
		})
	}
}
