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
	Failed bool
}

func (w *UpgradeWindow) Marker() (link string, title string, icon string) {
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

	return link, title, icon
}

func FormatUpgradeMarker(link string, title string, icon string) template.HTML {
	if title == "" {
		return ""
	}

	marker := fmt.Sprintf(`<i class="fas %s text-info ms-1" data-bs-toggle="tooltip" data-bs-placement="top" data-bs-title="%s"></i>`, html.EscapeString(icon), html.EscapeString(title))
	if link == "" {
		return template.HTML(marker)
	}

	return template.HTML(fmt.Sprintf(`<a href="%s" target="_blank" rel="noopener noreferrer">%s</a>`, html.EscapeString(link), marker))
}
