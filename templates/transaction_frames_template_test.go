package templates

import (
	"bytes"
	"testing"
	"text/template"
	"time"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

// frameTemplate parses the frames table on its own so a bad expression in it shows up
// here rather than on a rendered transaction page.
func frameTemplate(t *testing.T) *template.Template {
	t.Helper()

	// Address formatting reads the config to decide whether to link locally, and the
	// template renders addresses.
	if utils.Config == nil {
		utils.Config = &types.Config{}
		utils.Config.ExecutionIndexer.Enabled = true
	}

	body, err := Files.ReadFile("transaction/frames.html")
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	tmpl, err := template.New("t").Funcs(template.FuncMap(templateFuncs)).Parse(string(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	return tmpl
}

func renderFrames(t *testing.T, data *models.TransactionPageData) string {
	t.Helper()

	var out bytes.Buffer
	if err := frameTemplate(t).ExecuteTemplate(&out, "frames", data); err != nil {
		t.Fatalf("execute: %v", err)
	}

	return out.String()
}

// The four per-frame statuses have to be told apart: a skipped frame is not a failure,
// and a frame whose atomic batch rolled back is not a success even though it reports one.
func TestFramesTemplateDistinguishesStatuses(t *testing.T) {
	data := &models.TransactionPageData{
		IsFrameTx:  true,
		FrameCount: 4,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Species: "Expiry check", Status: 1, StatusText: "Success", HasTarget: true, TargetAddr: []byte{0x81, 0x41}, BatchIndex: 0, BatchSize: 1},
			{Index: 1, Species: "User operation", Status: 0, StatusText: "Failed", HasTarget: true, TargetAddr: []byte{0x30, 0x59}, BatchIndex: 1, BatchSize: 1},
			{Index: 2, Species: "User operation", Status: 2, StatusText: "Skipped", HasTarget: true, TargetAddr: []byte{0x30, 0x59}, BatchIndex: 2, BatchSize: 1},
			{Index: 3, Species: "User operation", Status: 255, StatusText: "Unknown", HasTarget: true, TargetAddr: []byte{0x30, 0x59}, BatchIndex: 3, BatchSize: 1},
		},
	}

	got := renderFrames(t, data)

	for _, want := range []string{"Success", "Failed", "Skipped", "Unknown", "text-bg-success", "text-bg-danger", "text-bg-secondary"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Errorf("rendered output missing %q", want)
		}
	}
}

// A frame that ran inside a batch that later rolled back reports success, but nothing it
// did survived. It must not render as a plain success.
func TestFramesTemplateMarksRolledBackFrames(t *testing.T) {
	data := &models.TransactionPageData{
		IsFrameTx:  true,
		FrameCount: 2,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Status: 1, StatusText: "Rolled back", RolledBack: true, BatchFailedIndex: 1, AtomicBatch: true, BatchIndex: 0, BatchSize: 2, IsBatchStart: true, HasTarget: true, TargetAddr: []byte{0x01}},
			{Index: 1, Status: 0, StatusText: "Failed", RolledBack: true, BatchFailedIndex: 1, BatchIndex: 0, BatchSize: 2, IsBatchEnd: true, HasTarget: true, TargetAddr: []byte{0x02}},
		},
	}

	got := renderFrames(t, data)

	if !bytes.Contains([]byte(got), []byte("Rolled back")) {
		t.Error("a rolled-back frame must say so")
	}

	if !bytes.Contains([]byte(got), []byte("text-bg-warning")) {
		t.Error("a rolled-back frame must not be styled as a plain success")
	}

	// The batch is bracketed once, on its first frame, and names what undid it.
	if n := bytes.Count([]byte(got), []byte(`class="frm-batch-head"`)); n != 1 {
		t.Errorf("atomic batch marked %d times, want once", n)
	}

	if !bytes.Contains([]byte(got), []byte("rolled back by frame #1")) {
		t.Error("the batch must name the frame whose failure undid it")
	}

	// An opened batch has to be closed, or every frame after it renders inside it.
	if open, close := bytes.Count([]byte(got), []byte(`<div class="frm-batch">`)), bytes.Count([]byte(got), []byte("</div>")); open == 0 || close < open {
		t.Errorf("batch wrapper opened %d times, closing tags %d", open, close)
	}
}

// The expiry deadline is one of the more useful things to show, and it comes from the
// envelope rather than any row, so it is absent whenever the block has been pruned. It is
// stated against the time the transaction was included, because that is when the frame
// checked it - counting down to it from now would call a transaction that was never late
// expired.
func TestFramesTemplateShowsExpiryOnlyWhenKnown(t *testing.T) {
	frames := []*models.TransactionPageDataFrame{
		{Index: 0, Species: "Expiry check", Status: 1, StatusText: "Success", HasTarget: true, TargetAddr: []byte{0x81, 0x41}, BatchSize: 1},
	}

	withExpiry := renderFrames(t, &models.TransactionPageData{
		IsFrameTx: true, FrameCount: 1, Frames: frames,
		HasExpiry: true, ExpiryTime: time.Now().Add(10 * time.Minute), ExpiryMargin: "10 min.",
	})
	if !bytes.Contains([]byte(withExpiry), []byte("included 10 min. before its deadline")) {
		t.Error("a known deadline must be shown against the inclusion time")
	}

	// A deadline already gone by inclusion is something a conforming client would not
	// have included, so it is called out rather than shown as ordinary slack.
	alreadyPassed := renderFrames(t, &models.TransactionPageData{
		IsFrameTx: true, FrameCount: 1, Frames: frames,
		HasExpiry: true, ExpiryTime: time.Now(), ExpiryMargin: "2 min.", ExpiryPassed: true,
	})
	if !bytes.Contains([]byte(alreadyPassed), []byte("deadline had passed 2 min. before inclusion")) {
		t.Error("a deadline already gone at inclusion must say so")
	}

	withoutExpiry := renderFrames(t, &models.TransactionPageData{
		IsFrameTx: true, FrameCount: 1, Frames: frames,
	})
	if bytes.Contains([]byte(withoutExpiry), []byte("deadline")) {
		t.Error("no deadline must be claimed when none is known")
	}
}

// A frame that declares no target addresses the sender, which is worth saying so the
// address does not look like an arbitrary recipient.
func TestFramesTemplateMarksSelfAddressedFrames(t *testing.T) {
	got := renderFrames(t, &models.TransactionPageData{
		IsFrameTx:  true,
		FrameCount: 1,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Species: "Self verify", Status: 1, StatusText: "Success", HasTarget: true, TargetIsSender: true, TargetAddr: []byte{0x6d, 0xf3}, BatchSize: 1},
		},
	})

	if !bytes.Contains([]byte(got), []byte("(sender)")) {
		t.Error("a self-addressed frame must be marked as such")
	}
}

// The frames table is included from the details tab, so both files have to parse
// together: a reference to a template that is not registered only fails at parse time of
// the whole set, not of either file alone.
func TestTransactionTemplateSetParses(t *testing.T) {
	files := []string{
		"transaction/transaction.html",
		"transaction/events.html",
		"transaction/statechanges.html",
		"transaction/transfers.html",
		"transaction/internaltxs.html",
		"transaction/authorizations.html",
		"transaction/blobs.html",
		"transaction/frames.html",
	}

	tmpl := template.New("t").Funcs(template.FuncMap(templateFuncs))

	for _, name := range files {
		body, err := Files.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}

		if _, err := tmpl.Parse(string(body)); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
	}

	if tmpl.Lookup("frames") == nil {
		t.Error(`the details tab includes {{ template "frames" }}, which is not defined`)
	}
}

// A proof frame shows the predeploy that enters it, its verifier, claim and proof length.
func TestFramesTemplateShowsProofClaims(t *testing.T) {
	data := &models.TransactionPageData{
		IsFrameTx:  true,
		FrameCount: 2,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Mode: 3, ModeName: "Proof", Species: "Proof", IsProof: true, ProofVerifierName: "SECP256K1",
				ProofKey: make([]byte, 32), ProofMsg: make([]byte, 32), ProofMsgIsSigHash: true, ProofLen: 65,
				CallerAddr: []byte{0xaa}, CallerLabel: "ENTRY_POINT",
				HasTarget: true, TargetAddr: []byte{0x81, 0xa1}, TargetLabel: "SECP256K1_VERIFIER",
				Data: make([]byte, 129), DataLen: 129, Status: 1, StatusText: "Success", BatchSize: 1},
			{Index: 1, Mode: 3, ModeName: "Proof", Species: "Proof", IsProof: true, ProofVerifierName: "contract",
				ProofKey: make([]byte, 32), ProofMsg: []byte{0xab}, ProofLen: 3, ProofCommitted: true,
				HasTarget: true, TargetAddr: []byte{0xc0, 0xde}, Data: make([]byte, 67), DataLen: 67,
				Status: 1, StatusText: "Success", BatchIndex: 1, BatchSize: 1},
		},
	}

	got := renderFrames(t, data)

	for _, want := range []string{"SECP256K1 proof", "contract proof", "zero: the transaction's signature hash", "committed", "65 bytes", "provisional devnet address", "ENTRY_POINT, a predeploy with no code"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Errorf("rendered output missing %q", want)
		}
	}
}

// A dependency frame shows what it declares in place of a call it never makes.
func TestFramesTemplateShowsDependencies(t *testing.T) {
	data := &models.TransactionPageData{
		IsFrameTx:  true,
		FrameCount: 1,
		Frames: []*models.TransactionPageDataFrame{
			{Index: 0, Mode: 5, ModeName: "DEP_VERIFY", Species: "Dependencies", IsDependency: true,
				Dependencies: []*models.TransactionPageDataFrameDependency{
					{Index: 0, Scheme: 0x10, SchemeName: "leanSPHINCS", DataHash: make([]byte, 32),
						VerificationKey: []byte{0x11, 0x22}, SignsTransaction: true, VerificationGas: 3000},
				},
				Data: make([]byte, 96), DataLen: 96, Status: 1, StatusText: "Success", BatchSize: 1},
		},
	}

	got := renderFrames(t, data)

	for _, want := range []string{"1 dependency", "leanSPHINCS", "0x1122", "zero: the transaction's signature hash", "runs no code"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Errorf("rendered output missing %q", want)
		}
	}

	if bytes.Contains([]byte(got), []byte(`class="frm-caller"`)) {
		t.Error("a dependency frame makes no call and must not show a caller")
	}
}

// A dependency frame's placeholder trace root has no caller or target addresses and renders
// its no-code label instead of fake address links.
func TestInternalTxsTemplateShowsNoCodeDependencyRoot(t *testing.T) {
	body, err := Files.ReadFile("transaction/internaltxs.html")
	if err != nil {
		t.Fatalf("read internaltxs.html: %v", err)
	}

	tmpl, err := template.New("internaltxs").Funcs(template.FuncMap(templateFuncs)).Parse(string(body))
	if err != nil {
		t.Fatalf("parse internaltxs.html: %v", err)
	}

	data := &models.TransactionPageData{
		IsFrameTx:       true,
		InternalTxCount: 1,
		InternalTxs: []*models.TransactionPageDataInternalTx{
			{
				CallIndex:    0,
				Depth:        0,
				CallType:     0,
				TypeName:     "CALL",
				MethodName:   "dependencies",
				HasTraceData: true,
				HasFrame:     true,
				FrameIndex:   0,
			},
		},
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "internaltxs", data); err != nil {
		t.Fatalf("render internaltxs.html: %v", err)
	}

	got := buf.String()
	if !bytes.Contains([]byte(got), []byte("dependencies — runs no code")) {
		t.Errorf("rendered internaltxs missing dependency label: %s", got)
	}

	if bytes.Contains([]byte(got), []byte(`class="itx-arrow"`)) {
		t.Error("a no-code dependency root must not render a caller -> target arrow")
	}
}
