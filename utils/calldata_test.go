package utils

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestShouldSkipSignatureLookupPQSystemContracts(t *testing.T) {
	valPQAddr := common.HexToAddress("0x0000ec2ea08D4914025D922623cf84cb70008483")
	bldPQAddr := common.HexToAddress("0x0000eBafD56733A5b2788C2d394e92E9A00b8483")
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
