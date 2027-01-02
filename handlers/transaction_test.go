package handlers

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/holiman/uint256"
)

var (
	frameTestSender = common.HexToAddress("0x1111111111111111111111111111111111111111")
	frameTestCallee = common.HexToAddress("0x2222222222222222222222222222222222222222")
)

// frameTestTx is a two-frame transaction: a verifier that approves payment, then the
// call the sender meant to make.
func frameTestTx() *txtypes.FrameTx {
	callee := frameTestCallee

	return &txtypes.FrameTx{
		Sender: frameTestSender,
		Frames: []*txtypes.Frame{
			{Mode: txtypes.FrameModeVerify, Flags: txtypes.ApprovePayment, Value: uint256.NewInt(0)},
			{Mode: txtypes.FrameModeSender, Target: &callee, Value: uint256.NewInt(0)},
		},
	}
}

// The transaction declares its frames and the receipt says what they did. A page built
// from the transaction alone has the first half and must not imply it has the second.
func TestFrameResultsAreMissingUntilAReceiptSuppliesThem(t *testing.T) {
	pageData := &models.TransactionPageData{}
	buildFramesFromEnvelope(pageData, frameTestTx())

	if !pageData.FrameResultsMissing {
		t.Fatal("frames built from the transaction alone have no results yet")
	}

	for i, frame := range pageData.Frames {
		if frame.Status != bdbtypes.FrameStatusUnknown {
			t.Errorf("frame %d status = %d, want the unknown sentinel", i, frame.Status)
		}
	}

	applyFrameResults(pageData, []bdbtypes.FrameReceiptEntry{
		{Status: uint8(txtypes.FrameStatusSuccess), ExecGasUsed: 5000},
		{Status: uint8(txtypes.FrameStatusFailed), ExecGasUsed: 21000},
	})

	if pageData.FrameResultsMissing {
		t.Error("results were supplied, so the page must not still say they are missing")
	}

	if pageData.Frames[0].StatusText != "Success" || pageData.Frames[1].StatusText != "Failed" {
		t.Errorf("statuses = %q/%q, want Success/Failed", pageData.Frames[0].StatusText, pageData.Frames[1].StatusText)
	}

	if pageData.Frames[1].ExecGasUsed != 21000 {
		t.Errorf("frame 1 exec gas = %d, want 21000", pageData.Frames[1].ExecGasUsed)
	}
}

// Once the block a transaction came in is no longer retained, its frames cannot be read
// from it. The receipt reports one result per frame, so it still says how many there
// were and what each did - just not what any of them addressed.
func TestFrameResultsRaiseFramesWithoutTheTransaction(t *testing.T) {
	pageData := &models.TransactionPageData{IsFrameTx: true}

	applyFrameResults(pageData, []bdbtypes.FrameReceiptEntry{
		{Status: uint8(txtypes.FrameStatusSuccess)},
		{Status: uint8(txtypes.FrameStatusSkipped)},
		{Status: uint8(txtypes.FrameStatusSuccess), LogCount: 3},
	})

	if pageData.FrameCount != 3 || len(pageData.Frames) != 3 {
		t.Fatalf("raised %d frames (count %d), want 3", len(pageData.Frames), pageData.FrameCount)
	}

	for i, frame := range pageData.Frames {
		if frame.Index != uint32(i) {
			t.Errorf("frame %d carries index %d", i, frame.Index)
		}

		if frame.HasTarget {
			t.Errorf("frame %d claims a target the receipt does not report", i)
		}
	}

	if pageData.Frames[1].StatusText != "Skipped" {
		t.Errorf("frame 1 = %q, want Skipped", pageData.Frames[1].StatusText)
	}

	if pageData.Frames[2].LogCount != 3 {
		t.Errorf("frame 2 log count = %d, want 3", pageData.Frames[2].LogCount)
	}
}

// A client that reports fewer results than the transaction has frames leaves the rest
// without one. Those frames must not keep a neighbour's result or read as failures.
func TestFramesBeyondTheReceiptKeepNoResult(t *testing.T) {
	pageData := &models.TransactionPageData{}
	buildFramesFromEnvelope(pageData, frameTestTx())

	applyFrameResults(pageData, []bdbtypes.FrameReceiptEntry{
		{Status: uint8(txtypes.FrameStatusSuccess)},
	})

	if pageData.Frames[1].Status != bdbtypes.FrameStatusUnknown {
		t.Errorf("unreported frame status = %d, want the unknown sentinel", pageData.Frames[1].Status)
	}

	if pageData.Frames[1].StatusText != "Unknown" {
		t.Errorf("unreported frame reads as %q, want Unknown", pageData.Frames[1].StatusText)
	}
}

// A frame transaction's logs are the per-frame lists concatenated in frame order, so the
// per-frame counts say which frame emitted each one.
func TestEventsAreAttributedToTheFrameThatEmittedThem(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 0},
			{Index: 2, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 2},
		},
		Events: []*models.TransactionPageDataEvent{
			{EventIndex: 0}, {EventIndex: 1}, {EventIndex: 2},
		},
	}

	attributeEventsToFrames(pageData)

	want := []uint32{0, 2, 2}
	for i, event := range pageData.Events {
		if !event.HasFrame {
			t.Fatalf("event %d was not attributed", i)
		}

		if event.FrameIndex != want[i] {
			t.Errorf("event %d attributed to frame %d, want %d", i, event.FrameIndex, want[i])
		}
	}
}

// A client that reports a partial set of per-frame counts would shift every log after the
// gap onto the wrong frame. No attribution beats a wrong one.
func TestEventsAreNotAttributedWhenTheCountsDisagree(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
		},
		Events: []*models.TransactionPageDataEvent{{EventIndex: 0}, {EventIndex: 1}},
	}

	attributeEventsToFrames(pageData)

	for i, event := range pageData.Events {
		if event.HasFrame {
			t.Errorf("event %d was attributed from counts that do not add up", i)
		}
	}
}

// Without a receipt there are no per-frame counts, so nothing can be attributed.
func TestEventsAreNotAttributedWithoutResults(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx:           true,
		FrameResultsMissing: true,
		Frames:              []*models.TransactionPageDataFrame{{Index: 0, LogCount: 1}},
		Events:              []*models.TransactionPageDataEvent{{EventIndex: 0}},
	}

	attributeEventsToFrames(pageData)

	if pageData.Events[0].HasFrame {
		t.Error("an event was attributed although no receipt reported the frames' logs")
	}
}

// A client that decomposes the transaction traces one root per executed frame, so each
// root and everything below it belongs to that frame. A skipped frame made no call and
// takes no root.
func TestInternalTxsAreAttributedToTheirFrames(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Status: uint8(txtypes.FrameStatusSkipped)},
			{Index: 2, Status: uint8(txtypes.FrameStatusSuccess)},
		},
		InternalTxs: []*models.TransactionPageDataInternalTx{
			{CallIndex: 0, Depth: 0},
			{CallIndex: 1, Depth: 1},
			{CallIndex: 2, Depth: 2},
			{CallIndex: 3, Depth: 0},
		},
	}

	attributeInternalTxsToFrames(pageData)

	want := []uint32{0, 0, 0, 2}
	for i, itx := range pageData.InternalTxs {
		if !itx.HasFrame {
			t.Fatalf("call %d was not attributed", i)
		}

		if itx.FrameIndex != want[i] {
			t.Errorf("call %d attributed to frame %d, want %d", i, itx.FrameIndex, want[i])
		}
	}
}

// A trace whose roots are not the transaction's executed frames says nothing about them,
// and guessing a mapping onto it would name the wrong frame for every call.
func TestInternalTxsAreNotAttributedWhenTheTraceIsNotADecomposition(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess)},
		},
		// One self-addressed placeholder for the whole transaction, as ethrex reports.
		InternalTxs: []*models.TransactionPageDataInternalTx{{CallIndex: 0, Depth: 0}},
	}

	attributeInternalTxsToFrames(pageData)

	if pageData.InternalTxs[0].HasFrame {
		t.Error("a placeholder root must not be read as a frame's calls")
	}
}

// A token transfer is a decoded log, so it belongs to whichever frame emitted that log.
// The transfers are only the subset of logs that decoded as one, so they are keyed on
// the flat event index rather than on their own position.
func TestTokenTransfersAreAttributedToTheirFrames(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx:  true,
		EventCount: 4,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 2},
			{Index: 2, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
		},
		// Only three of the four logs decoded as transfers.
		TokenTransfers: []*models.TransactionPageDataTokenTransfer{
			{TransferIndex: 0, EventIndex: 0},
			{TransferIndex: 1, EventIndex: 2},
			{TransferIndex: 2, EventIndex: 3},
		},
	}

	attributeTokenTransfersToFrames(pageData)

	want := []uint32{0, 1, 2}
	for i, transfer := range pageData.TokenTransfers {
		if !transfer.HasFrame {
			t.Fatalf("transfer %d was not attributed", i)
		}

		if transfer.FrameIndex != want[i] {
			t.Errorf("transfer %d attributed to frame %d, want %d", i, transfer.FrameIndex, want[i])
		}
	}
}

// One log can decode into several transfers - an ERC1155 batch is a single log - and
// they all belong to the frame that emitted it.
func TestTokenTransfersSharingALogShareItsFrame(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx:  true,
		EventCount: 2,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess), LogCount: 1},
		},
		TokenTransfers: []*models.TransactionPageDataTokenTransfer{
			{TransferIndex: 0, EventIndex: 1},
			{TransferIndex: 1, EventIndex: 1},
		},
	}

	attributeTokenTransfersToFrames(pageData)

	for i, transfer := range pageData.TokenTransfers {
		if transfer.FrameIndex != 1 {
			t.Errorf("transfer %d attributed to frame %d, want 1", i, transfer.FrameIndex)
		}
	}
}

// A frame transaction only reaches the chain once its validation frames succeed, so one
// that is on chain ran and paid. Frames within it failing is not the transaction
// reverting - what the other frames did stands.
func TestFrameTransactionWithAFailedFrameIsCompleteNotReverted(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		// What the relational row said before the frames were read.
		Status:       false,
		StatusText:   "Failed",
		RevertReason: "unknown",
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess), RolledBack: true},
			{Index: 2, Status: uint8(txtypes.FrameStatusFailed), RolledBack: true},
			{Index: 3, Status: uint8(txtypes.FrameStatusSkipped)},
		},
	}

	summarizeFrames(pageData)

	if !pageData.Status {
		t.Error("a frame transaction on chain ran and paid, so it did not revert")
	}

	if pageData.StatusText != "Complete" {
		t.Errorf("status = %q, want Complete", pageData.StatusText)
	}

	if !pageData.FrameIncomplete {
		t.Error("frames failed, so the transaction did not do everything it asked for")
	}

	if pageData.RevertReason != "" {
		t.Errorf("revert reason = %q, want none: the transaction did not revert", pageData.RevertReason)
	}

	for _, want := range []string{"1 of 4 frames failed (frame #2)", "1 succeeded but was undone", "1 never ran"} {
		if !strings.Contains(pageData.FrameStatusDetail, want) {
			t.Errorf("status detail %q does not mention %q", pageData.FrameStatusDetail, want)
		}
	}
}

// With every frame succeeding there is nothing to qualify, and the transaction reads as
// an ordinary success.
func TestFrameTransactionWithNoFailuresIsASuccess(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess)},
		},
	}

	summarizeFrames(pageData)

	if !pageData.Status || pageData.StatusText != "Success" {
		t.Errorf("status = %v/%q, want true/Success", pageData.Status, pageData.StatusText)
	}

	if pageData.FrameIncomplete {
		t.Error("no frame failed, so nothing is incomplete")
	}
}

// The expiry frame checks the deadline when the transaction executes, so on an included
// transaction the deadline only says how much room it had left.
func TestExpiryIsMeasuredFromInclusion(t *testing.T) {
	included := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)

	pageData := &models.TransactionPageData{
		HasExpiry:  true,
		BlockTime:  included,
		ExpiryTime: included.Add(30 * time.Minute),
	}

	applyExpiryMargin(pageData)

	if pageData.ExpiryPassed {
		t.Error("the deadline was ahead of the inclusion, so it had not passed")
	}

	if pageData.ExpiryMargin != "30 min." {
		t.Errorf("margin = %q, want 30 min.", pageData.ExpiryMargin)
	}
}

// A deadline already gone when the transaction was included is an anomaly: the frame
// should have rejected it.
func TestExpiryAlreadyPassedAtInclusion(t *testing.T) {
	included := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)

	pageData := &models.TransactionPageData{
		HasExpiry:  true,
		BlockTime:  included,
		ExpiryTime: included.Add(-2 * time.Minute),
	}

	applyExpiryMargin(pageData)

	if !pageData.ExpiryPassed {
		t.Error("the deadline was behind the inclusion, so it had passed")
	}

	if pageData.ExpiryMargin != "2 min." {
		t.Errorf("margin = %q, want 2 min.", pageData.ExpiryMargin)
	}
}

// Without a block time there is nothing to measure against, and no margin is claimed.
func TestExpiryMarginNeedsAnInclusionTime(t *testing.T) {
	pageData := &models.TransactionPageData{HasExpiry: true, ExpiryTime: time.Now()}

	applyExpiryMargin(pageData)

	if pageData.ExpiryMargin != "" {
		t.Errorf("margin = %q, want none without an inclusion time", pageData.ExpiryMargin)
	}
}

// The proof frames are where an account other than the sender agrees to be charged, so
// each claim is named for what it authorises rather than left as opaque bytes.
func TestFrameProofsAreNamedForWhatTheyAuthorise(t *testing.T) {
	paymaster := common.HexToAddress("0x3333333333333333333333333333333333333333")
	contractVerifier := common.HexToAddress("0x4444444444444444444444444444444444444444")
	explicit := common.HexToHash("0xabcd")

	p256Frame, err := txtypes.ProtocolProofFrame(txtypes.P256Verifier, common.BytesToHash(paymaster.Bytes()), explicit)
	if err != nil {
		t.Fatalf("P256 proof frame: %v", err)
	}

	sphincsFrame, err := txtypes.ProtocolProofFrame(txtypes.LeanSphincsVerifier, common.HexToHash("0x1122"), common.Hash{})
	if err != nil {
		t.Fatalf("leanSPHINCS proof frame: %v", err)
	}

	frameTx := frameTestTx()
	frameTx.Frames = append([]*txtypes.Frame{
		txtypes.Secp256k1ProofFrame(frameTestSender),
		p256Frame,
		sphincsFrame,
		txtypes.ProofFrame(contractVerifier, common.HexToHash("0x99"), common.Hash{}, []byte("witness"), 50_000),
	}, frameTx.Frames...)

	pageData := &models.TransactionPageData{
		FromAddr:  frameTestSender.Bytes(),
		PayerAddr: paymaster.Bytes(),
	}

	buildFrameSignatures(pageData, frameTx)
	applySignatureRoles(pageData)

	// The VERIFY and SENDER frames prove no claim.
	if len(pageData.Signatures) != 4 {
		t.Fatalf("built %d entries, want 4", len(pageData.Signatures))
	}

	sender, payer, sphincs, contract := pageData.Signatures[0], pageData.Signatures[1], pageData.Signatures[2], pageData.Signatures[3]

	if sender.SchemeName != "secp256k1" || !sender.SignerIsSender || sender.Role != "the sender, authorising the transaction" {
		t.Errorf("entry 0 = %+v, want the sender's", sender)
	}

	if len(sender.Msg) != 0 || len(sender.Parts) != 3 {
		t.Errorf("entry 0: msg %x, %d parts, want the signature hash and v/r/s", sender.Msg, len(sender.Parts))
	}

	if payer.SchemeName != "P256" || payer.Role != "the paymaster, agreeing to be charged" || !bytes.Equal(payer.Msg, explicit.Bytes()) {
		t.Errorf("entry 1 = %+v, want the paymaster's over an explicit digest", payer)
	}

	// A leanSPHINCS key is a public key's hash and a contract verifier's key is its own
	// business: neither names an account, so the key is shown as it is.
	for _, entry := range []*models.TransactionPageDataSignature{sphincs, contract} {
		if entry.HasSigner || len(entry.Parts) == 0 || entry.Parts[0].Name != "key" {
			t.Errorf("entry %d = %+v, want the key and no signer", entry.Index, entry)
		}

	}

	// A leanSPHINCS proof leads with the public key its claim hashes.
	if len(sphincs.Parts) != 2 || sphincs.Parts[1].Name != "pk" || len(sphincs.Parts[1].Value) != txtypes.LeanSphincsPublicKeyLength {
		t.Errorf("leanSPHINCS parts = %+v, want the key and the public key", sphincs.Parts)
	}

	if len(contract.Parts) != 1 {
		t.Errorf("contract parts = %+v, want the key alone", contract.Parts)
	}

	// The protocol checks a leanSPHINCS proof itself; only a contract verifier's claim is
	// left to what contract code makes of it.
	if sphincs.Role != "a public key's signature, checked by the protocol; names no account" {
		t.Errorf("leanSPHINCS role = %q", sphincs.Role)
	}

	if contract.Role != "a claim for contract code to test with HASCLAIM" {
		t.Errorf("contract role = %q", contract.Role)
	}

	if sphincs.SchemeName != "leanSPHINCS" || len(sphincs.Signature) != txtypes.LeanSphincsProofLength {
		t.Errorf("entry 2 = %q with %d proof bytes", sphincs.SchemeName, len(sphincs.Signature))
	}

	if contract.SchemeName != "contract" || contract.Index != 3 {
		t.Errorf("entry 3 = %q at frame %d, want a contract verifier's at frame 3", contract.SchemeName, contract.Index)
	}

	// A proof frame is charged its whole execution budget.
	wantGas := uint64(txtypes.ProtocolVerifierEntryGas + txtypes.Secp256k1VerifierGas)
	if sender.VerificationGas != wantGas || contract.VerificationGas != 50_000 {
		t.Errorf("verification gas = %d/%d, want %d/50000", sender.VerificationGas, contract.VerificationGas, wantGas)
	}
}

// A balance moves for reasons the numbers alone do not show, so the accounts that had a
// part in the transaction are named.
func TestStateChangeRolesNameTheAccountsThatHadAPart(t *testing.T) {
	sender := common.HexToAddress("0x1111111111111111111111111111111111111111")
	paymaster := common.HexToAddress("0x2222222222222222222222222222222222222222")
	feeRecipient := common.HexToAddress("0x3333333333333333333333333333333333333333")
	bystander := common.HexToAddress("0x4444444444444444444444444444444444444444")

	pageData := &models.TransactionPageData{
		FromAddr:         sender.Bytes(),
		PayerAddr:        paymaster.Bytes(),
		FeeRecipientAddr: feeRecipient.Bytes(),
		StateChanges: []*models.TransactionPageDataStateChangeAccount{
			{Address: sender.Bytes()},
			{Address: paymaster.Bytes()},
			{Address: feeRecipient.Bytes()},
			{Address: bystander.Bytes()},
		},
	}

	annotateStateChangeRoles(pageData)

	for i, want := range []struct{ isSender, isPayer, isFee bool }{
		{isSender: true},
		{isPayer: true},
		{isFee: true},
		{},
	} {
		got := pageData.StateChanges[i]
		if got.IsSender != want.isSender || got.IsPayer != want.isPayer || got.IsFeeRecipient != want.isFee {
			t.Errorf("account %d = sender:%v payer:%v fee:%v, want %v/%v/%v",
				i, got.IsSender, got.IsPayer, got.IsFeeRecipient, want.isSender, want.isPayer, want.isFee)
		}
	}
}

// A sender paying its own fee is the ordinary case and is not worth calling a paymaster.
func TestSenderPayingItsOwnFeeIsNotAPaymaster(t *testing.T) {
	sender := common.HexToAddress("0x1111111111111111111111111111111111111111")

	pageData := &models.TransactionPageData{
		FromAddr:      sender.Bytes(),
		PayerAddr:     sender.Bytes(),
		PayerIsSender: true,
		StateChanges: []*models.TransactionPageDataStateChangeAccount{
			{Address: sender.Bytes()},
		},
	}

	annotateStateChangeRoles(pageData)

	if pageData.StateChanges[0].IsPayer {
		t.Error("the sender paying its own fee is not a paymaster")
	}
}

// EIP-8141 orders a secp256k1 proof v || r || s, with v first - the opposite of
// go-ethereum's r || s || v - so the split has to follow the spec rather than the habit.
func TestSecp256k1SignatureSplitsIntoVRS(t *testing.T) {
	sig := make([]byte, 65)
	sig[0] = 1                    // v
	sig[1], sig[32] = 0xaa, 0xbb  // r, first and last byte
	sig[33], sig[64] = 0xcc, 0xdd // s, first and last byte

	parts := decodeFrameSignature(txtypes.Secp256k1Verifier, sig)
	if len(parts) != 3 {
		t.Fatalf("split into %d parts, want 3", len(parts))
	}

	for i, want := range []struct {
		name        string
		size        int
		first, last byte
	}{
		{"v", 1, 1, 1},
		{"r", 32, 0xaa, 0xbb},
		{"s", 32, 0xcc, 0xdd},
	} {
		got := parts[i]
		if got.Name != want.name || len(got.Value) != want.size {
			t.Errorf("part %d = %q of %d bytes, want %q of %d", i, got.Name, len(got.Value), want.name, want.size)

			continue
		}

		if got.Value[0] != want.first || got.Value[len(got.Value)-1] != want.last {
			t.Errorf("part %q spans the wrong bytes: %x…%x", got.Name, got.Value[0], got.Value[len(got.Value)-1])
		}
	}
}

// A P256 proof carries the public key alongside the signature, which is what the signer
// address is derived from.
func TestP256SignatureSplitsIntoRSAndPublicKey(t *testing.T) {
	parts := decodeFrameSignature(txtypes.P256Verifier, make([]byte, 128))

	names := make([]string, 0, len(parts))
	for _, part := range parts {
		names = append(names, part.Name)

		if len(part.Value) != 32 {
			t.Errorf("part %q is %d bytes, want 32", part.Name, len(part.Value))
		}
	}

	if strings.Join(names, ",") != "r,s,qx,qy" {
		t.Errorf("parts = %v, want r,s,qx,qy", names)
	}
}

// 160-bit leanSPHINCS proof frames (hegota-devnet-1, EIPs#12932, lean-sphincs@27c690a4)
// carry an 82-byte variable-length claim (0x28 || 0x28 || pk[40] || msg[40]) followed by
// the 6,772-byte signature alone (6,854 bytes total).
func TestBuildFrameSignaturesLeanSphincs160(t *testing.T) {
	verifier := txtypes.LeanSphincsVerifier
	sender := common.HexToAddress("0x1111111111111111111111111111111111111111")

	data := make([]byte, utils.LeanSphincs160ClaimLength+utils.LeanSphincs160ProofLength)
	data[0] = utils.LeanSphincs160PublicKeyLength
	data[1] = utils.LeanSphincs160MessageLength
	data[2] = 0xaa
	data[2+utils.LeanSphincs160PublicKeyLength-1] = 0xbb
	// Leave msg[40] as zeros (canonical 40-byte SHAKE256/320 sighash sentinel).
	data[utils.LeanSphincs160ClaimLength] = 0xcc
	data[len(data)-1] = 0xdd

	frameTx := &txtypes.FrameTx{
		Sender: sender,
		Frames: []*txtypes.Frame{
			{
				Mode:   txtypes.FrameModeProof,
				Target: &verifier,
				Limits: txtypes.FrameLimits{Execution: 23_600},
				Data:   data,
			},
		},
	}

	pageData := &models.TransactionPageData{}
	buildFrameSignatures(pageData, frameTx)

	if len(pageData.Signatures) != 1 {
		t.Fatalf("signatures = %d, want 1", len(pageData.Signatures))
	}

	sig := pageData.Signatures[0]
	if sig.SchemeName != "leanSPHINCS" {
		t.Fatalf("scheme = %q, want leanSPHINCS", sig.SchemeName)
	}
	if len(sig.Signature) != utils.LeanSphincs160ProofLength || sig.Signature[0] != 0xcc || sig.Signature[len(sig.Signature)-1] != 0xdd {
		t.Fatalf("signature len=%d first=%x last=%x, want 6772 cc..dd", len(sig.Signature), sig.Signature[0], sig.Signature[len(sig.Signature)-1])
	}
	if len(sig.Msg) != 0 {
		t.Fatalf("zero 40-byte msg sentinel should leave Msg empty, got %d bytes", len(sig.Msg))
	}
	if len(sig.Parts) != 1 || sig.Parts[0].Name != "pk" || len(sig.Parts[0].Value) != utils.LeanSphincs160PublicKeyLength {
		t.Fatalf("parts = %+v, want single 40-byte pk", sig.Parts)
	}
	if sig.Parts[0].Value[0] != 0xaa || sig.Parts[0].Value[39] != 0xbb {
		t.Fatalf("pk bytes mismatch: first=%x last=%x", sig.Parts[0].Value[0], sig.Parts[0].Value[39])
	}
}

// Bytes that are not the length the scheme expects are left whole: carving them up would
// name fields that are not there.
func TestSignatureOfTheWrongLengthIsNotSplit(t *testing.T) {
	if parts := decodeFrameSignature(txtypes.Secp256k1Verifier, make([]byte, 64)); parts != nil {
		t.Errorf("a 64-byte secp256k1 proof was split into %d parts", len(parts))
	}

	// A contract verifier's proof has no shape the protocol knows.
	contractVerifier := common.HexToAddress("0x4444444444444444444444444444444444444444")
	if parts := decodeFrameSignature(contractVerifier, []byte("witness")); parts != nil {
		t.Errorf("a contract verifier's proof was split into %d parts", len(parts))
	}
}

// A frame that fails on its own is a failure, not a batch that rolled back: there is no
// success to lose and nothing went down with it. Marking it rolled back made the page
// show it amber, with a tooltip naming the frame itself as the cause.
func TestALoneFailedFrameIsNotRolledBack(t *testing.T) {
	frames := []*models.TransactionPageDataFrame{
		{Index: 0, Status: uint8(txtypes.FrameStatusSuccess)},
		{Index: 1, Status: uint8(txtypes.FrameStatusFailed), StatusText: "Failed"},
		{Index: 2, Status: uint8(txtypes.FrameStatusSuccess)},
	}

	markRolledBackFrames(frames)

	for i, frame := range frames {
		if frame.RolledBack {
			t.Errorf("frame %d was marked rolled back with no batch to roll back", i)
		}
	}
}

// Inside a batch, only the frame that succeeded had anything taken back from it. The one
// that failed and the one that never ran are told by their own status.
func TestOnlyUndoneSuccessesAreMarkedRolledBack(t *testing.T) {
	frames := []*models.TransactionPageDataFrame{
		{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), AtomicBatch: true},
		{Index: 1, Status: uint8(txtypes.FrameStatusFailed), AtomicBatch: true},
		{Index: 2, Status: uint8(txtypes.FrameStatusSkipped)},
	}

	markRolledBackFrames(frames)

	if !frames[0].RolledBack || frames[0].BatchFailedIndex != 1 {
		t.Errorf("the success before the failure should be undone by frame 1, got %v/%d",
			frames[0].RolledBack, frames[0].BatchFailedIndex)
	}

	if frames[1].RolledBack || frames[2].RolledBack {
		t.Error("the failed and skipped frames say what happened to them themselves")
	}
}

// An assertion frame that fails reverts everything after the validation prefix, not just
// its own atomic batch. The frames it reverted still report the success they earned, so
// nothing but the mode says what happened.
func TestFailedAssertionFrameRevertsTheWholeBody(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			// The validation prefix: a self-verify frame approves payment and ends it.
			{Index: 0, Mode: uint8(txtypes.FrameModeVerify), Flags: txtypes.ApproveExecutionAndPayment, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Mode: uint8(txtypes.FrameModeSender), Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 2, Mode: uint8(txtypes.FrameModeSender), Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 3, Mode: uint8(txtypes.FrameModeAssert), Status: uint8(txtypes.FrameStatusFailed)},
		},
	}

	markRolledBackFrames(pageData.Frames)
	applyFrameBodyReverted(pageData)
	summarizeFrames(pageData)

	if !pageData.FrameBodyReverted {
		t.Fatal("a failed assertion frame reverts the body")
	}

	// The prefix commits even when the body reverts - that is what the payer paid for.
	if pageData.Frames[0].RolledBack {
		t.Error("a validation frame's changes are committed regardless of the body")
	}

	for _, i := range []int{1, 2} {
		if !pageData.Frames[i].RolledBack {
			t.Errorf("frame %d reports success but the body was reverted under it", i)
		}
	}

	// The transaction still ran and paid, so it completed; what the tooltip has to say is
	// that the one failed frame took the body with it.
	if pageData.StatusText != "Complete" {
		t.Errorf("status = %q, want Complete", pageData.StatusText)
	}

	for _, want := range []string{"1 of 4 frames failed (frame #3)", "ASSERT frame among them (execution body reverted)"} {
		if !strings.Contains(pageData.FrameStatusDetail, want) {
			t.Errorf("status detail %q does not mention %q", pageData.FrameStatusDetail, want)
		}
	}
}

// Without the receipt the frames' own results are unknown, but the row still says whether
// any failed and - through the summary the indexer stores as its reason - how many. That
// is stated as a completion, as it would be with the results, never as a revert.
func TestFrameTransactionWithoutResultsIsStatedFromItsRow(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx:    true,
		Status:       false,
		StatusText:   "Failed",
		RevertReason: "2 of 5 frames failed",
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0}, {Index: 1}, {Index: 2}, {Index: 3}, {Index: 4},
		},
		FrameResultsMissing: true,
	}

	applyFrameTxStatus(pageData)

	if !pageData.Status || pageData.StatusText != "Complete" || !pageData.FrameIncomplete {
		t.Errorf("status = %v/%q/incomplete=%v, want Complete", pageData.Status, pageData.StatusText, pageData.FrameIncomplete)
	}

	if pageData.RevertReason != "" {
		t.Errorf("revert reason = %q, want none: the transaction did not revert", pageData.RevertReason)
	}

	if !strings.HasPrefix(pageData.FrameStatusDetail, "2 of 5 frames failed") {
		t.Errorf("status detail %q does not lead with the stored summary", pageData.FrameStatusDetail)
	}

	// A row indexed before the summary was stored says only that some frame failed.
	pageData.Status = false
	pageData.RevertReason = ""

	applyFrameTxStatus(pageData)

	if pageData.StatusText != "Complete" || !strings.HasPrefix(pageData.FrameStatusDetail, "Not every frame") {
		t.Errorf("status = %q, detail %q: want Complete with the unqualified summary", pageData.StatusText, pageData.FrameStatusDetail)
	}

	// A row that reports success had no frame fail.
	pageData.Status = true

	applyFrameTxStatus(pageData)

	if pageData.StatusText != "Success" || pageData.FrameIncomplete {
		t.Errorf("status = %q/incomplete=%v, want Success", pageData.StatusText, pageData.FrameIncomplete)
	}
}

// Without an assertion frame the batch rule applies as before, and the body stands.
func TestBatchUnwindIsNotABodyRevert(t *testing.T) {
	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Mode: uint8(txtypes.FrameModeVerify), Flags: txtypes.ApproveExecutionAndPayment, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 1, Mode: uint8(txtypes.FrameModeSender), AtomicBatch: true, Status: uint8(txtypes.FrameStatusSuccess)},
			{Index: 2, Mode: uint8(txtypes.FrameModeSender), Status: uint8(txtypes.FrameStatusFailed)},
			{Index: 3, Mode: uint8(txtypes.FrameModeSender), Status: uint8(txtypes.FrameStatusSuccess)},
		},
	}

	markRolledBackFrames(pageData.Frames)
	applyFrameBodyReverted(pageData)
	summarizeFrames(pageData)

	if pageData.FrameBodyReverted {
		t.Error("no assertion frame failed, so the body stands")
	}

	if !pageData.Frames[1].RolledBack || pageData.Frames[1].BatchFailedIndex != 2 {
		t.Errorf("the batched success should be undone by frame 2, got %v/%d",
			pageData.Frames[1].RolledBack, pageData.Frames[1].BatchFailedIndex)
	}

	// Outside the batch, and after it, this one survived.
	if pageData.Frames[3].RolledBack {
		t.Error("a frame outside the failed batch keeps its effects")
	}

	if pageData.StatusText != "Complete" {
		t.Errorf("status = %q, want Complete", pageData.StatusText)
	}
}

// envelopeTx is a frame transaction in a chosen envelope shape, carrying nothing but what
// the shape itself contributes.
func envelopeTx(extensions txtypes.FrameExtensions) *txtypes.FrameTx {
	target := frameTestCallee

	return &txtypes.FrameTx{
		Extensions: extensions,
		ChainID:    uint256.NewInt(1),
		Sender:     frameTestSender,
		NonceSeq:   4,
		Frames: []*txtypes.Frame{{
			Mode:   txtypes.FrameModeSender,
			Target: &target,
			Limits: txtypes.FrameLimits{Execution: 21000},
			Value:  uint256.NewInt(0),
		}},
		Fees: txtypes.FrameFees{
			GasTipCap:  uint256.NewInt(1),
			GasFeeCap:  uint256.NewInt(2),
			BlobFeeCap: uint256.NewInt(0),
		},
	}
}

// A chain can run EIP-8250 or not, so which envelope extensions a payload used is a
// property of the transaction. The badge naming them is read off the envelope.
func TestEnvelopeShapeIsNamedFromTheTransaction(t *testing.T) {
	for _, tc := range []struct {
		extensions txtypes.FrameExtensions
		want       string
	}{
		{0, "8141"},
		{txtypes.FrameExtKeyedNonces, "8141+8250"},
		{txtypes.FrameExtAll, "8141+8250"},
	} {
		pageData := &models.TransactionPageData{}
		applyFrameTxEnvelope(pageData, envelopeTx(tc.extensions))

		if pageData.FrameExtensions != tc.want {
			t.Errorf("extensions = %q, want %q", pageData.FrameExtensions, tc.want)
		}

		if got := pageData.FrameHasKeyedNonces; got != tc.extensions.Has(txtypes.FrameExtKeyedNonces) {
			t.Errorf("%s: keyed nonces = %v", tc.want, got)
		}
	}
}

// A transaction sequenced in a nonce domain of its own does not run against the sender's
// account nonce, so the keys it selects are what the sequence number means.
func TestKeyedNoncesNameTheDomainsTheySequenceIn(t *testing.T) {
	frameTx := envelopeTx(txtypes.FrameExtKeyedNonces)
	frameTx.NonceKeys = []*uint256.Int{uint256.NewInt(7), uint256.NewInt(9)}

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, frameTx)

	if pageData.NonceIsAccount {
		t.Error("a transaction selecting key 7 is not sequenced against the account nonce")
	}

	if len(pageData.NonceKeys) != 2 || pageData.NonceKeys[0].Key != "0x7" || pageData.NonceKeys[1].Key != "0x9" {
		t.Errorf("nonce keys = %v, want [0x7 0x9]", pageData.NonceKeys)
	}
}

// A key is a 256-bit identifier, and applications are meant to derive it from something
// like a nullifier, so the usual key fills the full width. Sixteen of those are allowed in
// one transaction, so the inline form is bounded while the full value stays available.
func TestFullWidthNonceKeysAreAbbreviatedInline(t *testing.T) {
	full := uint256.MustFromHex("0x6f5d3ab1c2d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e")

	frameTx := envelopeTx(txtypes.FrameExtKeyedNonces)
	frameTx.NonceKeys = []*uint256.Int{full}

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, frameTx)

	key := pageData.NonceKeys[0]
	if key.Key != full.Hex() {
		t.Errorf("key = %s, want the full %s", key.Key, full.Hex())
	}

	if len(key.Short) > 15 {
		t.Errorf("inline form %q is %d characters, want no more than 15", key.Short, len(key.Short))
	}

	if !strings.HasPrefix(key.Short, "0x6f5d3a") || !strings.HasSuffix(key.Short, "6d7e") {
		t.Errorf("inline form = %q, want it to keep both ends of the key", key.Short)
	}
}

// A key short enough to read whole is not abbreviated, so nothing is hidden needlessly.
func TestShortNonceKeysAreNotAbbreviated(t *testing.T) {
	frameTx := envelopeTx(txtypes.FrameExtKeyedNonces)
	frameTx.NonceKeys = []*uint256.Int{uint256.NewInt(7)}

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, frameTx)

	if got := pageData.NonceKeys[0].Short; got != "0x7" {
		t.Errorf("inline form = %q, want the key itself", got)
	}
}

// The account nonce is selected by an empty key set. It is sequenced no differently from
// a transaction predating keyed nonces - and the page says nothing about domains for it.
func TestAccountNonceKeySetNamesNoKeys(t *testing.T) {
	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, envelopeTx(txtypes.FrameExtKeyedNonces))

	if !pageData.NonceIsAccount {
		t.Error("an empty key set is not read as the account nonce")
	}

	if len(pageData.NonceKeys) != 0 {
		t.Errorf("nonce keys = %v, want none to be named", pageData.NonceKeys)
	}
}

// A max_fee budget is shown as such.
func TestFrameMaxFeeIsShown(t *testing.T) {
	budget := envelopeTx(0)
	budget.Fees.MaxFee = uint256.NewInt(3e15)

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, budget)

	if !pageData.FrameHasMaxFee || pageData.FrameMaxFee != 0.003 {
		t.Errorf("max fee = %v (shown %v), want 0.003 ETH", pageData.FrameMaxFee, pageData.FrameHasMaxFee)
	}
}

// A frame can only read a root a verifier frame checked up front, so the references those
// frames carry are listed whether or not a later frame went on to use them.
func TestRecentRootsAreListedAsChecked(t *testing.T) {
	references := []*txtypes.RecentRootReference{
		{SourceID: common.HexToHash("0xaa"), Slot: 1234, Root: common.HexToHash("0xbb")},
		{SourceID: common.HexToHash("0xcc"), Slot: 1235, Root: common.HexToHash("0xdd")},
	}

	frameTx := envelopeTx(0)
	frameTx.Frames = append([]*txtypes.Frame{
		txtypes.RecentRootVerifyFrame(references, txtypes.RecentRootVerifyGas(len(references))),
	}, frameTx.Frames...)

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, frameTx)

	if len(pageData.FrameRecentRoots) != 2 {
		t.Fatalf("roots = %d, want 2", len(pageData.FrameRecentRoots))
	}

	first := pageData.FrameRecentRoots[0]
	if first.Index != 0 || first.Slot != 1234 {
		t.Errorf("first root = index %d slot %d, want index 0 slot 1234", first.Index, first.Slot)
	}

	if !strings.EqualFold(common.BytesToHash(first.Root).Hex(), common.HexToHash("0xbb").Hex()) {
		t.Errorf("first root = %x, want ...bb", first.Root)
	}

	if pageData.FrameRecentRoots[1].Index != 1 {
		t.Errorf("second root index = %d, want 1", pageData.FrameRecentRoots[1].Index)
	}
}

// A transaction with no recent root verifier frame has no section to show.
func TestNoRecentRootsWithoutVerifierFrame(t *testing.T) {
	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, envelopeTx(0))

	if pageData.FrameRecentRoots != nil {
		t.Errorf("roots = %v, want none", pageData.FrameRecentRoots)
	}
}

// Storage on the protocol's own accounts is written by the transaction's validation
// rather than by any frame, so those accounts are named for what they are.
func TestProtocolAccountsAreNamedInStateChanges(t *testing.T) {
	pageData := &models.TransactionPageData{
		FromAddr: frameTestSender.Bytes(),
		StateChanges: []*models.TransactionPageDataStateChangeAccount{
			{Address: txtypes.NonceManager.Bytes()},
			{Address: txtypes.RecentRootAddress.Bytes()},
			{Address: frameTestCallee.Bytes()},
		},
	}

	annotateStateChangeRoles(pageData)

	if got := pageData.StateChanges[0].PredeployName; got != "NONCE_MANAGER" {
		t.Errorf("keyed nonce storage = %q, want NONCE_MANAGER", got)
	}

	if got := pageData.StateChanges[1].PredeployName; got != "RECENT_ROOTS" {
		t.Errorf("recent root storage = %q, want RECENT_ROOTS", got)
	}

	if got := pageData.StateChanges[2].PredeployName; got != "" {
		t.Errorf("an ordinary account = %q, want no name", got)
	}
}

// A dependency frame calls nobody: it has neither a caller nor a target, and its data is
// read as the triples it declares rather than as calldata with a selector.
func TestDependencyFramesListWhatTheBlockHasToProve(t *testing.T) {
	explicit := common.HexToHash("0xabcd")
	key := common.HexToHash("0x1122")

	frameTx := frameTestTx()
	frameTx.Frames = append([]*txtypes.Frame{
		txtypes.DependencyFrame(
			txtypes.FrameDependency{Scheme: txtypes.DepSchemeLeanSphincs, VerificationKey: key},
			txtypes.FrameDependency{Scheme: txtypes.DepSchemeLeanSphincs, DataHash: explicit, VerificationKey: key},
		),
	}, frameTx.Frames...)

	pageData := &models.TransactionPageData{}
	buildFramesFromEnvelope(pageData, frameTx)

	frame := pageData.Frames[0]

	if !frame.IsDependency || frame.ModeName != "DEP_VERIFY" || frame.Species != "Dependencies" {
		t.Fatalf("dependency frame read as mode %q, species %q", frame.ModeName, frame.Species)
	}

	if frame.HasTarget || len(frame.TargetAddr) != 0 || len(frame.CallerAddr) != 0 {
		t.Error("a dependency frame runs no code, so it has no caller and no target")
	}

	if len(frame.MethodID) != 0 {
		t.Error("a dependency frame's data is not calldata and has no selector")
	}

	if len(frame.Dependencies) != 2 {
		t.Fatalf("got %d dependencies, want 2", len(frame.Dependencies))
	}

	if dep := frame.Dependencies[0]; !dep.SignsTransaction || dep.SchemeName != "leanSPHINCS" ||
		!bytes.Equal(dep.VerificationKey, key.Bytes()) {
		t.Errorf("first dependency read as %+v", dep)
	}

	if dep := frame.Dependencies[1]; dep.SignsTransaction || !bytes.Equal(dep.DataHash, explicit.Bytes()) {
		t.Errorf("second dependency read as %+v", dep)
	}

	// The frames after it keep their own callers and targets.
	if next := pageData.Frames[1]; !next.HasTarget || next.IsDependency {
		t.Error("the frame after a dependency frame lost its target")
	}
}

// A dependency is an authorisation whose signature never reaches the chain, so it is
// listed with what was signed and the key, and without signature bytes.
func TestDependenciesAreListedWithTheSignatures(t *testing.T) {
	explicit := common.HexToHash("0xabcd")

	frameTx := frameTestTx()
	frameTx.Frames = append([]*txtypes.Frame{
		txtypes.Secp256k1ProofFrame(frameTestSender),
		txtypes.DependencyFrame(
			txtypes.FrameDependency{Scheme: txtypes.DepSchemeLeanSphincs, VerificationKey: common.HexToHash("0x1122")},
			txtypes.FrameDependency{Scheme: txtypes.DepSchemeLeanSphincs, DataHash: explicit, VerificationKey: common.HexToHash("0x1122")},
		),
	}, frameTx.Frames...)

	pageData := &models.TransactionPageData{}
	buildFrameSignatures(pageData, frameTx)

	if len(pageData.Signatures) != 3 {
		t.Fatalf("got %d entries, want the proof and both dependencies", len(pageData.Signatures))
	}

	dep := pageData.Signatures[1]
	if dep.Index != 1 || dep.SchemeName != "leanSPHINCS" || dep.HasSigner || len(dep.Signature) != 0 {
		t.Errorf("dependency listed as %+v", dep)
	}

	if len(dep.Msg) != 0 {
		t.Error("a zero data hash stands for the signature hash and is not an explicit digest")
	}

	if !bytes.Equal(pageData.Signatures[2].Msg, explicit.Bytes()) {
		t.Error("an explicit data hash must be shown as what the dependency signs")
	}

	// The role is the dependency's own and is not rewritten from the accounts involved.
	applySignatureRoles(pageData)

	if dep.Role != "a dependency the block proves; its signature never reaches the chain" {
		t.Errorf("dependency role rewritten to %q", dep.Role)
	}
}

// The single-use form of a keyed nonce carries the maximum sequence, which is a marker
// rather than a position in a sequence.
func TestSingleUseNonceIsNamedRatherThanNumbered(t *testing.T) {
	frameTx := frameTestTx().WithSingleUseNonceKeys([]*uint256.Int{uint256.NewInt(7)})

	pageData := &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, frameTx)

	if !pageData.NonceSingleUse || pageData.NonceIsAccount {
		t.Errorf("single use %v, account nonce %v", pageData.NonceSingleUse, pageData.NonceIsAccount)
	}

	sequenced := frameTestTx().WithNonceKeys([]*uint256.Int{uint256.NewInt(7)}, 3)

	pageData = &models.TransactionPageData{}
	applyFrameTxEnvelope(pageData, sequenced)

	if pageData.NonceSingleUse {
		t.Error("a keyed nonce at an ordinary sequence is not single use")
	}
}

// Proof and dependency frame roots carry claims or dependency declarations rather than
// calldata, so their leading bytes must not be read as a method selector; a dependency
// frame also runs no code and drops any placeholder caller/callee addresses.
func TestProofAndDependencyFrameRootCallsAreNotDecodedAsCalls(t *testing.T) {
	placeholderAddr := common.HexToAddress("0xdead").Bytes()

	pageData := &models.TransactionPageData{
		IsFrameTx: true,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: uint8(txtypes.FrameStatusSuccess), IsProof: true, ProofVerifierName: "SECP256K1"},
			{Index: 1, Status: uint8(txtypes.FrameStatusSuccess), IsDependency: true},
			{Index: 2, Status: uint8(txtypes.FrameStatusSuccess)},
		},
		InternalTxs: []*models.TransactionPageDataInternalTx{
			{CallIndex: 0, Depth: 0, MethodID: []byte{0, 0, 0, 0}, MethodName: "lookedUp", MethodSignature: "lookedUp()"},
			{CallIndex: 1, Depth: 0, FromAddr: txtypes.EntryPoint.Bytes(), FromIsContract: true, ToAddr: placeholderAddr, ToIsContract: true, MethodID: []byte{0x10, 0, 0, 0}, MethodName: "fakeMethod", MethodSignature: "fakeMethod()", DecodedCalldata: []*utils.DecodedCalldataParam{{Name: "a"}}},
			{CallIndex: 2, Depth: 0, MethodID: []byte{1, 2, 3, 4}, MethodName: "transfer"},
		},
	}

	attributeInternalTxsToFrames(pageData)

	if proof := pageData.InternalTxs[0]; proof.MethodName != "SECP256K1 proof" || len(proof.MethodID) != 0 || proof.MethodSignature != "" {
		t.Errorf("proof root named %q with selector %x", proof.MethodName, proof.MethodID)
	}

	dep := pageData.InternalTxs[1]
	if dep.MethodName != "dependencies" || len(dep.MethodID) != 0 || dep.MethodSignature != "" || len(dep.DecodedCalldata) != 0 {
		t.Errorf("dependency root decoded as %q with selector %x, sig %q, params %d", dep.MethodName, dep.MethodID, dep.MethodSignature, len(dep.DecodedCalldata))
	}
	if len(dep.FromAddr) != 0 || dep.FromIsContract || len(dep.ToAddr) != 0 || dep.ToIsContract {
		t.Errorf("dependency root kept addresses from=%x to=%x", dep.FromAddr, dep.ToAddr)
	}

	if call := pageData.InternalTxs[2]; call.MethodName != "transfer" {
		t.Errorf("an ordinary frame's root call was renamed to %q", call.MethodName)
	}
}
