package txindexer

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/holiman/uint256"
)

func TestAccumulateTxBlockMetricsMixedBlock(t *testing.T) {
	// 1. Floor-bound EIP-1559 tx with 256 non-zero calldata bytes.
	to := common.HexToAddress("0x1111111111111111111111111111111111111111")
	payload := make([]byte, 256)
	for i := range payload {
		payload[i] = 0x55
	}
	dynEth := ethtypes.NewTx(&ethtypes.DynamicFeeTx{
		ChainID:   big.NewInt(1),
		Nonce:     1,
		GasTipCap: big.NewInt(1),
		GasFeeCap: big.NewInt(10),
		Gas:       100_000,
		To:        &to,
		Value:     big.NewInt(0),
		Data:      payload,
	})
	dynRaw, err := dynEth.MarshalBinary()
	if err != nil {
		t.Fatalf("marshal dyn tx: %v", err)
	}
	dynTx, err := txtypes.DecodeTx(dynRaw)
	if err != nil {
		t.Fatalf("decode dyn tx: %v", err)
	}
	dynFloor := utils.ComputeNonFrameEthTxCalldataCosts(dynTx).AmsterdamFloor
	dynReceipt := &txtypes.Receipt{
		TxHash:  dynTx.Hash(),
		GasUsed: dynFloor,
	}

	// 2. Floor-bound Type-6 frame tx with PQ witness + 2 signature schemes + per-frame receipts.
	pqSig := make([]byte, 4164)
	for i := range pqSig {
		pqSig[i] = 0xab
	}
	frameTarget := common.HexToAddress("0x2222222222222222222222222222222222222222")
	frameInner := &txtypes.FrameTx{
		ChainID:  uint256.NewInt(1),
		NonceSeq: 0,
		Sender:   common.HexToAddress("0x3333333333333333333333333333333333333333"),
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
			{Scheme: txtypes.SigSchemeArbitrary, Signature: pqSig},
			{Scheme: txtypes.SigSchemeP256, Signature: make([]byte, 64)},
		},
	}
	frameTx := txtypes.NewTx(frameInner)
	_, wantFrameBytes, wantWitnessBytes := utils.ExtractFrameTxDataChunks(frameInner)
	frameBreakdown := utils.ComputeFrameTxCalldataCosts(frameInner)
	frameExec1, frameExec2 := uint64(4_000), uint64(6_000)
	frameState := uint64(50_000)
	frameReceiptGas := frameBreakdown.AmsterdamFloor + frameState
	frameReceipt := &txtypes.Receipt{
		Type:    txtypes.FrameTxType,
		TxHash:  frameTx.Hash(),
		GasUsed: frameReceiptGas,
		Extra: &txtypes.FrameReceiptExtra{
			Payer: frameInner.Sender,
			Frames: []*txtypes.FrameReceipt{
				{Status: txtypes.FrameStatusSuccess, ExecutionGas: frameExec1, StateGas: 0},
				{Status: txtypes.FrameStatusSuccess, ExecutionGas: frameExec2, StateGas: frameState},
			},
		},
	}

	// 3. Plain ETH transfer (not floor-bound).
	plainEth := ethtypes.NewTx(&ethtypes.DynamicFeeTx{
		ChainID:   big.NewInt(1),
		Nonce:     2,
		GasTipCap: big.NewInt(1),
		GasFeeCap: big.NewInt(10),
		Gas:       21_000,
		To:        &to,
		Value:     big.NewInt(1),
	})
	plainRaw, err := plainEth.MarshalBinary()
	if err != nil {
		t.Fatalf("marshal plain tx: %v", err)
	}
	plainTx, err := txtypes.DecodeTx(plainRaw)
	if err != nil {
		t.Fatalf("decode plain tx: %v", err)
	}
	plainReceipt := &txtypes.Receipt{
		TxHash:  plainTx.Hash(),
		GasUsed: 21_000,
	}

	ecAddr := common.HexToAddress("0x0000000000000000000000000000000000000001")
	p256Addr := common.HexToAddress("0x0000000000000000000000000000000000000100")

	ref := &BlockRef{
		Slot:      phase0.Slot(42),
		BlockUID:  (42 << 16) | 1,
		BlockRoot: []byte{0xde, 0xad},
	}
	data := &blockData{
		BlockNumber:   900,
		BlockHash:     common.HexToHash("0x1234"),
		GasUsed:       350_000,
		GasLimit:      36_000_000,
		BaseFeePerGas: 1_000_000_000,
		Timestamp:     1_700_000_504,
		RLPBlockBytes: 12_345,
		TxBytes:       11_000,
	}

	row := newBlockMetricsRow(ref, 1, data, true)
	accumulateTxBlockMetrics(row, dynTx, dynReceipt, []bdbtypes.FlatCallFrame{
		{Depth: 0, To: ecAddr},   // top-level call must NOT count
		{Depth: 1, To: ecAddr},   // counts
		{Depth: 2, To: p256Addr}, // counts
	})
	accumulateTxBlockMetrics(row, frameTx, frameReceipt, []bdbtypes.FlatCallFrame{
		{Depth: 0, To: frameTarget},
		{Depth: 1, To: p256Addr},
		{Depth: 1, To: p256Addr},
	})
	accumulateTxBlockMetrics(row, plainTx, plainReceipt, nil)

	if row.Slot != 42 || row.Epoch != 1 || row.BlockNumber != 900 || row.RLPBlockBytes != 12_345 || row.TxBytes != 11_000 {
		t.Fatalf("header fields mismatch: %+v", row)
	}
	if row.TxCount != 3 || row.FrameTxCount != 1 {
		t.Fatalf("tx counts = (%d, %d), want (3, 1)", row.TxCount, row.FrameTxCount)
	}
	if row.FrameDataBytes != wantFrameBytes || row.WitnessBytes != wantWitnessBytes {
		t.Fatalf("frame/witness bytes = (%d, %d), want (%d, %d)", row.FrameDataBytes, row.WitnessBytes, wantFrameBytes, wantWitnessBytes)
	}
	if row.FloorBoundTxCount != 2 {
		t.Fatalf("FloorBoundTxCount = %d, want 2", row.FloorBoundTxCount)
	}
	wantWaste := frameBreakdown.AmsterdamFloor - (frameBreakdown.StandardGas + frameExec1 + frameExec2)
	if row.FrameFloorWasteGas != wantWaste {
		t.Fatalf("FrameFloorWasteGas = %d, want %d", row.FrameFloorWasteGas, wantWaste)
	}
	if row.FloorBoundGas != dynFloor+frameReceiptGas {
		t.Fatalf("FloorBoundGas = %d, want %d", row.FloorBoundGas, dynFloor+frameReceiptGas)
	}
	if row.TotalTxReceiptGas != dynFloor+frameReceiptGas+21_000 {
		t.Fatalf("TotalTxReceiptGas = %d, want %d", row.TotalTxReceiptGas, dynFloor+frameReceiptGas+21_000)
	}
	if row.FrameSigSecp256k1 != 0 || row.FrameSigP256 != 1 || row.FrameSigArbitrary != 1 {
		t.Fatalf("sig schemes = (%d,%d,%d), want (0,1,1)", row.FrameSigSecp256k1, row.FrameSigP256, row.FrameSigArbitrary)
	}
	if !row.TracesAvailable {
		t.Fatalf("expected TracesAvailable = true")
	}
	if row.InnerEcRecoverCalls != 1 || row.InnerEcRecoverTxs != 1 {
		t.Fatalf("ecrecover = (%d calls, %d txs), want (1, 1)", row.InnerEcRecoverCalls, row.InnerEcRecoverTxs)
	}
	if row.InnerP256VerifyCalls != 3 || row.InnerP256VerifyTxs != 2 {
		t.Fatalf("p256verify = (%d calls, %d txs), want (3, 2)", row.InnerP256VerifyCalls, row.InnerP256VerifyTxs)
	}
}
