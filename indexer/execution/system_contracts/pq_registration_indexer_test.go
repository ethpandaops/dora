package system_contracts

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/sirupsen/logrus"
)

func TestParsePQRegistrationLog(t *testing.T) {
	logger := logrus.New()
	validatorIndexer := &PQRegistrationIndexer{pqDataSize: 80, logger: logger}
	builderIndexer := &PQRegistrationIndexer{builder: true, pqDataSize: 40, logger: logger}

	record := make([]byte, 150)
	for i := range record {
		record[i] = byte(i + 1)
	}
	// little-endian sweep threshold of 2048
	record[148], record[149] = 0x00, 0x08

	requestTx := validatorIndexer.parseRequestLog(&types.Log{Data: record, BlockNumber: 12, Index: 3})
	if requestTx == nil {
		t.Fatal("validator record was rejected")
	}

	if !bytes.Equal(requestTx.SourceAddress, record[:20]) || !bytes.Equal(requestTx.PublicKey, record[20:68]) || !bytes.Equal(requestTx.PQData, record[68:148]) {
		t.Errorf("validator record fields = %x / %x / %x", requestTx.SourceAddress, requestTx.PublicKey, requestTx.PQData)
	}

	if requestTx.SweepThreshold != 2048 || requestTx.Builder || requestTx.BlockNumber != 12 || requestTx.BlockIndex != 3 {
		t.Errorf("validator record = threshold %d, builder %v, block %d/%d", requestTx.SweepThreshold, requestTx.Builder, requestTx.BlockNumber, requestTx.BlockIndex)
	}

	if validatorIndexer.parseRequestLog(&types.Log{Data: record[:148]}) != nil {
		t.Error("validator record without a sweep threshold was accepted")
	}

	requestTx = builderIndexer.parseRequestLog(&types.Log{Data: record[:108]})
	if requestTx == nil {
		t.Fatal("builder record was rejected")
	}

	if !requestTx.Builder || !bytes.Equal(requestTx.PQData, record[68:108]) || requestTx.SweepThreshold != 0 {
		t.Errorf("builder record = builder %v, pq data %x, threshold %d", requestTx.Builder, requestTx.PQData, requestTx.SweepThreshold)
	}

	if builderIndexer.parseRequestLog(&types.Log{Data: record[:107]}) != nil {
		t.Error("short builder record was accepted")
	}
}
