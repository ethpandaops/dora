package templates

import (
	"bytes"
	"html/template"
	"strings"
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
		"_shared/pager.html",
		"_svg/professor.html",
	)

	summary := &models.AttestingSetsSummary{
		CoreSize:            7168,
		OrbitSize:           1024,
		CoreCount:           7168,
		OrbitCount:          1024,
		OrbitCandidateCount: 16758,
		UnselectedCount:     16758,
		IneligibleCount:     50,
		ActiveCount:         25000,
		HasCoreEntryBalance: true,
		CoreEntryBalance:    96000000000,
		CoreBalance:         2080000000000,
		OrbitBalance:        32000000000,
		ActiveBalance:       2176000000000,
		HasParticipation:    true,
		HasPreviousSet:      true,
		EnteredOrbitCount:   1024,
		LeftOrbitCount:      1024,
		ChangeCount:         2048,
		VizOutsideCount:     16808,
		VizOutsideDrawn:     16384,
	}
	pager := &models.PagerData{PageNum: 1, TotalPages: 144, HasNext: true, HasLast: true, NextLink: "/validators/attesting_sets?c=50&epoch=12&p=2", LastLink: "/validators/attesting_sets?c=50&epoch=12&p=144", ShowInput: true, JumpAction: "/validators/attesting_sets", JumpPageField: "p"}
	data := &models.AttestingSetsPageData{
		Epoch:           12,
		CurrentEpoch:    12,
		IsAvailable:     true,
		HasPrevEpoch:    true,
		PrevEpoch:       11,
		HasNextEpoch:    true,
		NextEpoch:       13,
		AvailableEpochs: []uint64{13, 12, 11},
		ViewQuery:       "q=prysm",
		PrevEpochLink:   "/validators/attesting_sets?epoch=11&q=prysm",
		NextEpochLink:   "/validators/attesting_sets?epoch=13&q=prysm",
		Summary:         summary,
		Tab:             "core",
		Filter:          "prysm",
		PageSize:        50,
		FilteredCount:   7168,
		FirstItem:       1,
		LastItem:        2,
		CoreRows: []*models.AttestingSetsPageDataMember{
			{Index: 9, Name: "prysm-9", EffectiveBalance: 2048000000000, Rank: 1, Attested: 1},
			{Index: 1, EffectiveBalance: 32000000000, Rank: 2, Attested: 2, Change: "orbit"},
		},
		Pager: pager,
	}

	render := func(data *models.AttestingSetsPageData) string {
		var out bytes.Buffer
		if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
			t.Fatalf("execute attesting sets template: %v", err)
		}
		return out.String()
	}

	html := render(data)
	plain := strings.ReplaceAll(html, `<span class="thousands-separator"></span>`, ",")
	for _, want := range []string{
		"prysm-9", "7,168", "missed", `data-epochs="13,12,11"`, `data-src="/validators/attesting_sets/data?epoch=12"`,
		"Showing 16,384 of 16,808 candidates", "2,048 ETH", "2,080 ETH", "96 ETH", "2,176 ETH effective", `class="as-cell-balance"`, `class="as-pager"`, "Showing 1 to 2 of 7,168", `href="/validators/attesting_sets?epoch=11&amp;q=prysm"`,
		`<option value="50" selected>50</option>`, "of 144", `id="as-status"`, "attesting-role-orbit",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("attesting sets template missing %q", want)
		}
	}
	if strings.Contains(plain, ".0000 ETH") {
		t.Fatalf("attesting sets template shows effective balances with decimals")
	}
	if strings.Contains(html, `id="as-data"`) {
		t.Fatalf("attesting sets template still inlines the visual data")
	}
	if n := strings.Count(html, "<tr>"); n != 3 {
		t.Fatalf("attesting sets template renders %d table rows, want the header and the 2 rows of the page", n)
	}

	data.Tab = "orbit"
	data.CoreRows = nil
	data.OrbitRows = []*models.AttestingSetsPageDataMember{{Index: 7, Name: "lighthouse-7", EffectiveBalance: 32000000000, Attested: 3, Change: "candidate"}}
	html = render(data)
	if !strings.Contains(html, "lighthouse-7") || !strings.Contains(html, `id="as-orbit"`) || strings.Contains(html, `id="as-core"`) {
		t.Fatalf("attesting sets orbit tab output unexpected")
	}

	data.Tab = "changes"
	data.OrbitRows = nil
	data.ChangeRows = []*models.AttestingSetsPageDataChange{{Index: 3, EffectiveBalance: 32000000000, FromRole: "orbit", ToRole: "candidate"}}
	html = render(data)
	if !strings.Contains(strings.ReplaceAll(html, `<span class="thousands-separator"></span>`, ","), "Entered orbit: <b>1,024</b>") || !strings.Contains(html, `id="as-changes"`) {
		t.Fatalf("attesting sets changes tab output unexpected")
	}

	data.ChangeRows = nil
	data.FilteredCount = 0
	data.Pager = nil
	html = render(data)
	if !strings.Contains(html, "No change matches the filter.") {
		t.Fatalf("attesting sets empty filter output unexpected")
	}

	unavailable := &models.AttestingSetsPageData{Epoch: 3, UnavailableReason: "Dora holds no attesting set for epoch 3.", AvailableEpochs: []uint64{12}}
	html = render(unavailable)
	if !strings.Contains(html, "holds no attesting set") || strings.Contains(html, "as-canvas") || strings.Contains(html, "as-members") {
		t.Fatalf("unavailable attesting sets template output unexpected")
	}
}
