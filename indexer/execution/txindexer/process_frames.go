package txindexer

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	bdbtypes "github.com/ethpandaops/dora/blockdb/types"
	exerpc "github.com/ethpandaops/dora/clients/execution/rpc"
	"github.com/ethpandaops/spamoor/txtypes"
	"github.com/sirupsen/logrus"
)

// pendingFrame is one frame of an EIP-8141 frame transaction, paired with the result the
// receipt reports for it.
//
// A frame transaction is an ordered list of calls rather than a single one, so the fields
// el_transactions holds for an ordinary transaction - a recipient, a value, a gas limit,
// a status - exist once per frame here.
type pendingFrame struct {
	index uint16
	mode  uint8
	flags uint8

	// target is the frame's resolved recipient: frames declare no target to address the
	// transaction's sender.
	target    common.Address
	toAccount *pendingAccount

	// noCall marks a frame that enters no account's code: an EIP-8288 dependency frame
	// runs none, and a proof frame naming a protocol verifier is evaluated natively at an
	// address that is only an identifier. Such a frame has no callee to record.
	noCall bool

	value    *big.Int
	dataLen  uint32
	methodID []byte

	execGasLimit  uint64
	stateGasLimit uint64

	// hasResult reports whether the receipt carried a result for this frame. A client
	// that reports fewer results than there are frames leaves the rest without one,
	// rather than borrowing another frame's.
	hasResult    bool
	status       uint64
	execGasUsed  uint64
	stateGasUsed uint64
	logCount     uint32

	// rolledBack marks a frame whose atomic batch was undone. Such a frame may still
	// report success, but nothing it did survived.
	rolledBack bool
}

// storedStatus is the frame's result as it is recorded.
//
// A client that reported no result for the frame leaves it neither succeeded nor failed,
// which the sentinel says and a zero status would not - zero is how a failure is spelled.
func (f *pendingFrame) storedStatus() uint8 {
	if !f.hasResult {
		return bdbtypes.FrameStatusUnknown
	}

	return uint8(f.status)
}

// frameReceiptData renders the frames as the receipt content stored in blockdb, or nil
// for a transaction that has none. It is what keeps a frame transaction legible after its
// relational rows have been pruned.
func frameReceiptData(frames []*pendingFrame, payer common.Address) *bdbtypes.FrameReceiptData {
	if len(frames) == 0 {
		return nil
	}

	data := &bdbtypes.FrameReceiptData{
		Payer:  payer,
		Frames: make([]bdbtypes.FrameReceiptEntry, 0, len(frames)),
	}

	for _, frame := range frames {
		data.Frames = append(data.Frames, bdbtypes.FrameReceiptEntry{
			Status:       frame.storedStatus(),
			ExecGasUsed:  frame.execGasUsed,
			StateGasUsed: frame.stateGasUsed,
			LogCount:     frame.logCount,
		})
	}

	return data
}

// executed reports whether the frame ran at all. A skipped frame never did, and a frame
// with no reported result cannot be claimed to have.
func (f *pendingFrame) executed() bool {
	return f.hasResult && f.status != txtypes.FrameStatusSkipped
}

// succeeded reports whether the frame's effects are durable: it ran, it reported success,
// and its atomic batch was not rolled back afterwards.
func (f *pendingFrame) succeeded() bool {
	return f.hasResult && f.status == txtypes.FrameStatusSuccess && !f.rolledBack
}

// frameFailureSummary states how many of a transaction's frames failed, as "k of n frames
// failed", or nothing when none did. A failed ASSERT frame is called out, since it
// reverts the whole execution body rather than one atomic batch. The summary is stored as
// the transaction's revert reason: the frames' own results live only in blockdb, and this
// is what every listing of the transaction has to say about them.
func frameFailureSummary(frames []*pendingFrame) string {
	failed := 0
	assertFailed := false

	for _, frame := range frames {
		if !frame.hasResult || frame.status != txtypes.FrameStatusFailed {
			continue
		}

		failed++

		if frame.mode == uint8(txtypes.FrameModeAssert) {
			assertFailed = true
		}
	}

	if failed == 0 {
		return ""
	}

	summary := fmt.Sprintf("%d of %d frames failed", failed, len(frames))
	if assertFailed {
		summary += ", the ASSERT frame among them (execution body reverted)"
	}

	return summary
}

// resolveFrames builds the per-frame view of a frame transaction, pairing each frame with
// the receipt's result for it and ensuring an account for its target.
func (ctx *txProcessingContext) resolveFrames(
	frameTx *txtypes.FrameTx,
	receipt *txtypes.Receipt,
	fromAccount *pendingAccount,
) []*pendingFrame {
	extra := receipt.FrameExtra()

	// EIP-8141 caps a transaction at MaxFrames, and a block carrying more than that is
	// not valid. The stored frame list is bounded by the same cap, so trusting the count
	// anyway would fail to encode.
	txFrames := frameTx.Frames
	if len(txFrames) > txtypes.MaxFrames {
		ctx.indexer.logger.WithFields(logrus.Fields{
			"frames": len(txFrames),
			"cap":    txtypes.MaxFrames,
		}).Warn("transaction reports more frames than the protocol allows, indexing the first ones only")

		txFrames = txFrames[:txtypes.MaxFrames]
	}

	frames := make([]*pendingFrame, 0, len(txFrames))

	for i, frame := range txFrames {
		target := frame.ResolvedTarget(frameTx.Sender)

		pending := &pendingFrame{
			index:         uint16(i),
			mode:          uint8(frame.Mode),
			flags:         frame.Flags,
			target:        target,
			value:         new(big.Int),
			dataLen:       uint32(len(frame.Data)),
			execGasLimit:  frame.Limits.Execution,
			stateGasLimit: frame.Limits.State,
			noCall:        frameMakesNoCall(frame, target),
		}

		if frame.Value != nil {
			pending.value = frame.Value.ToBig()
		}

		if len(frame.Data) >= 4 {
			pending.methodID = frame.Data[:4]
		}

		// The receipt reports one result per frame, in frame order.
		if extra != nil && i < len(extra.Frames) {
			result := extra.Frames[i]
			pending.hasResult = true
			pending.status = result.Status
			pending.execGasUsed = result.ExecutionGas
			pending.stateGasUsed = result.StateGas
			pending.logCount = uint32(len(result.Logs))
		}

		// The account is ensured only for a frame that ran. A frame skipped by an
		// earlier failure called nobody, and registering its target would create an
		// account whose first sighting is a call that never happened - funded, by this
		// block, from a transfer that did not occur. Nothing downstream needs it either:
		// both the aggregates and the value transfers require the frame to have run.
		// A frame that enters no code has no callee at all, for the same reason.
		if pending.executed() && !pending.noCall {
			pending.toAccount = ctx.ensureAccount(target, fromAccount, false)
		}

		frames = append(frames, pending)
	}

	markUndoneFrames(frames, extra, frameTx)

	return frames
}

// frameMakesNoCall reports whether a frame enters no account's code.
func frameMakesNoCall(frame *txtypes.Frame, target common.Address) bool {
	if frame.IsDependency() {
		return true
	}

	if frame.IsProof() {
		_, native := txtypes.ProtocolVerifierName(target)

		return native
	}

	return false
}

// markUndoneFrames flags the frames whose effects did not survive.
//
// A frame's status says whether it ran, not whether what it did lasted: an atomic batch
// that fails is unrolled, and a failing ASSERT frame reverts the whole execution body.
// Both rules live in txtypes, which owns them, so the answer is asked for rather than
// restated here.
func markUndoneFrames(frames []*pendingFrame, extra *txtypes.FrameReceiptExtra, frameTx *txtypes.FrameTx) {
	if extra == nil {
		return
	}

	durable := extra.DurableFrames(frameTx)

	for i, frame := range frames {
		if i >= len(durable) {
			break
		}

		// Only a frame that succeeded had anything taken back from it.
		frame.rolledBack = frame.hasResult && frame.status == txtypes.FrameStatusSuccess && !durable[i]
	}
}

// aggregateFrames builds the per-account internal-transaction aggregates of a frame
// transaction from its frames.
//
// The frames come from the receipt, so this is what a frame transaction's account
// activity is built from whether or not tracing runs. A call trace contributes only the
// calls made from within the frames; its own roots are the frames again and are left out
// of it, so nothing is counted twice.
//
// Every frame is attributed to the transaction's sender as caller. DEFAULT and VERIFY
// frames are entered by the ENTRY_POINT predeploy rather than by the sender, but that
// address is a protocol placeholder that never holds code, and recording it as a
// participant would collect every frame transaction on the chain onto one account.
func (ctx *txProcessingContext) aggregateFrames(
	frames []*pendingFrame,
	senderAccount *pendingAccount,
) map[*pendingAccount]*pendingInternalAggregate {
	aggregates := make(map[*pendingAccount]*pendingInternalAggregate, len(frames)+1)

	getAgg := func(account *pendingAccount) *pendingInternalAggregate {
		agg, ok := aggregates[account]
		if !ok {
			agg = &pendingInternalAggregate{account: account}
			aggregates[account] = agg
		}

		return agg
	}

	for _, frame := range frames {
		// A frame that never ran touched nothing, and neither did one that entered no code.
		if !frame.executed() || frame.toAccount == nil {
			continue
		}

		gasUsed := frame.execGasUsed + frame.stateGasUsed

		// A rolled-back frame spent its gas but moved no value.
		value := 0.0
		if frame.succeeded() && frame.value.Sign() > 0 {
			value = weiToFloat(frame.value, 18)
		}

		if frame.toAccount == senderAccount {
			// The frame addresses the sender, which is both caller and callee.
			agg := getAgg(senderAccount)
			agg.inCount++
			agg.outCount++
			agg.callTypeMask |= 1 << bdbtypes.CallTypeFrame
			agg.valueIn += value
			agg.valueOut += value
			agg.gasUsed += gasUsed

			continue
		}

		fromAgg := getAgg(senderAccount)
		fromAgg.outCount++
		fromAgg.valueOut += value
		fromAgg.gasUsed += gasUsed

		toAgg := getAgg(frame.toAccount)
		toAgg.inCount++
		toAgg.callTypeMask |= 1 << bdbtypes.CallTypeFrame
		toAgg.valueIn += value
		toAgg.gasUsed += gasUsed
	}

	return aggregates
}

// correlateFrameTrace reports whether a frame transaction's call-trace roots are its
// frames.
//
// EIP-8141 makes a transaction a list of calls rather than one, so a client that traces
// such a transaction has one top-level call per frame that executed. Nothing specifies
// this: the callTracer is not part of execution-apis and EIP-8141 says nothing about
// debug tracing. The mapping is therefore only claimed once it verifies - one root per
// executed frame, each addressing that frame's resolved target - and refused otherwise.
// A frame that enters no code still has its place among the roots, but what a client
// reports as the callee of a call that was never made is its own choice and is not held
// against it.
//
// ethrex, the first client to ship the type, reports one self-addressed childless
// placeholder for the whole transaction instead. It carries no frame information and does
// not verify, so a caller falls back to the frames the receipt already describes.
func correlateFrameTrace(frames []*pendingFrame, roots []*exerpc.CallTraceCall) bool {
	executed := make([]*pendingFrame, 0, len(frames))

	for _, frame := range frames {
		// A frame that never ran makes no call, so the trace holds nothing for it.
		if frame.executed() {
			executed = append(executed, frame)
		}
	}

	if len(roots) == 0 || len(roots) != len(executed) {
		return false
	}

	for i, root := range roots {
		if executed[i].noCall {
			continue
		}

		if root.To != executed[i].target {
			return false
		}
	}

	return true
}

// mergeInternalAggregates folds src into dst and returns the combined set. Accounts are
// keyed by the pending entry a block shares for one address, so the same account resolves
// to the same key in both.
func mergeInternalAggregates(dst, src map[*pendingAccount]*pendingInternalAggregate) map[*pendingAccount]*pendingInternalAggregate {
	if len(dst) == 0 {
		return src
	}

	for account, agg := range src {
		existing, ok := dst[account]
		if !ok {
			dst[account] = agg

			continue
		}

		existing.inCount += agg.inCount
		existing.outCount += agg.outCount
		existing.callTypeMask |= agg.callTypeMask
		existing.valueIn += agg.valueIn
		existing.valueOut += agg.valueOut
		existing.gasUsed += agg.gasUsed
	}

	return dst
}

// frameTraceRoots returns the per-frame roots of a frame transaction's call trace.
//
// Clients that decompose a frame transaction wrap the frames in one synthetic call from
// the sender to ENTRY_POINT, with one child per frame. That wrapper is unwrapped and the
// children of frames that never ran are dropped; any other trace is returned as it is.
func frameTraceRoots(frames []*pendingFrame, sender common.Address, roots []*exerpc.CallTraceCall) []*exerpc.CallTraceCall {
	if len(roots) != 1 || roots[0].To != txtypes.EntryPoint || roots[0].From != sender || len(roots[0].Calls) != len(frames) {
		return roots
	}

	executed := make([]*exerpc.CallTraceCall, 0, len(frames))

	for i := range roots[0].Calls {
		if frames[i].executed() {
			executed = append(executed, &roots[0].Calls[i])
		}
	}

	return executed
}
