package utils

import (
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/phase0"
	"github.com/ethpandaops/go-eth2-client/spec/pq"
)

// DepositPubkey returns a registry public key in the 48 byte form deposits and requests carry.
func DepositPubkey(version spec.DataVersion, pubkey all.PubKey) phase0.BLSPubKey {
	if version != spec.DataVersionPQ {
		return phase0.BLSPubKey(pubkey)
	}

	return pq.XMSSPubKey(pubkey[:pq.XMSSPubKeySize]).DepositPubKey()
}

// RegistryPubkey returns a 48 byte deposit public key in the form the registry of the given fork stores.
func RegistryPubkey(version spec.DataVersion, pubkey phase0.BLSPubKey) all.PubKey {
	if version != spec.DataVersionPQ {
		return all.PubKey(pubkey)
	}

	registry := all.PubKey{}
	copy(registry[:], pubkey[pq.DepositPrefixSize:])

	return registry
}

// ValidatorPubkey returns the validator's public key in deposit form.
func ValidatorPubkey(validator *all.Validator) phase0.BLSPubKey {
	return DepositPubkey(validator.Version, validator.PublicKey)
}

// BuilderPubkey returns the builder's public key in deposit form.
func BuilderPubkey(builder *all.Builder) phase0.BLSPubKey {
	return DepositPubkey(builder.Version, builder.PublicKey)
}

// DepositFormValidators returns the validators with deposit form public keys. A pq registry is copied, others are returned as is.
func DepositFormValidators(validators []*all.Validator) []*all.Validator {
	if len(validators) == 0 || validators[0].Version != spec.DataVersionPQ {
		return validators
	}

	converted := make([]*all.Validator, len(validators))

	for i, validator := range validators {
		clone := *validator
		clone.PublicKey = all.PubKey(ValidatorPubkey(validator))
		clone.Version = spec.DataVersionUnknown
		converted[i] = &clone
	}

	return converted
}

// DepositFormBuilders returns the builders with deposit form public keys. A pq registry is copied, others are returned as is.
func DepositFormBuilders(builders []*all.Builder) []*all.Builder {
	if len(builders) == 0 || builders[0].Version != spec.DataVersionPQ {
		return builders
	}

	converted := make([]*all.Builder, len(builders))

	for i, builder := range builders {
		clone := *builder
		clone.PublicKey = all.PubKey(BuilderPubkey(builder))
		clone.Version = spec.DataVersionUnknown
		converted[i] = &clone
	}

	return converted
}
