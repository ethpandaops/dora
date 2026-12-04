package utils

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethpandaops/spamoor/txtypes"
)

func TestProofFrameBytesCountAsWitness(t *testing.T) {
	sender := common.HexToAddress("0x1000")
	tx := &txtypes.FrameTx{
		Sender:      sender,
		ProofFrames: true,
		Frames: []*txtypes.Frame{
			txtypes.Secp256k1ProofFrame(sender),
			{Mode: txtypes.FrameModeSender, Data: []byte{1, 2, 3}},
		},
	}

	_, frameData, witness := ExtractFrameTxDataChunks(tx)
	if frameData != txtypes.ProofClaimLength+3 || witness != txtypes.Secp256k1ProofLength {
		t.Fatalf("frame data %d, witness %d", frameData, witness)
	}
}
