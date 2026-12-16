package ui

import (
	"strings"
	"testing"
	"time"
)

func TestPageQuiet(t *testing.T) {
	now := time.Now()
	ago := func(s int) time.Time { return now.Add(-time.Duration(s) * time.Second) }
	cases := []struct {
		name                 string
		ping, nav, watchFrom time.Time
		want                 bool
	}{
		{"pinged recently", ago(5), ago(600), time.Time{}, false},
		{"quiet for 30 s", ago(30), ago(600), ago(600), true},
		{"never pinged, loaded 30 s ago", time.Time{}, ago(30), time.Time{}, true},
		{"just navigated", ago(600), ago(3), time.Time{}, false},
		// The computer slept (or the window thread was stuck) until 2 s ago: the page couldn't ping.
		{"after sleep", ago(3600), ago(7200), ago(2), false},
		{"quiet after waking up too", ago(3600), ago(7200), ago(25), true},
	}
	for _, c := range cases {
		if got := pageQuiet(now, c.ping, c.nav, c.watchFrom); got != c.want {
			t.Errorf("%s: pageQuiet = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLogURLDropsTokens(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:7411/overview?t=0123abcd#settings": "http://127.0.0.1:7411/overview",
		"https://user:pass@shop.example.com/a/b?token=x":     "https://shop.example.com/a/b",
		"https://widgets.example.com/":                       "https://widgets.example.com/",
		"data:text/html,<p>hi</p>":                           "data:…",
		"file:///C:/Users/a/.kube/config":                    "file:…",
	}
	for in, want := range cases {
		if got := logURL(in); got != want {
			t.Errorf("logURL(%q) = %q, want %q", in, got, want)
		}
	}
	if got := logURL("http://[::1"); got != "(unreadable URL)" {
		t.Errorf("unreadable URL logged as %q", got)
	}
}

// On Windows a headless run never logs the overview URL: it carries the token.
func TestHeadlessStartKeepsTheTokenOffWindows(t *testing.T) {
	u := "http://127.0.0.1:7411/overview?t=0123abcd"
	msg, attrs := headlessStart("windows", u)
	if len(attrs) != 0 || strings.Contains(msg, "0123abcd") || !strings.Contains(msg, "--open") {
		t.Errorf("windows: %q %v", msg, attrs)
	}
	if _, attrs := headlessStart("linux", u); len(attrs) != 2 || attrs[1] != u {
		t.Errorf("linux: the URL to open must be logged, got %v", attrs)
	}
}
