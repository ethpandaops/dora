package templates

import (
	"bytes"
	"testing"
	"time"

	"github.com/ethpandaops/dora/types/models"
)

func TestPQRegistrationsPageTemplatesExecute(t *testing.T) {
	for _, builder := range []bool{false, true} {
		tmpl := parseTemplateSet(t,
			"pq_registrations/pq_registrations.html",
			"_shared/txDetailsModal.html",
			"_svg/professor.html",
		)

		data := &models.PQRegistrationsPageData{
			IsBuilder:         builder,
			RegisteredCount:   20,
			RegistrationCount: 2,
			TotalPages:        2,
			Registrations: []*models.PQRegistrationsPageDataRegistration{{
				SlotNumber:      100,
				SlotRoot:        make([]byte, 32),
				Time:            time.Unix(1700000000, 0),
				SourceAddress:   make([]byte, 20),
				PublicKey:       make([]byte, 48),
				HasOwner:        true,
				OwnerIndex:      4204,
				OwnerName:       "owner-4204",
				PQData:          append([]byte{0xcd}, make([]byte, 79)...),
				ResultMessage:   "Registered",
				IsApplied:       true,
				IsCurrent:       true,
				HasTransaction:  true,
				TransactionHash: make([]byte, 32),
				TransactionDetails: &models.PQRegistrationTxDetails{
					BlockNumber: 395,
				},
			}, {
				SlotNumber:    101,
				SlotRoot:      make([]byte, 32),
				SourceAddress: make([]byte, 20),
				PublicKey:     make([]byte, 48),
				PQData:        make([]byte, 80),
				ResultMessage: "Error: Validator has initiated exit",
				IsRejected:    true,
			}},
		}

		var out bytes.Buffer
		if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
			t.Fatalf("execute pq registrations template (builder=%v): %v", builder, err)
		}
		if !bytes.Contains(out.Bytes(), []byte("owner-4204")) || !bytes.Contains(out.Bytes(), []byte("0xcd")) || !bytes.Contains(out.Bytes(), []byte("Rejected")) {
			t.Fatalf("pq registrations template missing expected output (builder=%v)", builder)
		}
	}
}

func TestElPQRegistrationsPageTemplateExecute(t *testing.T) {
	for _, builder := range []bool{false, true} {
		tmpl := parseTemplateSet(t,
			"el_pq_registrations/el_pq_registrations.html",
			"_shared/txDetailsModal.html",
			"_svg/professor.html",
		)

		data := &models.ElPQRegistrationsPageData{
			IsBuilder:    builder,
			RequestCount: 2,
			Requests: []*models.ElPQRegistrationsPageDataRequest{{
				BlockNumber:     395,
				BlockTime:       time.Unix(1700000000, 0),
				TransactionHash: append([]byte{0xee}, make([]byte, 31)...),
				TransactionDetails: &models.PQRegistrationTxDetails{
					BlockNumber: 395,
				},
				TxSender:      make([]byte, 20),
				SourceAddress: make([]byte, 20),
				PublicKey:     make([]byte, 48),
				HasOwner:      true,
				OwnerIndex:    800,
				OwnerName:     "owner-800",
				PQData:        make([]byte, 80),
				HasFee:        true,
				Fee:           500000000000000,
				IsIncluded:    true,
				SlotNumber:    400,
				SlotRoot:      make([]byte, 32),
				IsApplied:     true,
				ResultMessage: "Updated the existing registration",
			}, {
				BlockNumber:     899,
				TransactionHash: make([]byte, 32),
				SourceAddress:   make([]byte, 20),
				PublicKey:       make([]byte, 48),
				PQData:          make([]byte, 80),
				IsQueued:        true,
			}},
		}

		var out bytes.Buffer
		if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
			t.Fatalf("execute el pq registrations template (builder=%v): %v", builder, err)
		}
		if !bytes.Contains(out.Bytes(), []byte("owner-800")) || !bytes.Contains(out.Bytes(), []byte("Queued")) || !bytes.Contains(out.Bytes(), []byte("Applied")) {
			t.Fatalf("el pq registrations template missing expected output (builder=%v)", builder)
		}
	}
}
