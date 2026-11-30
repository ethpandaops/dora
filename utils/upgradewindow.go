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

func UpgradeWindowLink(slot uint64, proposer uint64) (link string, title string, icon string, ok bool) {
	if UpgradeWindowLookup == nil {
		return "", "", "", false
	}

	w := UpgradeWindowLookup(slot, proposer)
	if w == nil {
		return "", "", "", false
	}

	work := "an upgrade"
	icon = "fa-wrench"
	switch w.Work {
	case "image":
		work = "a container upgrade"
		icon = "fa-code-merge"
	case "packages":
		work = "a package upgrade"
	case "reboot":
		work = "a reboot"
		icon = "fa-power-off"
	}

	title = fmt.Sprintf("Expected downtime: upgradoor was running %s on %s", work, w.Host)
	if w.Failed {
		title += " (the upgrade failed)"
	}

	switch {
	case w.URL == "":
	case w.Lease != "":
		link = fmt.Sprintf("%s/#lease/%s", w.URL, url.PathEscape(w.Lease))
	default:
		link = fmt.Sprintf("%s/?host=%s&view=history", w.URL, url.QueryEscape(w.Host))
	}

	return link, title, icon, true
}

func FormatUpgradeWindow(slot uint64, proposer uint64) template.HTML {
	link, title, icon, ok := UpgradeWindowLink(slot, proposer)
	if !ok {
		return ""
	}

	marker := fmt.Sprintf(`<i class="fas %s text-info ms-1" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="%s"></i>`, icon, html.EscapeString(title))
	if link == "" {
		return template.HTML(marker)
	}

	return template.HTML(fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`, html.EscapeString(link), marker))
}
