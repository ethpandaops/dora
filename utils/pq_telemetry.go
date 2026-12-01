package utils

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/holiman/uint256"
)

var (
	pragueFloorRules = params.Rules{
		IsHomestead: true,
		IsIstanbul:  true,
		IsShanghai:  true,
		IsPrague:    true,
	}
	amsterdamFloorRules = params.Rules{
		IsHomestead: true,
		IsIstanbul:  true,
		IsShanghai:  true,
		IsPrague:    true,
		IsAmsterdam: true,
	}
)

// Protocol constants for EIP-7976 calldata floor, EIP-8141 frame transactions,
// and EIP-7934 block size limits.
const (
	TxBaseGas                 uint64 = 21_000
	FrameTxBaseGas            uint64 = txtypes.FrameTxIntrinsicCost // 12,000
	FrameTxPerFrameGas        uint64 = txtypes.FrameTxPerFrameCost  // 475
	CalldataStdZeroByteGas    uint64 = 4
	CalldataStdNonZeroByteGas uint64 = 16
	CalldataPragueFloorToken  uint64 = 10
	// EIP-7976 prices every calldata byte alike at 4 tokens * 16 gas = 64 gas/byte
	// (matching geth core/state_transition.go FloorDataGas and spamoor floorTokens).
	CalldataEIP7976GasPerByte uint64 = txtypes.StandardTokenCost * txtypes.TotalCostFloorPerToken // 64
	// EIP-7934 consensus RLP block cap is 8 MiB (MaxRlpBlockSize); 2 MiB is the safety margin / unaggregated PQ target.
	EIP7934SafetyMargin2MiB int64 = 2 * 1024 * 1024 // 2,097,152 bytes
	EIP7934MaxBlockSize8MiB int64 = MaxRlpBlockSize // 8,388,608 bytes
)

// CalldataCostBreakdown holds exact byte counts and intrinsic/floor gas costs
// across pre-Prague, EIP-7623 (Prague), and EIP-7976 (Amsterdam/Bogota).
type CalldataCostBreakdown struct {
	ZeroBytes      int
	NonZeroBytes   int
	TotalBytes     int
	PragueTokens   uint64
	StandardGas    uint64
	PragueFloor    uint64
	AmsterdamFloor uint64
}

// TxPrecompileCounts holds inner (Depth > 0) signature precompile call counts for one tx.
type TxPrecompileCounts struct {
	EcRecover  uint64
	P256Verify uint64
}

// IsEcRecoverAddress reports whether addr is the 20-byte ecrecover precompile (0x01).
func IsEcRecoverAddress(addr []byte) bool {
	if len(addr) != 20 {
		return false
	}
	for i := 0; i < 19; i++ {
		if addr[i] != 0 {
			return false
		}
	}
	return addr[19] == 0x01
}

// IsP256VerifyAddress reports whether addr is the 20-byte EIP-7951 P256VERIFY precompile (0x0100).
func IsP256VerifyAddress(addr []byte) bool {
	if len(addr) != 20 {
		return false
	}
	for i := 0; i < 18; i++ {
		if addr[i] != 0 {
			return false
		}
	}
	return addr[18] == 0x01 && addr[19] == 0x00
}

// CountCalldataBytes counts zero bytes, non-zero bytes, and EIP-7623 weighted tokens
// (zero + 4*nonzero) across one or more payload slices.
func CountCalldataBytes(chunks ...[]byte) (zeroBytes int, nonZeroBytes int, pragueTokens uint64) {
	for _, chunk := range chunks {
		for _, b := range chunk {
			if b == 0 {
				zeroBytes++
			} else {
				nonZeroBytes++
			}
		}
	}
	pragueTokens = uint64(zeroBytes) + uint64(nonZeroBytes)*4
	return zeroBytes, nonZeroBytes, pragueTokens
}

// ComputeNonFrameCalldataCosts delegates non-frame intrinsic and calldata floor gas
// calculation directly to go-ethereum's core.IntrinsicGas and core.FloorDataGas so
// EIP-2780 base costs, EIP-7623 Prague floor, EIP-7976 flat 64 gas/byte floor,
// EIP-7981 access-list tokens, and EIP-7702 authorizations match client execution identically.
func ComputeNonFrameCalldataCosts(
	from common.Address,
	to *common.Address,
	value *uint256.Int,
	data []byte,
	accessList ethtypes.AccessList,
	authList []ethtypes.SetCodeAuthorization,
) CalldataCostBreakdown {
	zero, nonZero, pragueTokens := CountCalldataBytes(data)
	total := zero + nonZero

	if value == nil {
		value = uint256.NewInt(0)
	}

	stdGas, err := core.IntrinsicGas(data, accessList, authList, from, to, value, amsterdamFloorRules)
	if err != nil {
		stdGas = TxBaseGas + uint64(zero)*CalldataStdZeroByteGas + uint64(nonZero)*CalldataStdNonZeroByteGas
	}
	pragueFloor, err := core.FloorDataGas(pragueFloorRules, from, to, value, data, accessList)
	if err != nil {
		pragueFloor = TxBaseGas + pragueTokens*CalldataPragueFloorToken
	}
	amsterdamFloor, err := core.FloorDataGas(amsterdamFloorRules, from, to, value, data, accessList)
	if err != nil {
		amsterdamFloor = TxBaseGas + uint64(total)*CalldataEIP7976GasPerByte
	}

	return CalldataCostBreakdown{
		ZeroBytes:      zero,
		NonZeroBytes:   nonZero,
		TotalBytes:     total,
		PragueTokens:   pragueTokens,
		StandardGas:    stdGas,
		PragueFloor:    pragueFloor,
		AmsterdamFloor: amsterdamFloor,
	}
}

// ComputeNonFrameEthTxCalldataCosts computes exact EIP-2780/EIP-7623/EIP-7976/EIP-7981
// intrinsic and calldata floor costs for a decoded non-frame transaction envelope.
func ComputeNonFrameEthTxCalldataCosts(ethTx *txtypes.Transaction) CalldataCostBreakdown {
	if ethTx == nil {
		return CalldataCostBreakdown{}
	}
	var from common.Address
	if sender, err := ethTx.From(ethTx.ChainId()); err == nil {
		from = sender
	}
	var val *uint256.Int
	if v := ethTx.Value(); v != nil {
		val, _ = uint256.FromBig(v)
	}
	return ComputeNonFrameCalldataCosts(from, ethTx.To(), val, ethTx.Data(), ethTx.AccessList(), ethTx.AuthList())
}

// ComputeFrameTxCalldataCosts delegates intrinsic and EIP-7976 floor gas calculation
// directly to spamoor's reference FrameTx.IntrinsicGas() and FrameTx.CalldataFloorGas()
// so signature verification gas, value costs, keyed-nonce access, and extension calldata
// match the protocol specification identically across UI and API.
func ComputeFrameTxCalldataCosts(frameTx *txtypes.FrameTx) CalldataCostBreakdown {
	if frameTx == nil {
		return CalldataCostBreakdown{}
	}
	chunks, _, _ := ExtractFrameTxDataChunks(frameTx)
	zero, nonZero, pragueTokens := CountCalldataBytes(chunks...)
	total := zero + nonZero
	base := FrameTxBaseGas + FrameTxPerFrameGas*uint64(len(frameTx.Frames))
	return CalldataCostBreakdown{
		ZeroBytes:      zero,
		NonZeroBytes:   nonZero,
		TotalBytes:     total,
		PragueTokens:   pragueTokens,
		StandardGas:    frameTx.IntrinsicGas(),
		PragueFloor:    base + pragueTokens*CalldataPragueFloorToken,
		AmsterdamFloor: frameTx.CalldataFloorGas(),
	}
}

// EvaluateNonFrameFloor checks EIP-7976 floor binding for a non-frame transaction.
// Under geth settleGas, receiptGasUsed = max(exec + state - refund, floor), so the
// floor binds when calldata is present, floor > standard intrinsic, and receiptGasUsed == floor.
// Because callTracer root GasUsed already includes intrinsic, floor, and state gas,
// FloorWasteGas is reported as 0 when unfloored execution gas is not separately available.
func EvaluateNonFrameFloor(breakdown CalldataCostBreakdown, receiptGasUsed uint64) (floorBound bool, floorWasteGas uint64) {
	if breakdown.AmsterdamFloor == 0 || receiptGasUsed == 0 {
		return false, 0
	}
	if breakdown.AmsterdamFloor > breakdown.StandardGas && receiptGasUsed == breakdown.AmsterdamFloor {
		return true, 0
	}
	return false, 0
}

// EvaluateFrameTxFloor checks EIP-7976 floor binding for an EIP-8141 frame transaction.
// Under EIP-8141 + EIP-8037 (matching spamoor FrameTx.MaxGas), receipt gas is
// max(intrinsic + sumFrameExec, floor) + sumFrameState.
// When per-frame receipt breakdown is available, exact FloorWasteGas = floor - (intrinsic + sumFrameExec).
func EvaluateFrameTxFloor(
	breakdown CalldataCostBreakdown,
	hasFrameReceipt bool,
	sumFrameExecGas uint64,
	sumFrameStateGas uint64,
	receiptGasUsed uint64,
) (floorBound bool, floorWasteGas uint64) {
	if breakdown.AmsterdamFloor == 0 || breakdown.TotalBytes == 0 {
		return false, 0
	}
	floorGas := breakdown.AmsterdamFloor

	if hasFrameReceipt {
		unflooredExec := breakdown.StandardGas + sumFrameExecGas
		if receiptGasUsed > 0 && receiptGasUsed != floorGas+sumFrameStateGas {
			return false, 0
		}
		if floorGas > unflooredExec {
			return true, floorGas - unflooredExec
		}
		return false, 0
	}

	if receiptGasUsed > 0 && floorGas > breakdown.StandardGas && receiptGasUsed == floorGas {
		return true, 0
	}
	return false, 0
}

// ExtractFrameTxDataChunks returns all raw wire byte slices carried by an EIP-8141
// frame transaction (frame.Data plus raw sig.Signer, sig.Msg, and sig.Signature),
// along with separate totals for frame data bytes and witness/signature bytes.
func ExtractFrameTxDataChunks(frameTx *txtypes.FrameTx) (chunks [][]byte, frameDataBytes uint64, witnessBytes uint64) {
	if frameTx == nil {
		return nil, 0, 0
	}
	chunks = make([][]byte, 0, len(frameTx.Frames)+len(frameTx.Signatures)*3)
	for _, f := range frameTx.Frames {
		if f == nil || len(f.Data) == 0 {
			continue
		}
		chunks = append(chunks, f.Data)
		frameDataBytes += uint64(len(f.Data))
	}
	for _, sig := range frameTx.Signatures {
		if sig == nil {
			continue
		}
		if len(sig.Signer) > 0 {
			chunks = append(chunks, sig.Signer)
			witnessBytes += uint64(len(sig.Signer))
		}
		if len(sig.Msg) > 0 {
			chunks = append(chunks, sig.Msg)
			witnessBytes += uint64(len(sig.Msg))
		}
		if len(sig.Signature) > 0 {
			chunks = append(chunks, sig.Signature)
			witnessBytes += uint64(len(sig.Signature))
		}
	}
	return chunks, frameDataBytes, witnessBytes
}

// CountInnerSigPrecompiles counts inner (Depth > 0) calls targeting ecrecover (0x01)
// and EIP-7951 P256VERIFY (0x0100) in a flattened blockdb call trace.
// Top-level (Depth == 0) direct calls are excluded because they are outer tx targets, not inner calls.
func CountInnerSigPrecompiles(frames []bdbtypes.FlatCallFrame) TxPrecompileCounts {
	var counts TxPrecompileCounts
	for i := range frames {
		if frames[i].Depth == 0 {
			continue
		}
		to := frames[i].To[:]
		if IsEcRecoverAddress(to) {
			counts.EcRecover++
		} else if IsP256VerifyAddress(to) {
			counts.P256Verify++
		}
	}
	return counts
}
