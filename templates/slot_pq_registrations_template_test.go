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
	if !bytes.Contains(bldOut.Bytes(), []byte("0xef")) || !bytes.Contains(bldOut.Bytes(), []byte("0x12")) {
		t.Fatalf("builder PQ registration template missing expected hex output")
	}
}
