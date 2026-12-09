package handlers

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/dbtypes"
	"github.com/ethpandaops/dora/types/models"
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

func TestShouldProbeAddressCode(t *testing.T) {
	tests := []struct {
		name    string
		account *dbtypes.ElAccount
		tabView string
		want    bool
	}{
		{"plain EOA transactions tab", &dbtypes.ElAccount{ID: 1, IsContract: false}, "transactions", false},
		{"plain EOA erc20 tab", &dbtypes.ElAccount{ID: 1, IsContract: false}, "erc20", false},
		{"unknown address transactions tab", &dbtypes.ElAccount{ID: 0, IsContract: false}, "transactions", false},
		{"nil account transactions tab", nil, "transactions", false},
		{"contract account transactions tab", &dbtypes.ElAccount{ID: 2, IsContract: true}, "transactions", true},
		{"contract account contract tab", &dbtypes.ElAccount{ID: 2, IsContract: true}, "contract", true},
		{"plain EOA explicit contract tab", &dbtypes.ElAccount{ID: 1, IsContract: false}, "contract", true},
		{"nil account explicit contract tab", nil, "contract", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldProbeAddressCode(tc.account, tc.tabView); got != tc.want {
				t.Fatalf("shouldProbeAddressCode(%+v, %q) = %v, want %v", tc.account, tc.tabView, got, tc.want)
			}
		})
	}
}

func TestApplyDelegationCode(t *testing.T) {
	targetAddr := common.HexToAddress("0xabcdef0123456789abcdef0123456789abcdef01")

	t.Run("EIP-7851 sets delegated, target, retired, and IsContract", func(t *testing.T) {
		pd := &models.AddressPageData{}
		applyDelegationCode(pd, append([]byte{0xef, 0x01, 0x01}, targetAddr.Bytes()...))
		if !pd.IsDelegated || !pd.DelegationEcdsaRetired || !pd.IsContract {
			t.Fatalf("unexpected delegation flags: %+v", pd)
		}
		if !bytes.Equal(pd.DelegationTarget, targetAddr.Bytes()) {
			t.Fatalf("DelegationTarget = %x, want %x", pd.DelegationTarget, targetAddr.Bytes())
		}
	})

	t.Run("regular contract bytecode leaves delegation false", func(t *testing.T) {
		pd := &models.AddressPageData{IsContract: true}
		applyDelegationCode(pd, []byte{0x60, 0x80, 0x60, 0x40, 0x52})
		if pd.IsDelegated || pd.DelegationEcdsaRetired || len(pd.DelegationTarget) != 0 {
			t.Fatalf("expected non-delegated state, got %+v", pd)
		}
		if !pd.IsContract {
			t.Fatalf("expected IsContract to remain true")
		}
	})
}
