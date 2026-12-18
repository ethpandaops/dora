package utils

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestShouldSkipSignatureLookupPQSystemContracts(t *testing.T) {
	valPQAddr := common.HexToAddress("0x8874C93c00294137fc7f76089058d1cdf40A8483")
	bldPQAddr := common.HexToAddress("0xB02e5E352e1aBbD14eBB6968110CAc90270b8483")
	verPQAddr := common.HexToAddress("0x0435CdB9d078c10dD7bf49838f916C1A260c8483")
	depositAddr := common.HexToAddress("0x00000000219ab540356cBB839Cbe05303d7705Fa")
	normalAddr := common.HexToAddress("0x1111111111111111111111111111111111111111")

	sysContracts := map[common.Address]string{
		valPQAddr:   "Validator PQ Registration (EIP-8483)",
		bldPQAddr:   "Builder PQ Registration (EIP-8483)",
		verPQAddr:   "leanXMSS Verifier (EIP-8483)",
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

	skip, name = ShouldSkipSignatureLookup(verPQAddr.Bytes(), false, sysContracts)
	if !skip || name != "leanXMSS Verifier (EIP-8483)" {
		t.Fatalf("leanXMSS verifier contract: got (%v, %q), want (true, %q)", skip, name, "leanXMSS Verifier (EIP-8483)")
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
