package api

import (
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/gorilla/mux"
	"github.com/holiman/uint256"
)

func TestBuildSlotPQDataTelemetry(t *testing.T) {
	// 1. Regular dynamic-fee tx with 256 non-zero calldata bytes (floor-bound) and inner ecrecover + P256VERIFY.
	calldata := make([]byte, 256)
	for i := range calldata {
		calldata[i] = 0x77
	}
	to := common.HexToAddress("0x3333333333333333333333333333333333333333")
	dynTx := txtypes.NewTx(&txtypes.DynamicFeeTx{
		ChainID:   big.NewInt(7076692741),
		Nonce:     1,
		GasTipCap: big.NewInt(1e9),
		GasFeeCap: big.NewInt(2e9),
		Gas:       100_000,
		To:        &to,
		Value:     big.NewInt(0),
		Data:      calldata,
	})
	dynRaw, err := dynTx.MarshalBinary()
	if err != nil {
		t.Fatalf("marshal dyn tx: %v", err)
	}
	dynFloor := utils.ComputeNonFrameEthTxCalldataCosts(dynTx).AmsterdamFloor

	// 2. EIP-8141 frame tx with 2 frames + 4164-byte PQ witness signature + 100k state gas (floor-bound).
	pqSig := make([]byte, 4164)
	for i := range pqSig {
		pqSig[i] = 0xaa
	}
	frameTarget := common.HexToAddress("0x4444444444444444444444444444444444444444")
	frameTx := txtypes.NewTx(&txtypes.FrameTx{
		ChainID:  uint256.NewInt(7076692741),
		NonceSeq: 0,
		Sender:   common.HexToAddress("0x5555555555555555555555555555555555555555"),
		Frames: []*txtypes.Frame{
			{
				Mode:   txtypes.FrameModeVerify,
				Flags:  txtypes.ApproveExecutionAndPayment,
				Limits: txtypes.FrameLimits{Execution: 100_000},
				Value:  uint256.NewInt(0),
				Data:   make([]byte, 64),
			},
			{
				Mode:   txtypes.FrameModeSender,
				Target: &frameTarget,
				Limits: txtypes.FrameLimits{Execution: 100_000},
				Value:  uint256.NewInt(0),
				Data:   []byte{0x01, 0x02, 0x03, 0x04},
			},
		},
		Signatures: []*txtypes.FrameSignature{
			{
				Scheme:    txtypes.SigSchemeArbitrary,
				Signature: pqSig,
			},
		},
		Fees: txtypes.FrameFees{
			MaxFee:    uint256.NewInt(1e15),
			GasTipCap: uint256.NewInt(1e9),
		},
	})
	frameRaw, err := frameTx.MarshalBinary()
	if err != nil {
		t.Fatalf("marshal frame tx: %v", err)
	}
	frameInner := frameTx.Inner().(*txtypes.FrameTx)
	_, wantFrameDataBytes, wantWitnessBytes := utils.ExtractFrameTxDataChunks(frameInner)
	frameBreakdown := utils.ComputeFrameTxCalldataCosts(frameInner)
	frameStateGas := uint64(100_000)
	frameReceiptGas := frameBreakdown.AmsterdamFloor + frameStateGas

	receipts := map[[32]byte]*bdbtypes.ReceiptMetaData{
		dynTx.Hash():   {GasUsed: dynFloor},
		frameTx.Hash(): {GasUsed: frameReceiptGas},
	}
	frameReceipts := map[[32]byte]*bdbtypes.FrameReceiptData{
		frameTx.Hash(): {
			Frames: []bdbtypes.FrameReceiptEntry{
				{Status: 1, ExecGasUsed: 15_000, StateGasUsed: frameStateGas},
				{Status: 1, ExecGasUsed: 5_000, StateGasUsed: 0},
			},
		},
	}
	precompileCounts := map[[32]byte]utils.TxPrecompileCounts{
		dynTx.Hash(): {EcRecover: 2, P256Verify: 1},
	}

	root := make([]byte, 32)
	root[0] = 0xab
	wantRLPBody := uint64(len(dynRaw) + len(frameRaw))
	// Simulate exact len(rlp(block)) including header, withdrawals, and outer RLP list framing.
	wantRLPBlock := wantRLPBody + 742
	// Pass an EIP-8037 header gas_used smaller than sumReceiptGas to verify FloorBoundGasPct never exceeds 100%.
	got := BuildSlotPQData(1234, root, 999, frameBreakdown.AmsterdamFloor+dynFloor, wantRLPBlock, [][]byte{dynRaw, frameRaw}, receipts, frameReceipts, precompileCounts, true)

	if got.Slot != 1234 || got.ExecBlockNumber != 999 {
		t.Fatalf("unexpected header fields: slot=%d block=%d", got.Slot, got.ExecBlockNumber)
	}
	if got.TxCount != 2 || got.FrameTxCount != 1 || got.DecodeErrorCount != 0 {
		t.Fatalf("tx counts = (%d, %d, %d), want (2, 1, 0)", got.TxCount, got.FrameTxCount, got.DecodeErrorCount)
	}
	if got.RLPBodyBytes != wantRLPBody {
		t.Fatalf("RLPBodyBytes = %d, want %d", got.RLPBodyBytes, wantRLPBody)
	}
	if got.RLPBlockBytes != wantRLPBlock {
		t.Fatalf("RLPBlockBytes = %d, want %d", got.RLPBlockBytes, wantRLPBlock)
	}
	if got.FrameDataBytes != wantFrameDataBytes || got.WitnessBytes != wantWitnessBytes || got.FrameWitnessTotalBytes != wantFrameDataBytes+wantWitnessBytes {
		t.Fatalf("frame/witness bytes = (%d, %d, %d), want (%d, %d, %d)",
			got.FrameDataBytes, got.WitnessBytes, got.FrameWitnessTotalBytes,
			wantFrameDataBytes, wantWitnessBytes, wantFrameDataBytes+wantWitnessBytes)
	}
	if got.EIP7934Headroom2MiBBytes != utils.EIP7934SafetyMargin2MiB-int64(wantRLPBlock) {
		t.Fatalf("2 MiB headroom = %d, want %d", got.EIP7934Headroom2MiBBytes, utils.EIP7934SafetyMargin2MiB-int64(wantRLPBlock))
	}
	if got.EIP7934Headroom8MiBBytes != utils.EIP7934MaxBlockSize8MiB-int64(wantRLPBlock) {
		t.Fatalf("8 MiB headroom = %d, want %d", got.EIP7934Headroom8MiBBytes, utils.EIP7934MaxBlockSize8MiB-int64(wantRLPBlock))
	}
	if got.FloorBoundTxCount != 2 || got.FloorBoundTxPct != 100.0 {
		t.Fatalf("floor bound txs = (%d, %.2f%%), want (2, 100%%)", got.FloorBoundTxCount, got.FloorBoundTxPct)
	}
	if got.FloorBoundGas != dynFloor+frameReceiptGas || got.FloorBoundGasPct != 100.0 {
		t.Fatalf("floor bound gas = (%d, %.2f%%), want (%d, 100%%)", got.FloorBoundGas, got.FloorBoundGasPct, dynFloor+frameReceiptGas)
	}
	wantFrameWaste := frameBreakdown.AmsterdamFloor - (frameBreakdown.StandardGas + 20_000)
	if got.FrameFloorWasteGas != wantFrameWaste {
		t.Fatalf("FrameFloorWasteGas = %d, want %d", got.FrameFloorWasteGas, wantFrameWaste)
	}
	if got.FrameSigArbitraryCount != 1 || got.FrameSigSecp256k1Count != 0 || got.FrameSigP256Count != 0 {
		t.Fatalf("frame sig counts = (%d, %d, %d), want (0, 0, 1)", got.FrameSigSecp256k1Count, got.FrameSigP256Count, got.FrameSigArbitraryCount)
	}
	if got.InnerEcRecoverCalls != 2 || got.InnerEcRecoverTxs != 1 {
		t.Fatalf("ecrecover = (%d calls, %d txs), want (2, 1)", got.InnerEcRecoverCalls, got.InnerEcRecoverTxs)
	}
	if got.InnerP256VerifyCalls != 1 || got.InnerP256VerifyTxs != 1 {
		t.Fatalf("P256VERIFY = (%d calls, %d txs), want (1, 1)", got.InnerP256VerifyCalls, got.InnerP256VerifyTxs)
	}

	rawJSON, err := json.Marshal(APISlotPQResponse{Status: "OK", Data: got})
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	var decoded APISlotPQResponse
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if decoded.Status != "OK" || decoded.Data.RLPBodyBytes != wantRLPBody || decoded.Data.RLPBlockBytes != wantRLPBlock {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}
}

func TestBuildSlotPQDataCountsDecodeErrors(t *testing.T) {
	got := BuildSlotPQData(1, make([]byte, 32), 1, 0, 0, [][]byte{{0xff, 0x00, 0x01}}, nil, nil, nil, false)
	if got.TxCount != 1 || got.DecodeErrorCount != 1 {
		t.Fatalf("decode error tracking = (%d, %d), want (1, 1)", got.TxCount, got.DecodeErrorCount)
	}
	if got.RLPBlockBytes != 3 || got.RLPBodyBytes != 3 {
		t.Fatalf("fallback RLPBlockBytes = (%d, %d), want (3, 3)", got.RLPBlockBytes, got.RLPBodyBytes)
	}
}

func TestExtractSlotPayloadMissingReturnsFalse(t *testing.T) {
	if _, _, _, _, ok := extractSlotPayload(nil); ok {
		t.Fatalf("expected ok=false for nil blockData")
	}
}

func TestAPISlotPQV1InvalidParamReturns400(t *testing.T) {
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/slot/{slotOrHash}/pq", APISlotPQV1).Methods(http.MethodGet)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/slot/not-a-slot/pq", nil)
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
}
