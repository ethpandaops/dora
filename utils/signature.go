package utils

import (
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
)

// SignatureBytes returns the bytes of an agnostic signature that the given fork uses.
func SignatureBytes(version spec.DataVersion, signature *pq.XMSSSignature) []byte {
	if version == spec.DataVersionPQ {
		return signature[:]
	}

	return signature[:phase0.SignatureLength]
}
