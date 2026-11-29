package utils

import (
	"fmt"
	"html"
	"html/template"
	"net/url"
)

type UpgradeWindow struct {
	Lease  string
	Host   string
	URL    string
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

	icon := fmt.Sprintf(`<i class="fas fa-wrench text-info ms-1" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="%s"></i>`, html.EscapeString(title))
	if w.URL == "" {
		return template.HTML(icon)
	}

	link := fmt.Sprintf("%s/?host=%s&view=history", w.URL, url.QueryEscape(w.Host))
	if w.Lease != "" {
		link = fmt.Sprintf("%s/#lease/%s", w.URL, url.PathEscape(w.Lease))
	}

	return template.HTML(fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`, html.EscapeString(link), icon))
}
