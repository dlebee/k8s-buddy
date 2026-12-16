package ui

import (
	"net/url"
	"time"
)

// pingLost is how long a shown page may go without a ping before it is loaded again.
const pingLost = 20 * time.Second

// pageQuiet reports whether a shown page has gone quiet for longer than pingLost: no ping since
// its last ping, its last navigation, or the moment the watch could see pings again
// (watchingSince: after the computer slept or the window thread was stuck, pings couldn't
// arrive, and a page that just couldn't say so must not be loaded again and lose what is open).
func pageQuiet(now, pingAt, navAt, watchingSince time.Time) bool {
	since := pingAt
	for _, t := range []time.Time{navAt, watchingSince} {
		if t.After(since) {
			since = t
		}
	}
	return now.Sub(since) > pingLost
}

// logURL is u as the log shows it: without its query, fragment or user info, which can carry
// tokens (a link in cluster data, or one of the app's own page URLs). Other schemes (data:,
// javascript:, file:) are only named: what follows can be a whole page.
func logURL(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "(unreadable URL)"
	}
	if p.Scheme != "http" && p.Scheme != "https" {
		return p.Scheme + ":…"
	}
	p.User, p.RawQuery, p.Fragment, p.RawFragment, p.ForceQuery = nil, "", "", "", false
	return p.String()
}
