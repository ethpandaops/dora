package utils

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/holiman/uint256"
)

func TestComputeNonFrameCalldataCostsMatchesGethFloorDataGas(t *testing.T) {
	// 10 zero bytes + 5 non-zero bytes => 15 bytes total.
	data := append(make([]byte, 10), 0xaa, 0xbb, 0xcc, 0xdd, 0xee)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	val := uint256.NewInt(0)

	got := ComputeNonFrameCalldataCosts(from, &to, val, data, nil, nil)
	if got.ZeroBytes != 10 || got.NonZeroBytes != 5 || got.TotalBytes != 15 {
		t.Fatalf("unexpected byte counts: %+v", got)
	}
	if got.PragueTokens != 30 {
		t.Fatalf("prague tokens = %d, want 30", got.PragueTokens)
	}
	if got.PragueFloor != 21_000+30*10 {
		t.Fatalf("prague floor = %d, want %d", got.PragueFloor, 21_000+30*10)
	}

	// Cross-check StandardGas, PragueFloor, and AmsterdamFloor against geth core.IntrinsicGas & core.FloorDataGas.
	gethStd, err := core.IntrinsicGas(data, nil, nil, from, &to, val, amsterdamFloorRules)
	if err != nil {
		t.Fatalf("core.IntrinsicGas(Amsterdam): %v", err)
	}
	if got.StandardGas != gethStd {
		t.Fatalf("standard gas = %d, geth IntrinsicGas(Amsterdam) = %d", got.StandardGas, gethStd)
	}

	gethPragueFloor, err := core.FloorDataGas(pragueFloorRules, from, &to, val, data, nil)
	if err != nil {
		t.Fatalf("core.FloorDataGas(Prague): %v", err)
	}
	if got.PragueFloor != gethPragueFloor {
		t.Fatalf("prague floor = %d, geth FloorDataGas(Prague) = %d", got.PragueFloor, gethPragueFloor)
	}

	gethAmsterdamFloor, err := core.FloorDataGas(amsterdamFloorRules, from, &to, val, data, nil)
	if err != nil {
		t.Fatalf("core.FloorDataGas(Amsterdam): %v", err)
	}
	if got.AmsterdamFloor != gethAmsterdamFloor {
		t.Fatalf("amsterdam floor = %d, geth FloorDataGas(Amsterdam) = %d", got.AmsterdamFloor, gethAmsterdamFloor)
	}
}

func TestComputeFrameTxCalldataCostsMatchesSpamoor(t *testing.T) {
	target := common.HexToAddress("0x4444444444444444444444444444444444444444")
	pqSig := make([]byte, 4164)
	for i := range pqSig {
		pqSig[i] = 0xab
	}
	ftx := &txtypes.FrameTx{
		ChainID:  uint256.NewInt(7076692741),
		NonceSeq: 0,
		Sender:   common.HexToAddress("0x5555555555555555555555555555555555555555"),
		Frames: []*txtypes.Frame{
			txtypes.ProofFrame(common.HexToAddress("0x6666666666666666666666666666666666666666"), common.HexToHash("0x01"), common.Hash{}, pqSig, 100_000),
			{Mode: txtypes.FrameModeVerify, Flags: txtypes.ApproveExecutionAndPayment, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(0), Data: make([]byte, 64)},
			{Mode: txtypes.FrameModeSender, Target: &target, Limits: txtypes.FrameLimits{Execution: 100_000}, Value: uint256.NewInt(1), Data: []byte{0x01, 0x02, 0x03, 0x04}},
		},
	}

	b := ComputeFrameTxCalldataCosts(ftx)
	if b.StandardGas != ftx.IntrinsicGas() {
		t.Fatalf("frame StandardGas = %d, want FrameTx.IntrinsicGas() = %d", b.StandardGas, ftx.IntrinsicGas())
	}
	if b.AmsterdamFloor != ftx.CalldataFloorGas() {
		t.Fatalf("frame AmsterdamFloor = %d, want FrameTx.CalldataFloorGas() = %d", b.AmsterdamFloor, ftx.CalldataFloorGas())
	}

	// Floor binds in spamoor/EIP-8141 model even when state gas is large, because receipt = max(exec, floor) + state.
	sumExec := uint64(10_000)
	sumState := uint64(120_000)
	bound, waste := EvaluateFrameTxFloor(b, true, sumExec, sumState, b.AmsterdamFloor+sumState)
	wantWaste := b.AmsterdamFloor - (b.StandardGas + sumExec)
	if !bound || waste != wantWaste {
		t.Fatalf("frame floor bound = (%v, %d), want (true, %d)", bound, waste, wantWaste)
	}

	// When execution gas exceeds floor, receipt = intrinsic + sumExec + sumState != floor + sumState => NOT floor-bound.
	heavyExec := b.AmsterdamFloor
	bound, waste = EvaluateFrameTxFloor(b, true, heavyExec, sumState, b.StandardGas+heavyExec+sumState)
	if bound || waste != 0 {
		t.Fatalf("heavy-exec frame tx should not be floor-bound: (%v, %d)", bound, waste)
	}
}

func TestEvaluateNonFrameFloor(t *testing.T) {
	payload := make([]byte, 256)
	for i := range payload {
		payload[i] = 0x55
	}
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	nf := ComputeNonFrameCalldataCosts(from, &to, uint256.NewInt(0), payload, nil, nil)

	// Receipt == floor => bound, waste 0 (unfloored exec gas unknown from callTracer root).
	bound, waste := EvaluateNonFrameFloor(nf, nf.AmsterdamFloor)
	if !bound || waste != 0 {
		t.Fatalf("exact floor match = (%v, %d), want (true, 0)", bound, waste)
	}

	// Receipt > floor (exec + state > floor) => NOT floor-bound.
	bound, waste = EvaluateNonFrameFloor(nf, nf.AmsterdamFloor+5000)
	if bound || waste != 0 {
		t.Fatalf("above floor = (%v, %d), want (false, 0)", bound, waste)
	}
}

func TestPrecompileDetectionAndInnerOnlyTraceCounting(t *testing.T) {
	ecAddr := common.HexToAddress("0x0000000000000000000000000000000000000001")
	p256Addr := common.HexToAddress("0x0000000000000000000000000000000000000100")
	otherAddr := common.HexToAddress("0x0000000000000000000000000000000000000002")

	if !IsEcRecoverAddress(ecAddr[:]) || IsP256VerifyAddress(ecAddr[:]) {
		t.Fatalf("ecrecover detection mismatch")
	}
	if !IsP256VerifyAddress(p256Addr[:]) || IsEcRecoverAddress(p256Addr[:]) {
		t.Fatalf("P256VERIFY detection mismatch")
	}
	if IsEcRecoverAddress(otherAddr[:]) || IsP256VerifyAddress(otherAddr[:]) {
		t.Fatalf("non-sig precompile should not match")
	}
	info := GetPrecompileInfo(p256Addr[:])
	if info == nil || info.Name != "P256VERIFY" || info.Address != 0x0100 || info.Index != 0 {
		t.Fatalf("GetPrecompileInfo(0x100) = %+v, want P256VERIFY addr=0x0100 index=0", info)
	}

	// Depth == 0 direct call to 0x01 must NOT be counted as an inner precompile call.
	frames := []bdbtypes.FlatCallFrame{
		{Depth: 0, To: ecAddr},
		{Depth: 1, To: ecAddr},
		{Depth: 2, To: ecAddr},
		{Depth: 2, To: p256Addr},
	}
	counts := CountInnerSigPrecompiles(frames)
	if counts.EcRecover != 2 || counts.P256Verify != 1 {
		t.Fatalf("inner counts = %+v, want {EcRecover:2 P256Verify:1}", counts)
	}
}

func TestLeanXMSSVerifierAnd160BitLeanSphincsConstants(t *testing.T) {
	verifier := common.HexToAddress("0x0435CdB9d078c10dD7bf49838f916C1A260c8483")
	if !IsLeanXMSSVerifierAddress(verifier[:]) {
		t.Fatalf("expected %s to match IsLeanXMSSVerifierAddress", verifier.Hex())
	}
	if IsLeanXMSSVerifierAddress(common.HexToAddress("0x0000A087e18201ADFAb5f03b33Cb571F7E158344").Bytes()) {
		t.Fatalf("unexpected match for non-verifier address")
	}
	if IsLeanXMSSVerifierAddress([]byte{0x04, 0x35}) {
		t.Fatalf("unexpected match for short slice")
	}
	if LeanSphincs160PublicKeyLength != 40 || LeanSphincs160MessageLength != 40 || LeanSphincs160ClaimLength != 82 || LeanSphincs160SignatureLength != 6772 || LeanSphincs160ProofLength != 6772 {
		t.Fatalf("unexpected 160-bit leanSPHINCS lengths: pk=%d msg=%d claim=%d sig=%d proof=%d",
			LeanSphincs160PublicKeyLength, LeanSphincs160MessageLength, LeanSphincs160ClaimLength, LeanSphincs160SignatureLength, LeanSphincs160ProofLength)
	}
}
