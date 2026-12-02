package txindexer

import (
	"fmt"
	"strings"
	"time"

	"github.com/ethpandaops/dora/analytics"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	"github.com/ethpandaops/dora/indexer/execution"
	"github.com/ethpandaops/dora/utils"
	"github.com/ethpandaops/spamoor/txtypes"
)

func resolveAnalyticsNetworkName(indexerCtx *execution.IndexerCtx) string {
	if utils.Config != nil {
		if n := strings.TrimSpace(utils.Config.Analytics.NetworkName); n != "" {
			return n
		}
		if n := strings.TrimSpace(utils.Config.Xatu.NetworkName); n != "" {
			return n
		}
	}
	if indexerCtx != nil && indexerCtx.ChainState != nil {
		if specs := indexerCtx.ChainState.GetSpecs(); specs != nil && strings.TrimSpace(specs.ConfigName) != "" {
			return strings.TrimSpace(specs.ConfigName)
		}
	}
	if utils.Config != nil {
		if n := strings.TrimSpace(utils.Config.Chain.DisplayName); n != "" {
			return n
		}
	}
	return ""
}

// newBlockMetricsRow initializes a columnar BlockMetricsRow for a block being indexed.
func newBlockMetricsRow(ref *BlockRef, epoch uint64, data *blockData, tracesFetched bool) *analytics.BlockMetricsRow {
	if ref == nil || data == nil {
		return nil
	}
	var slotStart time.Time
	if data.Timestamp > 0 {
		slotStart = time.Unix(int64(data.Timestamp), 0).UTC()
	}
	return &analytics.BlockMetricsRow{
		Slot:              uint64(ref.Slot),
		Epoch:             epoch,
		BlockUID:          ref.BlockUID,
		BlockNumber:       data.BlockNumber,
		Timestamp:         data.Timestamp,
		BlockRoot:         fmt.Sprintf("0x%x", ref.BlockRoot),
		BlockHash:         data.BlockHash.Hex(),
		GasUsed:           data.GasUsed,
		GasLimit:          data.GasLimit,
		BaseFeePerGas:     data.BaseFeePerGas,
		RLPBlockBytes:     data.RLPBlockBytes,
		TxBytes:           data.TxBytes,
		TracesAvailable:   tracesFetched,
		SlotStartDateTime: slotStart,
	}
}

// accumulateTxBlockMetrics folds one processed transaction, its receipt, and its flattened
// call trace into the block's columnar analytics row.
func accumulateTxBlockMetrics(
	row *analytics.BlockMetricsRow,
	tx *txtypes.Transaction,
	receipt *txtypes.Receipt,
	callFrames []bdbtypes.FlatCallFrame,
) {
	if row == nil || tx == nil || receipt == nil {
		return
	}

	row.TxCount++
	row.BlobCount += uint32(len(tx.BlobHashes()))
	row.TotalTxReceiptGas += receipt.GasUsed

	var floorBound bool
	var floorWaste uint64

	if tx.Type() == txtypes.FrameTxType {
		row.FrameTxCount++
		if frameTx, ok := tx.Inner().(*txtypes.FrameTx); ok && frameTx != nil {
			_, frameBytes, witnessBytes := utils.ExtractFrameTxDataChunks(frameTx)
			row.FrameDataBytes += frameBytes
			row.WitnessBytes += witnessBytes

			for _, sig := range frameTx.Signatures {
				if sig == nil {
					continue
				}
				switch sig.Scheme {
				case txtypes.SigSchemeSecp256k1:
					row.FrameSigSecp256k1++
				case txtypes.SigSchemeP256:
					row.FrameSigP256++
				case txtypes.SigSchemeArbitrary:
					row.FrameSigArbitrary++
				}
			}

			breakdown := utils.ComputeFrameTxCalldataCosts(frameTx)
			var hasFrameReceipt bool
			var sumExec, sumState uint64
			if extra := receipt.FrameExtra(); extra != nil && len(extra.Frames) > 0 {
				hasFrameReceipt = true
				for _, fe := range extra.Frames {
					sumExec += fe.ExecutionGas
					sumState += fe.StateGas
				}
			}

			floorBound, floorWaste = utils.EvaluateFrameTxFloor(breakdown, hasFrameReceipt, sumExec, sumState, receipt.GasUsed)
		}
	} else if !undecodedTransaction(tx) && (len(tx.Data()) > 0 || len(tx.AccessList()) > 0) {
		breakdown := utils.ComputeNonFrameEthTxCalldataCosts(tx)
		floorBound, _ = utils.EvaluateNonFrameFloor(breakdown, receipt.GasUsed)
	}

	if floorBound {
		row.FloorBoundTxCount++
		row.FloorBoundGas += receipt.GasUsed
		row.FrameFloorWasteGas += floorWaste
	}

	if len(callFrames) > 0 {
		counts := utils.CountInnerSigPrecompiles(callFrames)
		if counts.EcRecover > 0 {
			row.InnerEcRecoverCalls += uint32(counts.EcRecover)
			row.InnerEcRecoverTxs++
		}
		if counts.P256Verify > 0 {
			row.InnerP256VerifyCalls += uint32(counts.P256Verify)
			row.InnerP256VerifyTxs++
		}
	}
}
