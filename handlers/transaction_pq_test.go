package handlers

import (
	"bytes"
	"context"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/golang/snappy"
	"github.com/holiman/uint256"
	dynssz "github.com/pk910/dynamic-ssz"
)

func TestApplyCalldataCostsNonFrameAndFrame(t *testing.T) {
	// Non-frame 0-value call with 20 zero bytes + 10 non-zero bytes => 30 bytes total.
	// Matches geth core.FloorDataGas(Amsterdam): EIP-2780 base (15,000) + 64 * 30 = 16,920.
	data := append(make([]byte, 20), 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	to := common.HexToAddress("0x3333333333333333333333333333333333333333")
	dynTx := txtypes.NewTx(&txtypes.DynamicFeeTx{
		ChainID:   big.NewInt(7076692741),
		Nonce:     1,
		GasTipCap: big.NewInt(1e9),
		GasFeeCap: big.NewInt(2e9),
		Gas:       100_000,
		To:        &to,
		Value:     big.NewInt(0),
		Data:      data,
	})
	wantNonFrameFloor := utils.ComputeNonFrameEthTxCalldataCosts(dynTx).AmsterdamFloor

	page := &models.TransactionPageData{
		InputData: data,
		GasUsed:   wantNonFrameFloor,
	}
	applyCalldataCosts(page, dynTx)

	if page.CalldataAmsterdamFloor != wantNonFrameFloor || page.CalldataFloorGas != wantNonFrameFloor {
		t.Fatalf("non-frame floor = (%d, %d), want %d", page.CalldataAmsterdamFloor, page.CalldataFloorGas, wantNonFrameFloor)
	}
	if !page.FloorBound || page.FloorWasteGas != 0 {
		t.Fatalf("non-frame floor binding = (%v, %d), want (true, 0)", page.FloorBound, page.FloorWasteGas)
	}

	// Non-frame with higher receipt gas (exec + state > floor) => NOT floor-bound.
	page.GasUsed = wantNonFrameFloor + 30_000
	evaluateTransactionFloor(page)
	if page.FloorBound || page.FloorWasteGas != 0 {
		t.Fatalf("above-floor non-frame tx should not be bound: (%v, %d)", page.FloorBound, page.FloorWasteGas)
	}

	// Frame tx with empty InputData (bytes in VERIFY frame + PQ proof witness in a PROOF frame) cross-checked against spamoor.
	pqSig := make([]byte, 500)
	for i := range pqSig {
		pqSig[i] = 0xab
	}
	ftx := &txtypes.FrameTx{
		ChainID:  uint256.NewInt(7076692741),
		NonceSeq: 0,
		Sender:   common.HexToAddress("0x5555555555555555555555555555555555555555"),
		Frames: []*txtypes.Frame{
			txtypes.ProofFrame(common.HexToAddress("0x6666666666666666666666666666666666666666"), common.HexToHash("0x01").Bytes(), make([]byte, 32), pqSig, 1_000),
			{Mode: txtypes.FrameModeVerify, Flags: txtypes.ApproveExecutionAndPayment, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(0), Data: make([]byte, 64)},
			{Mode: txtypes.FrameModeSender, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(0), Data: nil},
		},
	}

	wantFloor := ftx.CalldataFloorGas()
	wantIntrinsic := ftx.IntrinsicGas()

	framePage := &models.TransactionPageData{
		IsFrameTx:           true,
		FrameCount:          3,
		FrameResultsMissing: false,
		FrameExecGasUsed:    5_000,
		FrameStateGasUsed:   60_000,
		GasUsed:             wantFloor + 60_000,
	}
	applyFrameCalldataCosts(framePage, ftx)

	if framePage.CalldataTotalBytes != 630 {
		t.Fatalf("frame CalldataTotalBytes = %d, want 630", framePage.CalldataTotalBytes)
	}
	if framePage.CalldataAmsterdamFloor != wantFloor || framePage.CalldataFloorGas != wantFloor {
		t.Fatalf("frame floor = (%d, %d), want %d", framePage.CalldataAmsterdamFloor, framePage.CalldataFloorGas, wantFloor)
	}
	wantWaste := wantFloor - (wantIntrinsic + 5_000)
	if !framePage.FloorBound || framePage.FloorWasteGas != wantWaste {
		t.Fatalf("frame floor binding = (%v, %d), want (true, %d)", framePage.FloorBound, framePage.FloorWasteGas, wantWaste)
	}

	// When frame execution exceeds floor => receipt != floor + state => NOT floor-bound.
	framePage.FrameExecGasUsed = wantFloor
	framePage.GasUsed = wantIntrinsic + wantFloor + 60_000
	evaluateTransactionFloor(framePage)
	if framePage.FloorBound || framePage.FloorWasteGas != 0 {
		t.Fatalf("heavy-exec frame tx should not be floor-bound: (%v, %d)", framePage.FloorBound, framePage.FloorWasteGas)
	}
}

func TestFinalizeTransactionPageEvaluatesFloorAfterBlockdbReceiptOrder(t *testing.T) {
	// Simulates buildTransactionPageDataFromBlockdb order: applyFrameCalldataCosts runs
	// before receipt metadata is loaded (GasUsed=0), then applyFrameResults and GasUsed
	// are populated later, and finalizeTransactionPage evaluates floor binding.
	pqSig := make([]byte, 500)
	for i := range pqSig {
		pqSig[i] = 0xcd
	}
	ftx := &txtypes.FrameTx{
		ChainID:  uint256.NewInt(7076692741),
		NonceSeq: 1,
		Sender:   common.HexToAddress("0x5555555555555555555555555555555555555555"),
		Frames: []*txtypes.Frame{
			txtypes.ProofFrame(common.HexToAddress("0x6666666666666666666666666666666666666666"), common.HexToHash("0x01").Bytes(), make([]byte, 32), pqSig, 1_000),
			{Mode: txtypes.FrameModeVerify, Flags: txtypes.ApproveExecutionAndPayment, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(0), Data: make([]byte, 64)},
			{Mode: txtypes.FrameModeSender, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(0), Data: nil},
		},
	}
	wantFloor := ftx.CalldataFloorGas()
	wantIntrinsic := ftx.IntrinsicGas()

	page := &models.TransactionPageData{
		IsFrameTx:           true,
		FrameCount:          3,
		FrameResultsMissing: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0},
			{Index: 1},
			{Index: 2},
		},
	}
	// Step 1: decode envelope before receipt metadata (GasUsed=0 => not bound yet).
	applyFrameCalldataCosts(page, ftx)
	if page.FloorBound || page.FloorWasteGas != 0 {
		t.Fatalf("expected not bound before GasUsed populated: (%v, %d)", page.FloorBound, page.FloorWasteGas)
	}

	// Step 2: blockdb receipt meta populates frame results and GasUsed later.
	applyFrameResults(page, []bdbtypes.FrameReceiptEntry{
		{Status: 1, ExecGasUsed: 1_000, StateGasUsed: 0},
		{Status: 1, ExecGasUsed: 2_000, StateGasUsed: 0},
		{Status: 1, ExecGasUsed: 2_000, StateGasUsed: 60_000},
	})
	page.GasUsed = wantFloor + 60_000

	// Step 3: finalizeTransactionPage must re-evaluate floor binding.
	finalizeTransactionPage(context.Background(), page)
	wantWaste := wantFloor - (wantIntrinsic + 5_000)
	if !page.FloorBound || page.FloorWasteGas != wantWaste {
		t.Fatalf("blockdb-ordered floor eval = (%v, %d), want (true, %d)", page.FloorBound, page.FloorWasteGas, wantWaste)
	}
}

func TestBuildInternalTxsFlagsInnerEcRecoverAndP256Verify(t *testing.T) {
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	ecAddr := common.HexToAddress("0x0000000000000000000000000000000000000001")
	p256Addr := common.HexToAddress("0x0000000000000000000000000000000000000100")

	frames := []bdbtypes.FlatCallFrame{
		// Depth 0 direct call to 0x01 must NOT be counted as an inner precompile call.
		{Depth: 0, Type: bdbtypes.CallTypeCall, From: caller, To: ecAddr, Gas: 100_000, GasUsed: 40_000},
		{Depth: 1, Type: bdbtypes.CallTypeStaticCall, From: caller, To: ecAddr, Gas: 10_000, GasUsed: 3_000, Input: make([]byte, 128)},
		{Depth: 2, Type: bdbtypes.CallTypeStaticCall, From: caller, To: p256Addr, Gas: 10_000, GasUsed: 6_900, Input: make([]byte, 160)},
		// Short input (<4 bytes) targeting ecrecover at depth > 0 must still be flagged and counted.
		{Depth: 2, Type: bdbtypes.CallTypeStaticCall, From: caller, To: ecAddr, Gas: 10_000, GasUsed: 3_000},
	}

	page := &models.TransactionPageData{}
	buildInternalTxsFromBlockdb(context.Background(), page, frames)

	if page.InnerEcRecoverCount != 2 {
		t.Fatalf("InnerEcRecoverCount = %d, want 2", page.InnerEcRecoverCount)
	}
	if page.InnerP256VerifyCount != 1 {
		t.Fatalf("InnerP256VerifyCount = %d, want 1", page.InnerP256VerifyCount)
	}
	if page.InternalTxs[0].IsEcRecover {
		t.Fatalf("depth-0 call should not be flagged as inner ecRecover")
	}
	if !page.InternalTxs[1].IsEcRecover || page.InternalTxs[1].MethodName != "ecRecover" {
		t.Fatalf("frame 1 not flagged as ecRecover: %+v", page.InternalTxs[1])
	}
	if !page.InternalTxs[2].IsP256Verify || page.InternalTxs[2].MethodName != "P256VERIFY" {
		t.Fatalf("frame 2 not flagged as P256VERIFY: %+v", page.InternalTxs[2])
	}
	if !page.InternalTxs[3].IsEcRecover || page.InternalTxs[3].MethodName != "ecRecover" {
		t.Fatalf("short-input frame 3 not flagged as ecRecover: %+v", page.InternalTxs[3])
	}
}

func TestApplyCallTracePrecompileCounts(t *testing.T) {
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	ecAddr := common.HexToAddress("0x0000000000000000000000000000000000000001")
	p256Addr := common.HexToAddress("0x0000000000000000000000000000000000000100")

	frames := []bdbtypes.FlatCallFrame{
		{Depth: 0, Type: bdbtypes.CallTypeCall, From: caller, To: ecAddr},
		{Depth: 1, Type: bdbtypes.CallTypeStaticCall, From: caller, To: ecAddr},
		{Depth: 2, Type: bdbtypes.CallTypeStaticCall, From: caller, To: p256Addr},
		{Depth: 2, Type: bdbtypes.CallTypeStaticCall, From: caller, To: ecAddr},
	}
	rawSSZ, err := dynssz.GetGlobalDynSsz().MarshalSSZ(frames)
	if err != nil {
		t.Fatalf("marshal frames SSZ: %v", err)
	}
	comp := snappy.Encode(nil, rawSSZ)

	page := &models.TransactionPageData{}
	applyCallTracePrecompileCounts(page, comp)
	if page.InnerEcRecoverCount != 2 || page.InnerP256VerifyCount != 1 {
		t.Fatalf("precompile counts = (%d, %d), want (2, 1)", page.InnerEcRecoverCount, page.InnerP256VerifyCount)
	}
}

func TestTransactionTemplatesRenderProgressiveGasAndSigPrecompileUI(t *testing.T) {
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}

	tmpl := templates.GetTemplate(
		"transaction/transaction.html",
		"transaction/events.html",
		"transaction/statechanges.html",
		"transaction/transfers.html",
		"transaction/internaltxs.html",
		"transaction/authorizations.html",
		"transaction/blobs.html",
		"transaction/frames.html",
		"transaction/signatures.html",
	)

	page := &models.TransactionPageData{
		TxHash:                 make([]byte, 32),
		ViewMode:               models.TxViewModeFull,
		TabView:                "overview",
		IsFrameTx:              true,
		FrameCount:             2,
		FrameExecGasUsed:       10_000,
		FrameStateGasUsed:      15_000,
		GasLimit:               600_000,
		GasUsed:                300_000,
		GasUsedPct:             50.0,
		InputData:              []byte{0x00, 0xaa, 0xbb, 0xcc},
		CalldataTotalBytes:     4228,
		CalldataZeroBytes:      64,
		CalldataNonZeroBytes:   4164,
		CalldataStandardGas:    80_000,
		CalldataPragueFloor:    180_000,
		CalldataAmsterdamFloor: 285_000,
		CalldataFloorGas:       285_000,
		FloorBound:             true,
		FloorWasteGas:          195_000,
		InnerEcRecoverCount:    2,
		InnerP256VerifyCount:   1,
		HasTrace:               true,
		InternalTxCount:        2,
		InternalTxs: []*models.TransactionPageDataInternalTx{
			{
				CallIndex:   1,
				Depth:       1,
				CallType:    bdbtypes.CallTypeStaticCall,
				TypeName:    "STATICCALL",
				FromAddr:    make([]byte, 20),
				ToAddr:      common.HexToAddress("0x0000000000000000000000000000000000000001").Bytes(),
				Gas:         10_000,
				GasUsed:     3_000,
				MethodName:  "ecRecover",
				IsEcRecover: true,
			},
			{
				CallIndex:    2,
				Depth:        1,
				CallType:     bdbtypes.CallTypeStaticCall,
				TypeName:     "STATICCALL",
				FromAddr:     make([]byte, 20),
				ToAddr:       common.HexToAddress("0x0000000000000000000000000000000000000100").Bytes(),
				Gas:          10_000,
				GasUsed:      6_900,
				MethodName:   "P256VERIFY",
				IsP256Verify: true,
			},
		},
	}

	var overviewBuf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&overviewBuf, "page", page); err != nil {
		t.Fatalf("render transaction.html overview: %v", err)
	}
	out := overviewBuf.String()
	for _, want := range []string{
		`id="gas-breakdown-collapse"`,
		`class="tx-gas-toggle"`,
		`class="tx-gas-status"`,
		`style="width: 13.33%;"`, // 80k / 600k limit in mini utilization bar
		`style="width: 32.50%;"`, // 195k / 600k limit in mini utilization bar
		"Intrinsic gas",
		"Frame execution",
		"State gas",
		"EIP-7976 floor overhead",
		"Calldata floor comparison",
		"Signature Precompiles:",
		"Inspect trace",
		"1×0 / 3×≠0", // Input Data row reflects displayed InputData slice, not full frame envelope
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered transaction.html missing %q", want)
		}
	}
	if strings.Contains(out, "64×0 / 4164×≠0") {
		t.Fatalf("Input Data row should not display full frame envelope counts alongside primary InputData")
	}
	// Ensure tab header stays clean (no noisy pills in navigation tabs).
	tabStart := strings.Index(out, `id="internaltxs-tab"`)
	if tabStart < 0 {
		t.Fatalf("missing internaltxs-tab in rendered overview")
	}
	tabEnd := strings.Index(out[tabStart:], "</a>")
	tabSnippet := out[tabStart : tabStart+tabEnd]
	if strings.Contains(tabSnippet, "badge") || strings.Contains(tabSnippet, "ecRecover") || strings.Contains(tabSnippet, "P256VERIFY") {
		t.Fatalf("internaltxs tab header should not contain pills: %s", tabSnippet)
	}

	// Negative check: plain ETH transfer must not render the breakdown toggle or drawer.
	plainPage := &models.TransactionPageData{
		TxHash:     make([]byte, 32),
		ViewMode:   models.TxViewModeFull,
		TabView:    "overview",
		GasLimit:   21_000,
		GasUsed:    21_000,
		GasUsedPct: 100.0,
	}
	var plainBuf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&plainBuf, "page", plainPage); err != nil {
		t.Fatalf("render plain transfer: %v", err)
	}
	plainOut := plainBuf.String()
	if strings.Contains(plainOut, `id="gas-breakdown-collapse"`) || strings.Contains(plainOut, `class="tx-gas-toggle"`) {
		t.Fatalf("plain transfer should not render gas breakdown drawer")
	}

	var internalBuf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&internalBuf, "internaltxs", page); err != nil {
		t.Fatalf("render internaltxs.html: %v", err)
	}
	internalOut := internalBuf.String()
	for _, want := range []string{
		"Inner signature precompile calls:",
		"Inner ecrecover precompile call (0x01)",
		"ecRecover",
		"Inner EIP-7951 P256VERIFY precompile call (0x0100)",
		"P256VERIFY",
	} {
		if !strings.Contains(internalOut, want) {
			t.Fatalf("rendered internaltxs.html missing %q", want)
		}
	}
}
