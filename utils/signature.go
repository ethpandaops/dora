package utils

import (
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/izar"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
)

// SignatureBytes returns the bytes of an agnostic signature that the given fork uses.
func SignatureBytes(version spec.DataVersion, signature *izar.XMSSSignature) []byte {
	if version == spec.DataVersionIzar {
		return signature[:]
	}

	return signature[:phase0.SignatureLength]
}
