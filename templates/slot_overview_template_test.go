package templates

import (
	"bytes"
	"html/template"
	"testing"
	"time"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

func TestSlotOverviewFormatsGasWithThousandsSeparators(t *testing.T) {
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}

	body, err := Files.ReadFile("slot/overview.html")
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	tmpl, err := template.New("t").Funcs(templateFuncs).Parse(string(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	blobGasUsed := uint64(131072)
	blobGasLimit := uint64(2752512)
	blobLimit := uint64(21)
	excessBlobGas := uint64(393216)
	sumTxGasUsed := uint64(4265874)
	blockGasDelta := uint64(367200)

	data := &models.SlotPageData{
		Slot:   704,
		Status: 1,
		Ts:     time.Unix(1797255720, 0).UTC(),
		Block: &models.SlotPageBlockData{
			TransactionsCount: 1234,
			PayloadHeader: &models.SlotPagePayloadHeader{
				PayloadStatus: 1,
				GasLimit:      200000000,
			},
			ExecutionData: &models.SlotPageExecutionData{
				BlockNumber:   704,
				GasLimit:      200000000,
				GasUsed:       3898674,
				BaseFeePerGas: 8,
				BlobGasUsed:   &blobGasUsed,
				BlobGasLimit:  &blobGasLimit,
				BlobLimit:     &blobLimit,
				ExcessBlobGas: &excessBlobGas,
				SumTxGasUsed:  &sumTxGasUsed,
				BlockGasDelta: &blockGasDelta,
				Time:          time.Unix(1797255720, 0).UTC(),
			},
		},
	}

	var out bytes.Buffer
	if err := tmpl.ExecuteTemplate(&out, "block_overview", data); err != nil {
		t.Fatalf("execute: %v", err)
	}

	got := out.String()
	sep := `<span class="thousands-separator"></span>`
	wants := []string{
		"200" + sep + "000" + sep + "000", // PayloadHeader GasLimit
		"3" + sep + "898" + sep + "674",   // GasUsed
		"367" + sep + "200",               // BlockGasDelta
		"4" + sep + "265" + sep + "874",   // SumTxGasUsed
		"131" + sep + "072",               // BlobGasUsed
		"2" + sep + "752" + sep + "512",   // BlobGasLimit
		"393" + sep + "216",               // ExcessBlobGas
		"1" + sep + "234",                 // TransactionsCount
	}

	for _, want := range wants {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Errorf("rendered overview missing %q", want)
		}
	}
}
