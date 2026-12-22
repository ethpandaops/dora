package types

import (
	"github.com/ethpandaops/go-eth2-client/spec"
	"github.com/ethpandaops/go-eth2-client/spec/all"
	"github.com/ethpandaops/go-eth2-client/spec/bellatrix"
)

// Withdrawal credential prefixes.
const (
	CredTypeBLS         byte = 0x00
	CredTypeExecution   byte = 0x01
	CredTypeCompounding byte = 0x02
)

// ValidatorCredType returns the withdrawal credential type of a validator. Izar validators
// have no credentials: they count as compounding with an execution address, as BLS without.
func ValidatorCredType(validator *all.Validator) byte {
	if validator.Version == spec.DataVersionIzar {
		if validator.ExecutionAddress == (bellatrix.ExecutionAddress{}) {
			return CredTypeBLS
		}

		return CredTypeCompounding
	}

	if len(validator.WithdrawalCredentials) == 0 {
		return CredTypeBLS
	}

	return validator.WithdrawalCredentials[0]
}

// ValidatorWithdrawalAddress returns the address withdrawals of a validator go to.
func ValidatorWithdrawalAddress(validator *all.Validator) ([]byte, bool) {
	if validator.Version == spec.DataVersionIzar {
		if validator.ExecutionAddress == (bellatrix.ExecutionAddress{}) {
			return nil, false
		}

		return validator.ExecutionAddress[:], true
	}

	credType := ValidatorCredType(validator)
	if len(validator.WithdrawalCredentials) != 32 || (credType != CredTypeExecution && credType != CredTypeCompounding) {
		return nil, false
	}

	return validator.WithdrawalCredentials[12:], true
}

// ValidatorCredentials returns the withdrawal credentials of a validator. For an Izar
// validator they are built from its credential type and execution address.
func ValidatorCredentials(validator *all.Validator) []byte {
	if validator.Version != spec.DataVersionIzar {
		return validator.WithdrawalCredentials
	}

	credentials := make([]byte, 32)
	credentials[0] = ValidatorCredType(validator)
	copy(credentials[12:], validator.ExecutionAddress[:])

	return credentials
}
