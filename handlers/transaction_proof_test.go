package handlers

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/spamoor/txtypes"
)

// proofTestTx is a bogota-devnet-3 frame transaction aligned to
// EIPs#12714@75fa26cc (execution-specs#4125, PROOF mode 3): the sender's
// secp256k1 proof over the signature hash, a committed P256 proof over an
// explicit message, then a VERIFY and a SENDER frame.
const proofTestTx = "0x06f901dd01809462d283fe6939c01fc88f02c6d2c9a547cc3e2656f901b4f8a003809400000000000000000000000000000000000081a1c4820c1c8080b88100000000000000000000000062d283fe6939c01fc88f02c6d2c9a547cc3e26560000000000000000000000000000000000000000000000000000000000000000005356e18c652742f9b3af64ccdf84581932d17dd9cd7ce29733dc807814c3c420758be4a288b947f15f719cce93096014a24a3f4433d823ab0eca29f36938f40cf8df03089400000000000000000000000000000000000081a2c4821b588080b8c0000000000000000000000000a73f4844aa04f08e6b016fb629647911b9f017a8000000000000000000000000000000000000000000000000000000000000abcdbc7019d067e40290fa41c4f28cab84e33939ee7dd30b8aad4bd053e47d1c6cad297ac07c4e8885f7f0cbbb7c8bcc418cb89afd204814254fd83046334263d32d777a504460ae6b04448a2a2b0dbc949030e5b26ca7e0e47dc88ee8c20c8a45a446b2ab44cbb2a804912e9ba935c415e0d747e0e6219456c3095637e3743e3079ce010380c8830186a083061a808080e10280940000000000000000000000000000000000001234c782520883061a808080cd87038d7ea4c68000843b9aca00c0"

func TestProofFramesAreDecoded(t *testing.T) {
	tx := new(txtypes.Transaction)
	if err := tx.UnmarshalBinary(hexutil.MustDecode(proofTestTx)); err != nil {
		t.Fatalf("decode: %v", err)
	}

	frameTx := tx.Inner().(*txtypes.FrameTx)
	pageData := &models.TransactionPageData{}
	buildFramesFromEnvelope(pageData, frameTx)

	if len(pageData.Frames) != 4 {
		t.Fatalf("got %d frames", len(pageData.Frames))
	}

	sender, p256 := pageData.Frames[0], pageData.Frames[1]

	for _, frame := range []*models.TransactionPageDataFrame{sender, p256} {
		if !frame.IsProof || frame.Mode != 3 || frame.ModeName != "Proof" || frame.Species != "Proof" {
			t.Fatalf("frame %d: proof=%v mode=%d modeName=%q species=%q", frame.Index, frame.IsProof, frame.Mode, frame.ModeName, frame.Species)
		}

		if !bytes.Equal(frame.CallerAddr, txtypes.EntryPoint.Bytes()) || frame.CallerLabel != "ENTRY_POINT" || len(frame.MethodID) != 0 {
			t.Fatalf("frame %d: caller %x (%q), method id %x", frame.Index, frame.CallerAddr, frame.CallerLabel, frame.MethodID)
		}
	}

	if sender.ProofVerifierName != "SECP256K1" || sender.TargetLabel != "SECP256K1_VERIFIER" ||
		!sender.ProofMsgIsSigHash || sender.ProofCommitted || sender.ProofLen != txtypes.Secp256k1ProofLength ||
		!bytes.Equal(sender.ProofKey, common.BytesToHash(frameTx.Sender.Bytes()).Bytes()) {
		t.Fatalf("sender proof frame: %+v", sender)
	}

	if p256.ProofVerifierName != "P256" || p256.ProofMsgIsSigHash || !p256.ProofCommitted ||
		p256.ProofLen != txtypes.P256ProofLength {
		t.Fatalf("P256 proof frame: %+v", p256)
	}

	// The proof frames lead the self-relayed shape without being part of it.
	if pageData.FrameShape != "Self-relayed" || pageData.FrameValidationCount != 3 {
		t.Fatalf("shape %q, validation prefix %d", pageData.FrameShape, pageData.FrameValidationCount)
	}

	if pageData.Frames[2].IsProof || pageData.Frames[2].ModeName != "Verify" {
		t.Fatalf("frame 2: %+v", pageData.Frames[2])
	}
}
