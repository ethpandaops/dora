package templates

import (
	"bytes"
	"encoding/json"
	"html/template"
	"regexp"
	"testing"

	"github.com/ethpandaops/dora/types"
	"github.com/ethpandaops/dora/types/models"
	"github.com/ethpandaops/dora/utils"
)

func parseHTMLTemplateSet(t *testing.T, paths ...string) *template.Template {
	t.Helper()
	if utils.Config == nil {
		utils.Config = &types.Config{}
	}
	tmpl := template.New("t").Funcs(template.FuncMap(templateFuncs))
	for _, p := range paths {
		body, err := Files.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if _, err := tmpl.Parse(string(body)); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
	}
	return tmpl
}

func TestAttestingSetsPageTemplateExecute(t *testing.T) {
	tmpl := parseHTMLTemplateSet(t,
		"validators_attesting_sets/validators_attesting_sets.html",
		"_svg/professor.html",
	)

	data := &models.AttestingSetsPageData{
		Epoch:               12,
		CurrentEpoch:        12,
		PqForkEpoch:         0,
		IsAvailable:         true,
		HasPrevEpoch:        true,
		PrevEpoch:           11,
		HasNextEpoch:        true,
		NextEpoch:           13,
		AvailableEpochs:     []uint64{13, 12, 11},
		CoreSize:            64,
		OrbitSize:           16,
		CoreCount:           2,
		OrbitCount:          1,
		OrbitCandidateCount: 3,
		UnselectedCount:     2,
		ActiveCount:         5,
		HasCoreEntryBalance: true,
		CoreEntryBalance:    96000000000,
		CoreBalance:         2080000000000,
		OrbitBalance:        32000000000,
		ActiveBalance:       2176000000000,
		HasParticipation:    true,
		HasPreviousSet:      true,
		EnteredOrbitCount:   1,
		LeftOrbitCount:      1,
		Changes: []*models.AttestingSetsPageDataChange{
			{Index: 7, Name: "lighthouse-7", EffectiveBalance: 32000000000, FromRole: "candidate", ToRole: "orbit"},
			{Index: 3, EffectiveBalance: 32000000000, FromRole: "orbit", ToRole: "candidate"},
		},
		CoreMembers: []*models.AttestingSetsPageDataMember{
			{Index: 9, Name: "prysm-9", EffectiveBalance: 2048000000000, Rank: 1, Attested: 1},
			{Index: 1, EffectiveBalance: 32000000000, Rank: 2, Attested: 2},
		},
		OrbitMembers: []*models.AttestingSetsPageDataMember{
			{Index: 7, Name: "lighthouse-7", EffectiveBalance: 32000000000, Attested: 3, Change: "candidate"},
		},
		VizIndices:   []uint64{1, 3, 5, 7, 9},
		VizRoles:     []uint8{0, 2, 3, 1, 0},
		VizPrevRoles: []uint8{0, 1, 3, 2, 0},
		VizBalances:  []uint32{32, 32, 32, 32, 2048},
		VizAttested:  []uint8{2, 0, 0, 3, 1},
		VizNames:     []string{"", "", "", "lighthouse-7", "prysm-9</script>"},
		VizCoreOrder: []uint64{9, 1},
	}

	var out bytes.Buffer
	if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
		t.Fatalf("execute attesting sets template: %v", err)
	}
	html := out.Bytes()
	for _, want := range []string{"prysm-9", "lighthouse-7", "64", "attesting-role-orbit", "missed", "Entered orbit", `data-epochs="13,12,11"`} {
		if !bytes.Contains(html, []byte(want)) {
			t.Fatalf("attesting sets template missing %q", want)
		}
	}

	match := regexp.MustCompile(`(?s)<script type="application/json" id="as-data">(.*?)</script>`).FindSubmatch(html)
	if match == nil {
		t.Fatalf("attesting sets template has no data script")
	}
	var payload struct {
		Epoch     uint64   `json:"epoch"`
		CoreSize  uint64   `json:"coreSize"`
		Indices   []uint64 `json:"indices"`
		Roles     []byte   `json:"roles"`
		PrevRoles []byte   `json:"prevRoles"`
		Balances  []uint32 `json:"balances"`
		Names     []string `json:"names"`
		CoreOrder []uint64 `json:"coreOrder"`
		HasPrev   bool     `json:"hasPrev"`
	}
	if err := json.Unmarshal(match[1], &payload); err != nil {
		t.Fatalf("attesting sets data is not json: %v\n%s", err, match[1])
	}
	if payload.Epoch != 12 || payload.CoreSize != 64 || len(payload.Indices) != 5 || !bytes.Equal(payload.Roles, data.VizRoles) || !bytes.Equal(payload.PrevRoles, data.VizPrevRoles) || payload.Names[4] != "prysm-9</script>" || !payload.HasPrev || payload.CoreOrder[0] != 9 {
		t.Fatalf("attesting sets data mismatch: %+v", payload)
	}

	unavailable := &models.AttestingSetsPageData{Epoch: 3, UnavailableReason: "Dora holds no attesting set for epoch 3.", AvailableEpochs: []uint64{12}}
	out.Reset()
	if err := tmpl.ExecuteTemplate(&out, "page", unavailable); err != nil {
		t.Fatalf("execute unavailable attesting sets template: %v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte("holds no attesting set")) || bytes.Contains(out.Bytes(), []byte("as-canvas")) {
		t.Fatalf("unavailable attesting sets template output unexpected")
	}
}
