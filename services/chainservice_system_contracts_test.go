package services

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/sirupsen/logrus/hooks/test"

	"github.com/ethpandaops/dora/clients/consensus"
	"github.com/ethpandaops/dora/clients/execution"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
)

func TestResolveSystemContractAddressesEIP8483Gating(t *testing.T) {
	defaultValPQ := execution.DefaultSystemContractAddresses[exerpc.ValidatorPQRegistrationRequestContract]
	defaultBldPQ := execution.DefaultSystemContractAddresses[exerpc.BuilderPQRegistrationRequestContract]
	defaultVerPQ := execution.DefaultSystemContractAddresses[exerpc.LeanXMSSVerifierContract]
	overrideValPQ := common.HexToAddress("0x0000000000000000000000000000000000008483")
	overrideBldPQ := common.HexToAddress("0x0000000000000000000000000000000000008484")

	newExecChainState := func(t *testing.T, ethConfigJSON string) *execution.ChainState {
		t.Helper()
		logger, _ := test.NewNullLogger()
		pool := execution.NewPool(context.Background(), logger)
		cs := pool.GetChainState()
		if ethConfigJSON != "" {
			var cfg exerpc.EthConfig
			if err := json.Unmarshal([]byte(ethConfigJSON), &cfg); err != nil {
				t.Fatalf("unmarshal EthConfig: %v", err)
			}
			if _, err := cs.SetClientConfig(&cfg); err != nil {
				t.Fatalf("SetClientConfig: %v", err)
			}
		}
		return cs
	}

	farFuture := uint64(math.MaxUint64)
	hezeEpoch := uint64(100)

	t.Run("pre-Heze without eth_config excludes EIP-8483 defaults", func(t *testing.T) {
		for _, specs := range []*consensus.ChainSpec{
			nil,
			{},
			{ChainSpecConfig: consensus.ChainSpecConfig{HezeForkEpoch: &farFuture}},
		} {
			for _, execCS := range []*execution.ChainState{nil, newExecChainState(t, "")} {
				addrs := resolveSystemContractAddresses(specs, execCS)
				if _, ok := addrs[defaultValPQ]; ok {
					t.Errorf("pre-Heze unexpectedly included default validator PQ contract %s", defaultValPQ.Hex())
				}
				if _, ok := addrs[defaultBldPQ]; ok {
					t.Errorf("pre-Heze unexpectedly included default builder PQ contract %s", defaultBldPQ.Hex())
				}
				if _, ok := addrs[defaultVerPQ]; ok {
					t.Errorf("pre-Heze unexpectedly included default leanXMSS verifier %s", defaultVerPQ.Hex())
				}
			}
		}
	})

	t.Run("pre-Heze with explicit eth_config includes configured EIP-8483 contracts", func(t *testing.T) {
		execCS := newExecChainState(t, `{
			"current": {
				"activationTime": 1700000000,
				"chainId": "0x1",
				"forkId": "0xdeadbeef",
				"systemContracts": {
					"VALIDATOR_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008483",
					"BUILDER_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008484"
				}
			}
		}`)
		addrs := resolveSystemContractAddresses(&consensus.ChainSpec{}, execCS)
		if got := addrs[overrideValPQ]; got == "" {
			t.Errorf("expected explicit validator PQ contract %s to be labeled", overrideValPQ.Hex())
		}
		if got := addrs[overrideBldPQ]; got == "" {
			t.Errorf("expected explicit builder PQ contract %s to be labeled", overrideBldPQ.Hex())
		}
		if _, ok := addrs[defaultValPQ]; ok {
			t.Errorf("unexpected default validator PQ contract when overridden")
		}
	})

	t.Run("Heze scheduled falls back to default EIP-8483 contracts", func(t *testing.T) {
		specs := &consensus.ChainSpec{ChainSpecConfig: consensus.ChainSpecConfig{HezeForkEpoch: &hezeEpoch}}
		for _, execCS := range []*execution.ChainState{nil, newExecChainState(t, "")} {
			addrs := resolveSystemContractAddresses(specs, execCS)
			if addrs[defaultValPQ] != "Validator PQ Registration (EIP-8483)" {
				t.Errorf("validator PQ label = %q, want EIP-8483 label", addrs[defaultValPQ])
			}
			if addrs[defaultBldPQ] != "Builder PQ Registration (EIP-8483)" {
				t.Errorf("builder PQ label = %q, want EIP-8483 label", addrs[defaultBldPQ])
			}
			if addrs[defaultVerPQ] != "leanXMSS Verifier (EIP-8483)" {
				t.Errorf("leanXMSS verifier label = %q, want EIP-8483 label", addrs[defaultVerPQ])
			}
		}
	})

	t.Run("Heze scheduled honors eth_config override", func(t *testing.T) {
		specs := &consensus.ChainSpec{ChainSpecConfig: consensus.ChainSpecConfig{HezeForkEpoch: &hezeEpoch}}
		execCS := newExecChainState(t, `{
			"current": {
				"activationTime": 1700000000,
				"chainId": "0x1",
				"forkId": "0xdeadbeef",
				"systemContracts": {
					"VALIDATOR_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008483",
					"BUILDER_PQ_REGISTRATION_REQUEST_PREDEPLOY_ADDRESS": "0x0000000000000000000000000000000000008484"
				}
			}
		}`)
		addrs := resolveSystemContractAddresses(specs, execCS)
		if addrs[overrideValPQ] != "Validator PQ Registration (EIP-8483)" {
			t.Errorf("overridden validator PQ label = %q", addrs[overrideValPQ])
		}
		if addrs[overrideBldPQ] != "Builder PQ Registration (EIP-8483)" {
			t.Errorf("overridden builder PQ label = %q", addrs[overrideBldPQ])
		}
		if _, ok := addrs[defaultValPQ]; ok {
			t.Errorf("unexpected default validator PQ contract when overridden")
		}
	})
}
