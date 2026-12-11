package utils

// delegationCodeLength is the size of a delegation designator: 0xef01, a version byte and the target address.
const delegationCodeLength = 23

// ParseDelegationCode returns the target of a delegation designator and whether it
// retires the account's ECDSA key (EIP-7702: 0xef0100, EIP-7851: 0xef0101).
func ParseDelegationCode(code []byte) (target []byte, ecdsaRetired bool, ok bool) {
	if len(code) != delegationCodeLength || code[0] != 0xef || code[1] != 0x01 || code[2] > 0x01 {
		return nil, false, false
	}

	return code[3:], code[2] == 0x01, true
}
