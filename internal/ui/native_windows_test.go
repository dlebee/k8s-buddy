//go:build windows

package ui

import (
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
