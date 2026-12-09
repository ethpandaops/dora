package execution

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/clients/execution/rpc"
)

func TestPQRegistrationSystemContractDefaultsAndEthConfigOverride(t *testing.T) {
	wantDefaultVal := common.HexToAddress("0x0000cb477fcdafce22307a89f990bff8f87795aa")
	wantDefaultBld := common.HexToAddress("0x000018973c6addcd2abdde521f97bc7bc5f4b9a3")

	cs := newChainState()
	if got := cs.GetSystemContractAddress(rpc.ValidatorPQRegistrationRequestContract); got != wantDefaultVal {
		t.Fatalf("default validator PQ contract = %s, want %s", got.Hex(), wantDefaultVal.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.BuilderPQRegistrationRequestContract); got != wantDefaultBld {
		t.Fatalf("default builder PQ contract = %s, want %s", got.Hex(), wantDefaultBld.Hex())
	}

	// Verify JSON unmarshaling of eth_config systemContracts overrides the defaults.
	raw := `{
		"current": {
			"activationTime": 1700000000,
			"chainId": "0x1",
			"forkId": "0xdeadbeef",
			"systemContracts": {
				"VALIDATOR_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008483",
				"BUILDER_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008484"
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
	if got := cs.GetSystemContractAddress(rpc.ValidatorPQRegistrationRequestContract); got != wantOverrideVal {
		t.Fatalf("overridden validator PQ contract = %s, want %s", got.Hex(), wantOverrideVal.Hex())
	}
	if got := cs.GetSystemContractAddress(rpc.BuilderPQRegistrationRequestContract); got != wantOverrideBld {
		t.Fatalf("overridden builder PQ contract = %s, want %s", got.Hex(), wantOverrideBld.Hex())
	}
}
