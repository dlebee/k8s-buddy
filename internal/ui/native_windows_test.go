//go:build windows

package ui

import (
	"regexp"
	"strings"
	"testing"
)

func TestCharScriptDoubleClick(t *testing.T) {
	s := charScript(320)
	if strings.Contains(s, "DOUBLE_CLICK_MS") || !strings.Contains(s, "}, 320);") {
		t.Fatalf("double-click time not filled in:\n%s", s)
	}
	for _, m := range []string{"post('click')", "post('dblclick')", "post('drag')", "post('menu')"} {
		if !strings.Contains(s, m) {
			t.Errorf("script never sends %s", m)
		}
	}
}

func TestProcessFailedKind(t *testing.T) {
	if got := processFailedKind(0); got != "browser process exited" {
		t.Errorf("kind 0 = %q", got)
	}
	if got := processFailedKind(6); got != "GPU process exited" {
		t.Errorf("kind 6 = %q", got)
	}
	if got := processFailedKind(42); got != "42" {
		t.Errorf("unknown kind = %q", got)
	}
}

func TestPingScriptSaysVisibility(t *testing.T) {
	if !strings.Contains(pingScript, "'ping:' + document.visibilityState") || !strings.Contains(pingScript, "visibilitychange") {
		t.Fatalf("pages must say whether they are visible when they ping:\n%s", pingScript)
	}
}

// The buddy's window acts only on the messages its own script sends; every one of them is known.
func TestCharMessagesCoverCharScript(t *testing.T) {
	s := charScript(320)
	for _, m := range regexp.MustCompile(`post\('([^']+)'\)`).FindAllStringSubmatch(s, -1) {
		if !charMessages[m[1]] {
			t.Errorf("charScript sends %q, which charMessage ignores", m[1])
		}
	}
	for _, m := range []string{"bubble:on", "bubble:off"} {
		if !strings.Contains(s, "'"+m+"'") || !charMessages[m] {
			t.Errorf("%s not sent or not known", m)
		}
	}
	for _, m := range []string{"", "ping:visible", "quit", "click ", "navigate:http://shop.example.com"} {
		if charMessages[m] {
			t.Errorf("%q must not be a buddy message", m)
		}
	}
}

func TestPingScriptSendsStringsOnly(t *testing.T) {
	if !strings.Contains(pingScript, "wv.postMessage = (m) => send(String(m))") {
		t.Fatalf("pages must only post strings (the binding quits on anything else):\n%s", pingScript)
	}
}

func TestWebView2NeededSaysWhereToGetIt(t *testing.T) {
	if !strings.Contains(webView2Needed, "https://developer.microsoft.com/microsoft-edge/webview2/") {
		t.Fatalf("the message must give the download page:\n%s", webView2Needed)
	}
}
