package execution

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/clients/execution/rpc"
)

func TestPQRegistrationSystemContractDefaultsAndEthConfigOverride(t *testing.T) {
	wantDefaultVal := common.HexToAddress("0x8874C93c00294137fc7f76089058d1cdf40A8483")
	wantDefaultBld := common.HexToAddress("0xB02e5E352e1aBbD14eBB6968110CAc90270b8483")
	wantDefaultVer := common.HexToAddress("0x0435CdB9d078c10dD7bf49838f916C1A260c8483")

	cs := newChainState()
	if got := cs.GetSystemContractAddress(rpc.ValidatorPQRegistrationRequestContract); got != wantDefaultVal {
		t.Fatalf("default validator PQ contract = %s, want %s", got.Hex(), wantDefaultVal.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.BuilderPQRegistrationRequestContract); got != wantDefaultBld {
		t.Fatalf("default builder PQ contract = %s, want %s", got.Hex(), wantDefaultBld.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.LeanXMSSVerifierContract); got != wantDefaultVer {
		t.Fatalf("default leanXMSS verifier contract = %s, want %s", got.Hex(), wantDefaultVer.Hex())
	}

	// Verify JSON unmarshaling of eth_config systemContracts overrides the defaults.
	raw := `{
		"current": {
			"activationTime": 1700000000,
			"chainId": "0x1",
			"forkId": "0xdeadbeef",
			"systemContracts": {
				"VALIDATOR_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008483",
				"BUILDER_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008484",
				"LEANXMSS_VERIFIER_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008485"
			}
		}
	}`
	var cfg rpc.EthConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal EthConfig: %v", err)
	}
	if _, err := cs.SetClientConfig(&cfg); err != nil {
		t.Fatalf("SetClientConfig: %v", err)
	}

	wantOverrideVal := common.HexToAddress("0x0000000000000000000000000000000000008483")
	wantOverrideBld := common.HexToAddress("0x0000000000000000000000000000000000008484")
	wantOverrideVer := common.HexToAddress("0x0000000000000000000000000000000000008485")
	if got := cs.GetSystemContractAddress(rpc.ValidatorPQRegistrationRequestContract); got != wantOverrideVal {
		t.Fatalf("overridden validator PQ contract = %s, want %s", got.Hex(), wantOverrideVal.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.BuilderPQRegistrationRequestContract); got != wantOverrideBld {
		t.Fatalf("overridden builder PQ contract = %s, want %s", got.Hex(), wantOverrideBld.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.LeanXMSSVerifierContract); got != wantOverrideVer {
		t.Fatalf("overridden leanXMSS verifier contract = %s, want %s", got.Hex(), wantOverrideVer.Hex())
	}
}
