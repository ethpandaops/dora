package handlers

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/dora/templates"
	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/holiman/uint256"
)

// buildProofTestTx constructs a hegota-devnet-1 7-field frame transaction: the sender's
// secp256k1 proof over the signature hash, a paymaster's secp256k1 proof over an explicit
// message, then a VERIFY and a SENDER frame.
func buildProofTestTx(t *testing.T, nonceKeys []*uint256.Int) []byte {
	t.Helper()

	sender := common.HexToAddress("0x62d283fe6939c01fc88f02c6d2c9a547cc3e2656")
	paymaster := common.HexToAddress("0xa73f4844aa04f08e6b016fb629647911b9f017a8")
	target := common.HexToAddress("0x0000000000000000000000000000000000001234")

	payerFrame, err := txtypes.ProtocolProofFrame(
		txtypes.Secp256k1Verifier,
		common.BytesToHash(paymaster.Bytes()).Bytes(),
		common.HexToHash("0xabcd").Bytes(),
	)
	if err != nil {
		t.Fatalf("paymaster proof frame: %v", err)
	}

	ftx := &txtypes.FrameTx{
		ChainID:   uint256.NewInt(1),
		NonceKeys: nonceKeys,
		NonceSeq:  0,
		Sender:    sender,
		Frames: []*txtypes.Frame{
			txtypes.Secp256k1ProofFrame(sender),
			payerFrame,
			{
				Mode:   txtypes.FrameModeVerify,
				Flags:  txtypes.ApproveExecutionAndPayment,
				Limits: txtypes.FrameLimits{Execution: 100_000, State: 400_000},
				Value:  uint256.NewInt(0),
			},
			{
				Mode:   txtypes.FrameModeSender,
				Target: &target,
				Limits: txtypes.FrameLimits{Execution: 21_000, State: 400_000},
				Value:  uint256.NewInt(0),
			},
		},
		Fees: txtypes.FrameFees{
			MaxFee:    uint256.NewInt(1_000_000_000_000_000),
			GasTipCap: uint256.NewInt(1_000_000_000),
		},
	}

	raw, err := txtypes.NewTx(ftx).MarshalBinary()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return raw
}

func TestProofFramesAreDecoded(t *testing.T) {
	raw := buildProofTestTx(t, nil)

	tx := new(txtypes.Transaction)
	if err := tx.UnmarshalBinary(raw); err != nil {
		t.Fatalf("decode: %v", err)
	}

	frameTx := tx.Inner().(*txtypes.FrameTx)
	if frameTx.Extensions != 0 {
		t.Fatalf("empty nonce_keys decoded with Extensions = %v, want 0", frameTx.Extensions)
	}

	pageData := &models.TransactionPageData{}
	buildFramesFromEnvelope(pageData, frameTx)
	applyFrameTxEnvelope(pageData, frameTx)

	if pageData.FrameExtensions != "8141" || !pageData.NonceIsAccount || len(pageData.NonceKeys) != 0 {
		t.Fatalf("base 8141 envelope: extensions=%q nonceIsAccount=%v nonceKeys=%d",
			pageData.FrameExtensions, pageData.NonceIsAccount, len(pageData.NonceKeys))
	}

	if len(pageData.Frames) != 4 {
		t.Fatalf("got %d frames", len(pageData.Frames))
	}

	sender, payer := pageData.Frames[0], pageData.Frames[1]

	for _, frame := range []*models.TransactionPageDataFrame{sender, payer} {
		if !frame.IsProof || frame.Mode != 3 || frame.ModeName != "Proof" || frame.Species != "Proof" {
			t.Fatalf("frame %d: proof=%v mode=%d modeName=%q species=%q", frame.Index, frame.IsProof, frame.Mode, frame.ModeName, frame.Species)
		}

		if !bytes.Equal(frame.CallerAddr, txtypes.EntryPoint.Bytes()) || frame.CallerLabel != "ENTRY_POINT" || len(frame.MethodID) != 0 {
			t.Fatalf("frame %d: caller %x (%q), method id %x", frame.Index, frame.CallerAddr, frame.CallerLabel, frame.MethodID)
		}
	}

	if sender.ProofVerifierName != "SECP256K1" || sender.TargetLabel != "SECP256K1_VERIFIER" ||
		!sender.ProofMsgIsSigHash || sender.ProofLen != txtypes.Secp256k1ProofLength ||
		!bytes.Equal(sender.ProofKey, common.BytesToHash(frameTx.Sender.Bytes()).Bytes()) {
		t.Fatalf("sender proof frame: %+v", sender)
	}

	if payer.ProofVerifierName != "SECP256K1" || payer.ProofMsgIsSigHash ||
		payer.ProofLen != txtypes.Secp256k1ProofLength ||
		!bytes.Equal(payer.ProofMsg, common.HexToHash("0xabcd").Bytes()) {
		t.Fatalf("paymaster proof frame: %+v", payer)
	}

	// The proof frames lead the self-relayed shape without being part of it.
	if pageData.FrameShape != "Self-relayed" || pageData.FrameValidationCount != 3 {
		t.Fatalf("shape %q, validation prefix %d", pageData.FrameShape, pageData.FrameValidationCount)
	}

	if pageData.Frames[2].IsProof || pageData.Frames[2].ModeName != "Verify" {
		t.Fatalf("frame 2: %+v", pageData.Frames[2])
	}

	// Non-empty nonce_keys decode as EIP-8250 keyed nonces on the same 7-field wire layout.
	keyedRaw := buildProofTestTx(t, []*uint256.Int{uint256.NewInt(7)})
	keyedTx := new(txtypes.Transaction)
	if err := keyedTx.UnmarshalBinary(keyedRaw); err != nil {
		t.Fatalf("decode keyed: %v", err)
	}
	keyedFrameTx := keyedTx.Inner().(*txtypes.FrameTx)
	if keyedFrameTx.Extensions != txtypes.FrameExtKeyedNonces {
		t.Fatalf("non-empty nonce_keys decoded with Extensions = %v, want FrameExtKeyedNonces", keyedFrameTx.Extensions)
	}
	keyedPage := &models.TransactionPageData{}
	applyFrameTxEnvelope(keyedPage, keyedFrameTx)
	if keyedPage.FrameExtensions != "8141+8250" || keyedPage.NonceIsAccount || len(keyedPage.NonceKeys) != 1 || keyedPage.NonceKeys[0].Key != "0x7" {
		t.Fatalf("keyed 8141+8250 envelope: extensions=%q nonceIsAccount=%v nonceKeys=%+v",
			keyedPage.FrameExtensions, keyedPage.NonceIsAccount, keyedPage.NonceKeys)
	}
}

func TestTransactionNonceRowGuardsEmptyNonceKeys(t *testing.T) {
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

	t.Run("frame tx without envelope omits dangling nonce keys text", func(t *testing.T) {
		page := &models.TransactionPageData{
			TxHash:         make([]byte, 32),
			ViewMode:       models.TxViewModeFull,
			TabView:        "overview",
			IsFrameTx:      true,
			Nonce:          42,
			NonceIsAccount: false,
			NonceKeys:      nil,
			Frames: []*models.TransactionPageDataFrame{
				{Index: 0, ModeName: "Verify"},
			},
		}

		var overviewBuf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&overviewBuf, "page", page); err != nil {
			t.Fatalf("render transaction page: %v", err)
		}
		if strings.Contains(overviewBuf.String(), "in nonce key") {
			t.Fatalf("unexpected dangling nonce-key suffix when NonceKeys is empty")
		}

		var framesBuf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&framesBuf, "frames", page); err != nil {
			t.Fatalf("render frames tab: %v", err)
		}
		if strings.Contains(framesBuf.String(), "0 keys") {
			t.Fatalf("unexpected 0 keys stat in frames tab when NonceKeys is empty")
		}
	})

	t.Run("frame tx with keyed nonces renders nonce key summary", func(t *testing.T) {
		page := &models.TransactionPageData{
			TxHash:         make([]byte, 32),
			ViewMode:       models.TxViewModeFull,
			TabView:        "overview",
			IsFrameTx:      true,
			Nonce:          7,
			NonceIsAccount: false,
			NonceKeys: []*models.TransactionPageDataNonceKey{
				{Index: 0, Key: "0x7", Short: "0x7"},
			},
			Frames: []*models.TransactionPageDataFrame{
				{Index: 0, ModeName: "Verify"},
			},
		}

		var overviewBuf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&overviewBuf, "page", page); err != nil {
			t.Fatalf("render transaction page: %v", err)
		}
		html := overviewBuf.String()
		if !strings.Contains(html, "in nonce key") || !strings.Contains(html, "0x7") {
			t.Fatalf("expected keyed nonce suffix with 0x7 in rendered overview")
		}

		var framesBuf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&framesBuf, "frames", page); err != nil {
			t.Fatalf("render frames tab: %v", err)
		}
		if !strings.Contains(framesBuf.String(), "1 key") {
			t.Fatalf("expected 1 key stat in frames tab")
		}
	})
}
