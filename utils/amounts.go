package utils

import "math"

// EthToGwei converts a whole ETH amount to gwei. Amounts that do not fit are capped at the
// highest value the signed 64-bit database columns can be compared with.
func EthToGwei(eth uint64) uint64 {
	gweiPerEth := GWEI.Uint64()
	if eth > math.MaxInt64/gweiPerEth {
		return math.MaxInt64
	}
	return eth * gweiPerEth
}
