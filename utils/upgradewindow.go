package utils

import (
	"fmt"
	"html"
	"html/template"
)

type UpgradeWindow struct {
	Host   string
	Work   string
	Open   bool
	Failed bool
}

var UpgradeWindowLookup func(slot uint64, proposer uint64) *UpgradeWindow

func FormatUpgradeWindow(slot uint64, proposer uint64) template.HTML {
	if UpgradeWindowLookup == nil {
		return ""
	}

	w := UpgradeWindowLookup(slot, proposer)
	if w == nil {
		return ""
	}

	work := "an upgrade"
	switch w.Work {
	case "image":
		work = "a container upgrade"
	case "packages":
		work = "a package upgrade"
	case "reboot":
		work = "a reboot"
	}

	title := fmt.Sprintf("Expected downtime: upgradoor was running %s on %s", work, w.Host)
	if w.Failed {
		title += " (the upgrade failed)"
	}

	return template.HTML(fmt.Sprintf(`<i class="fas fa-wrench text-info ms-1" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="%s"></i>`, html.EscapeString(title)))
}
