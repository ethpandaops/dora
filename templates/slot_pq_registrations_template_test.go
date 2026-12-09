package templates

import (
	"bytes"
	"testing"
	"text/template"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

func TestPQRegistrationRequestTemplatesExecute(t *testing.T) {
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}
	valBody, err := Files.ReadFile("slot/validator_pq_registration_requests.html")
	if err != nil {
		t.Fatalf("read validator template: %v", err)
	}
	bldBody, err := Files.ReadFile("slot/builder_pq_registration_requests.html")
	if err != nil {
		t.Fatalf("read builder template: %v", err)
	}

	tmpl, err := template.New("t").Funcs(template.FuncMap(templateFuncs)).Parse(string(valBody) + string(bldBody))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	data := &models.SlotPageData{
		Slot: 64,
		Block: &models.SlotPageBlockData{
			ValidatorPQRegistrationRequestsCount: 1,
			ValidatorPQRegistrationRequests: []*models.SlotPageValidatorPQRegistrationRequest{{
				SourceAddress:  make([]byte, 20),
				PublicKey:      append([]byte{0xab}, make([]byte, 47)...),
				PQData:         append([]byte{0xcd}, make([]byte, 63)...),
				Exists:         true,
				ValidatorIndex: 42,
				ValidatorName:  "val-42",
			}},
			BuilderPQRegistrationRequestsCount: 1,
			BuilderPQRegistrationRequests: []*models.SlotPageBuilderPQRegistrationRequest{{
				SourceAddress:   make([]byte, 20),
				PublicKey:       append([]byte{0xef}, make([]byte, 47)...),
				PQData:          append([]byte{0x12}, make([]byte, 31)...),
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
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}
	body, err := Files.ReadFile("address/contract.html")
	if err != nil {
		t.Fatalf("read contract template: %v", err)
	}
	tmpl, err := template.New("t").Funcs(template.FuncMap(templateFuncs)).Parse(string(body))
	if err != nil {
		t.Fatalf("parse contract template: %v", err)
	}

	target := make([]byte, 20)
	target[19] = 0x42
	for _, tc := range []struct {
		name    string
		retired bool
		want    string
	}{
		{"eip7702", false, "Delegated (EIP-7702)"},
		{"eip7851", true, "Delegated / ECDSA Disabled (EIP-7851)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			data := &models.AddressPageData{
				IsDelegated:            true,
				DelegationTarget:       target,
				DelegationEcdsaRetired: tc.retired,
				ContractBytecode:       append([]byte{0xef, 0x01, 0x00}, target...),
			}
			if err := tmpl.ExecuteTemplate(&out, "addressContract", data); err != nil {
				t.Fatalf("execute contract template: %v", err)
			}
			if !bytes.Contains(out.Bytes(), []byte(tc.want)) {
				t.Fatalf("expected %q in rendered contract template", tc.want)
			}
		})
	}
}

func TestModifiedTemplatesParse(t *testing.T) {
	paths := []string{
		"validator/validator.html",
		"builder/builder.html",
		"address/address.html",
		"address/transactions.html",
		"slot/inclusion_lists.html",
		"transaction/frames.html",
	}
	for _, p := range paths {
		body, err := Files.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if _, err := template.New(p).Funcs(template.FuncMap(templateFuncs)).Parse(string(body)); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
	}
}
