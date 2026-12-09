package handlers

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/types/models"
	"github.com/hashicorp/golang-lru/v2/expirable"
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

func TestProbeAddressCode(t *testing.T) {
	eoaAddr := common.HexToAddress("0x1111111111111111111111111111111111111111")
	targetAddr := common.HexToAddress("0xabcdef0123456789abcdef0123456789abcdef01")
	code7851 := append([]byte{0xef, 0x01, 0x01}, targetAddr.Bytes()...)

	t.Run("probes delegated EOA on default tab and caches across non-contract tabs", func(t *testing.T) {
		cache := expirable.NewLRU[common.Address, addressDelegationStatus](16, nil, time.Minute)
		calls := 0
		fetch := func(_ context.Context, _ common.Address) ([]byte, error) {
			calls++
			return code7851, nil
		}

		// First load on default transactions tab (even when DB IsContract=false).
		status, code, fetched := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", fetch)
		if calls != 1 || !fetched || !bytes.Equal(code, code7851) {
			t.Fatalf("first probe: calls=%d fetched=%v code=%x", calls, fetched, code)
		}
		pd := &models.AddressPageData{IsContract: false}
		applyDelegationStatus(pd, status)
		if !pd.IsDelegated || !pd.DelegationEcdsaRetired || !pd.IsContract || !bytes.Equal(pd.DelegationTarget, targetAddr.Bytes()) {
			t.Fatalf("unexpected pageData after delegation probe: %+v", pd)
		}

		// Mutating pageData.DelegationTarget must not corrupt the cached entry.
		pd.DelegationTarget[0] ^= 0xff

		// Subsequent non-contract tab reuses cached delegation status without RPC.
		status2, code2, fetched2 := probeAddressCode(context.Background(), cache, eoaAddr, "erc20", fetch)
		if calls != 1 || fetched2 || code2 != nil {
			t.Fatalf("cached probe: calls=%d fetched=%v code=%x", calls, fetched2, code2)
		}
		pd2 := &models.AddressPageData{IsContract: false}
		applyDelegationStatus(pd2, status2)
		if !pd2.IsDelegated || !pd2.DelegationEcdsaRetired || !bytes.Equal(pd2.DelegationTarget, targetAddr.Bytes()) {
			t.Fatalf("unexpected pageData from cache: %+v", pd2)
		}

		// Contract tab bypasses short-circuit to fetch full live bytecode.
		status3, code3, fetched3 := probeAddressCode(context.Background(), cache, eoaAddr, "contract", fetch)
		if calls != 2 || !fetched3 || !bytes.Equal(code3, code7851) || !status3.isDelegated {
			t.Fatalf("contract tab probe: calls=%d fetched=%v code=%x status=%+v", calls, fetched3, code3, status3)
		}
	})

	t.Run("plain EOA negative result is cached across non-contract tabs", func(t *testing.T) {
		cache := expirable.NewLRU[common.Address, addressDelegationStatus](16, nil, time.Minute)
		calls := 0
		fetch := func(_ context.Context, _ common.Address) ([]byte, error) {
			calls++
			return nil, nil
		}

		status, _, fetched := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", fetch)
		if calls != 1 || !fetched || status.isDelegated {
			t.Fatalf("first plain EOA probe: calls=%d fetched=%v status=%+v", calls, fetched, status)
		}

		status2, _, fetched2 := probeAddressCode(context.Background(), cache, eoaAddr, "nft", fetch)
		if calls != 1 || fetched2 || status2.isDelegated {
			t.Fatalf("cached plain EOA probe: calls=%d fetched=%v status=%+v", calls, fetched2, status2)
		}
	})

	t.Run("RPC error is not cached", func(t *testing.T) {
		cache := expirable.NewLRU[common.Address, addressDelegationStatus](16, nil, time.Minute)
		calls := 0
		fetch := func(_ context.Context, _ common.Address) ([]byte, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("rpc timeout")
			}
			return code7851, nil
		}

		status, _, fetched := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", fetch)
		if calls != 1 || fetched || status.isDelegated {
			t.Fatalf("failed probe: calls=%d fetched=%v status=%+v", calls, fetched, status)
		}

		status2, _, fetched2 := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", fetch)
		if calls != 2 || !fetched2 || !status2.isDelegated {
			t.Fatalf("retry after error: calls=%d fetched=%v status=%+v", calls, fetched2, status2)
		}
	})

	t.Run("nil fetcher degrades cleanly and still serves cached status", func(t *testing.T) {
		cache := expirable.NewLRU[common.Address, addressDelegationStatus](16, nil, time.Minute)
		status, code, fetched := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", nil)
		if fetched || code != nil || status.isDelegated {
			t.Fatalf("nil fetcher miss: fetched=%v code=%x status=%+v", fetched, code, status)
		}

		cache.Add(eoaAddr, delegationStatusFromCode(code7851))
		status2, _, fetched2 := probeAddressCode(context.Background(), cache, eoaAddr, "transactions", nil)
		if fetched2 || !status2.isDelegated || !status2.ecdsaDisabled {
			t.Fatalf("nil fetcher cache hit: fetched=%v status=%+v", fetched2, status2)
		}
	})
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
