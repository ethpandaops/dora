package templates

import (
	"bytes"
	"testing"
	"text/template"
	"time"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

func parseTemplateSet(t *testing.T, paths ...string) *template.Template {
	t.Helper()
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}
	var combined bytes.Buffer
	for _, p := range paths {
		body, err := Files.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		combined.Write(body)
		combined.WriteByte('\n')
	}
	tmpl, err := template.New("t").Funcs(template.FuncMap(templateFuncs)).Parse(combined.String())
	if err != nil {
		t.Fatalf("parse templates %v: %v", paths, err)
	}
	return tmpl
}

func TestPQRegistrationRequestTemplatesExecute(t *testing.T) {
	tmpl := parseTemplateSet(t,
		"slot/validator_pq_registration_requests.html",
		"slot/builder_pq_registration_requests.html",
	)

	data := &models.SlotPageData{
		Slot: 64,
		Block: &models.SlotPageBlockData{
			ValidatorPQRegistrationRequestsCount: 1,
			ValidatorPQRegistrationRequests: []*models.SlotPageValidatorPQRegistrationRequest{{
				SourceAddress:  make([]byte, 20),
				PublicKey:      append([]byte{0xab}, make([]byte, 47)...),
				PQData:         append([]byte{0xcd}, make([]byte, 71)...),
				Exists:         true,
				ValidatorIndex: 42,
				ValidatorName:  "val-42",
			}},
			BuilderPQRegistrationRequestsCount: 1,
			BuilderPQRegistrationRequests: []*models.SlotPageBuilderPQRegistrationRequest{{
				SourceAddress:   make([]byte, 20),
				PublicKey:       append([]byte{0xef}, make([]byte, 47)...),
				PQData:          append([]byte{0x12}, make([]byte, 35)...),
				HasBuilderIndex: true,
				BuilderIndex:    7,
				BuilderName:     "builder-7",
			}},
		},
	}

	var valOut bytes.Buffer
	if err := tmpl.ExecuteTemplate(&valOut, "block_validator_pq_registration_requests", data); err != nil {
		t.Fatalf("execute validator template: %v", err)
	}
	if !bytes.Contains(valOut.Bytes(), []byte("0xab")) || !bytes.Contains(valOut.Bytes(), []byte("0xcd")) {
		t.Fatalf("validator PQ registration template missing expected hex output")
	}

	var bldOut bytes.Buffer
	if err := tmpl.ExecuteTemplate(&bldOut, "block_builder_pq_registration_requests", data); err != nil {
		t.Fatalf("execute builder template: %v", err)
	}
	if !bytes.Contains(bldOut.Bytes(), []byte("0xef")) || !bytes.Contains(bldOut.Bytes(), []byte("0x12")) || !bytes.Contains(bldOut.Bytes(), []byte("builder-7")) {
		t.Fatalf("builder PQ registration template missing expected output")
	}
}

func TestAddressDelegationContractTemplateExecutes(t *testing.T) {
	tmpl := parseTemplateSet(t, "address/contract.html")

	target := make([]byte, 20)
	target[19] = 0x42
	for _, tc := range []struct {
		name    string
		retired bool
		prefix  []byte
		want    string
	}{
		{"eip7702", false, []byte{0xef, 0x01, 0x00}, "Delegated (EIP-7702)"},
		{"eip7851", true, []byte{0xef, 0x01, 0x01}, "Delegated / ECDSA Disabled (EIP-7851)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			data := &models.AddressPageData{
				IsDelegated:            true,
				DelegationTarget:       target,
				DelegationEcdsaRetired: tc.retired,
				ContractBytecode:       append(append([]byte(nil), tc.prefix...), target...),
			}
			if err := tmpl.ExecuteTemplate(&out, "addressContract", data); err != nil {
				t.Fatalf("execute contract template: %v", err)
			}
			if !bytes.Contains(out.Bytes(), []byte(tc.want)) {
				t.Fatalf("expected %q in rendered contract template", tc.want)
			}
			if bytes.Contains(out.Bytes(), []byte("permanently")) {
				t.Fatalf("unexpected 'permanently' wording in contract template")
			}
		})
	}
}

func TestModifiedTemplatesExecute(t *testing.T) {
	t.Run("validator/validator.html", func(t *testing.T) {
		tmpl := parseTemplateSet(t,
			"validator/validator.html",
			"validator/recentBlocks.html",
			"validator/recentAttestations.html",
			"validator/recentDeposits.html",
			"validator/withdrawalRequests.html",
			"validator/consolidationRequests.html",
			"validator/withdrawals.html",
			"_shared/txDetailsModal.html",
			"_svg/timeline.html",
		)
		base := func(pqData []byte) *models.ValidatorPageData {
			var registration *models.ValidatorPagePQRegistration
			if pqData != nil {
				registration = &models.ValidatorPagePQRegistration{PQData: pqData, Slot: 12}
			}

			return &models.ValidatorPageData{
				CurrentEpoch:     10,
				Index:            42,
				Name:             "val-42",
				PublicKey:        append([]byte{0xaa}, make([]byte, 47)...),
				Balance:          32_000_000_000,
				EffectiveBalance: 32_000_000_000,
				State:            "Active",
				TabView:          "blocks",
				PQRegistration:   registration,
			}
		}

		var withPQ bytes.Buffer
		pq := append([]byte{0xde, 0xad}, make([]byte, 78)...)
		if err := tmpl.ExecuteTemplate(&withPQ, "page", base(pq)); err != nil {
			t.Fatalf("execute validator page with PQ: %v", err)
		}
		if !bytes.Contains(withPQ.Bytes(), []byte("PQ Registration:")) || !bytes.Contains(withPQ.Bytes(), []byte("0xdead")) {
			t.Fatalf("expected PQ Registration row in rendered validator template")
		}

		var withoutPQ bytes.Buffer
		if err := tmpl.ExecuteTemplate(&withoutPQ, "page", base(nil)); err != nil {
			t.Fatalf("execute validator page without PQ: %v", err)
		}
		if bytes.Contains(withoutPQ.Bytes(), []byte("PQ Registration:")) {
			t.Fatalf("unexpected PQ Registration row when PQData is empty")
		}
	})

	t.Run("builder/builder.html", func(t *testing.T) {
		tmpl := parseTemplateSet(t,
			"builder/builder.html",
			"builder/recentBlocks.html",
			"builder/recentBids.html",
			"builder/recentDeposits.html",
			"builder/withdrawals.html",
			"_shared/txDetailsModal.html",
			"_svg/timeline.html",
		)
		base := func(pqData []byte) *models.BuilderPageData {
			return &models.BuilderPageData{
				CurrentEpoch:     10,
				Index:            7,
				Name:             "builder-7",
				PublicKey:        append([]byte{0xbb}, make([]byte, 47)...),
				ExecutionAddress: append([]byte{0x11}, make([]byte, 19)...),
				Balance:          64_000_000_000,
				State:            "Active",
				TabView:          "blocks",
				PQData:           pqData,
			}
		}

		var withPQ bytes.Buffer
		pq := append([]byte{0xbe, 0xef}, make([]byte, 38)...)
		if err := tmpl.ExecuteTemplate(&withPQ, "page", base(pq)); err != nil {
			t.Fatalf("execute builder page with PQ: %v", err)
		}
		if !bytes.Contains(withPQ.Bytes(), []byte("PQ Registration:")) || !bytes.Contains(withPQ.Bytes(), []byte("0xbeef")) {
			t.Fatalf("expected PQ Registration row in rendered builder template")
		}

		var withoutPQ bytes.Buffer
		if err := tmpl.ExecuteTemplate(&withoutPQ, "page", base(nil)); err != nil {
			t.Fatalf("execute builder page without PQ: %v", err)
		}
		if bytes.Contains(withoutPQ.Bytes(), []byte("PQ Registration:")) {
			t.Fatalf("unexpected PQ Registration row when PQData is empty")
		}
	})

	t.Run("address/address.html and address/transactions.html", func(t *testing.T) {
		tmpl := parseTemplateSet(t,
			"address/address.html",
			"address/transactions.html",
			"address/erc20_transfers.html",
			"address/nft_transfers.html",
			"address/internal_txs.html",
			"address/system_deposits.html",
			"address/contract.html",
			"address/transfer_filter.html",
			"_shared/pager.html",
			"_shared/el_filter_assets.html",
		)
		addr := make([]byte, 20)
		addr[19] = 0x55
		target := make([]byte, 20)
		target[19] = 0x66

		for _, retired := range []bool{false, true} {
			var out bytes.Buffer
			data := &models.AddressPageData{
				Address:                addr,
				IsDelegated:            true,
				DelegationTarget:       target,
				DelegationEcdsaRetired: retired,
				TabView:                "transactions",
				TxFilter:               &models.TransactionsFilter{},
				TxPager:                &models.PagerData{},
				Transactions: []*models.AddressPageDataTransaction{{
					TxHash:        make([]byte, 32),
					FromAddr:      addr,
					IsMultiTarget: true,
					BlockTime:     time.Unix(1700000000, 0),
				}},
			}
			if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
				t.Fatalf("execute address page (retired=%t): %v", retired, err)
			}
			if retired {
				if !bytes.Contains(out.Bytes(), []byte("Delegated / ECDSA Disabled (EIP-7851)")) {
					t.Fatalf("missing EIP-7851 badge in address page")
				}
				if bytes.Contains(out.Bytes(), []byte("permanently")) {
					t.Fatalf("unexpected 'permanently' wording in address page")
				}
			} else if !bytes.Contains(out.Bytes(), []byte("Delegated (EIP-7702)")) {
				t.Fatalf("missing EIP-7702 badge in address page")
			}
			if !bytes.Contains(out.Bytes(), []byte("multiple targets")) {
				t.Fatalf("missing FrameTx multi-target rendering in address transactions")
			}
		}
	})

	t.Run("transaction/frames.html", func(t *testing.T) {
		tmpl := parseTemplateSet(t, "transaction/frames.html")
		var out bytes.Buffer
		data := &models.TransactionPageData{
			IsFrameTx:       true,
			FrameCount:      1,
			FrameShape:      "Verify + Execute",
			FrameExtensions: "EIP-8250",
			HasExpiry:       true,
			ExpiryTime:      time.Unix(1700001000, 0),
			Frames: []*models.TransactionPageDataFrame{{
				Index:      0,
				ModeName:   "VERIFY",
				Status:     1,
				HasExpiry:  true,
				ExpiryTime: time.Unix(1700001000, 0),
			}},
		}
		if err := tmpl.ExecuteTemplate(&out, "frames", data); err != nil {
			t.Fatalf("execute frames template: %v", err)
		}
		if !bytes.Contains(out.Bytes(), []byte("EIP-8250")) {
			t.Fatalf("expected EIP-8250 extension badge in rendered frames template")
		}
	})
}
