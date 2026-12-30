package types

import (
	"fmt"

	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
)

// PubKey is a validator or builder public key as execution layer requests carry it:
// a BLS key, or 12 zero bytes followed by an XMSS key.
type PubKey [48]byte

// PubKeyFromState converts the public key of a beacon state validator or builder.
func PubKeyFromState(version spec.DataVersion, key all.PubKey) PubKey {
	if version != spec.DataVersionPQ {
		return PubKey(key)
	}

	var pubkey PubKey

	copy(pubkey[pq.DepositPrefixSize:], key[:pq.XMSSPubKeySize])

	return pubkey
}

// PubKeyFromBytes parses a 48-byte key or a bare 36-byte XMSS key.
func PubKeyFromBytes(data []byte) (PubKey, bool) {
	var pubkey PubKey

	switch len(data) {
	case len(pubkey):
		copy(pubkey[:], data)
	case pq.XMSSPubKeySize:
		copy(pubkey[pq.DepositPrefixSize:], data)
	default:
		return pubkey, false
	}

	return pubkey, true
}

// IsXMSS reports whether the key is an XMSS key.
func (k PubKey) IsXMSS() bool {
	for _, b := range k[:pq.DepositPrefixSize] {
		if b != 0 {
			return false
		}
	}

	return true
}

// StateKey returns the key as a beacon state validator or builder carries it.
func (k PubKey) StateKey() all.PubKey {
	if !k.IsXMSS() {
		return all.PubKey(k)
	}

	var key all.PubKey

	copy(key[:], k[pq.DepositPrefixSize:])

	return key
}

// Bytes returns the 48-byte form of the key.
func (k PubKey) Bytes() []byte {
	return k[:]
}

// Native returns the key in its own length: 36 bytes for XMSS, 48 for BLS.
func (k PubKey) Native() []byte {
	if k.IsXMSS() {
		return k[pq.DepositPrefixSize:]
	}

	return k[:]
}

// String returns the key as 0x-prefixed hex in its own length.
func (k PubKey) String() string {
	return fmt.Sprintf("%#x", k.Native())
}

// ValidatorKey returns the public key of a beacon state validator.
func ValidatorKey(validator *all.Validator) PubKey {
	return PubKeyFromState(validator.Version, validator.PublicKey)
}

// BuilderKey returns the public key of a beacon state builder.
func BuilderKey(builder *all.Builder) PubKey {
	return PubKeyFromState(builder.Version, builder.PublicKey)
}
