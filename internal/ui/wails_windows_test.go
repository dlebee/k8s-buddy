package ui

import (
	"strings"
	"testing"
)

func TestProcessFailedKind(t *testing.T) {
	for k, want := range map[int]string{0: "browser process exited", failedFrameRender: "frame render process exited", failedGPU: "GPU process exited", 42: "42"} {
		if got := processFailedKind(k); got != want {
			t.Errorf("kind %d = %q", k, got)
		}
	}
}

func TestPingScript(t *testing.T) {
	if !strings.Contains(pingScript, "'ping:' + document.visibilityState") || !strings.Contains(pingScript, "visibilitychange") {
		t.Errorf("pages must say whether they are visible when they ping:\n%s", pingScript)
	}
	if !strings.Contains(pingScript, "wv.postMessage = (m) => send(String(m))") {
		t.Errorf("pages must only post strings (the binding quits on anything else):\n%s", pingScript)
	}
}

func TestPageMessageTakesOnlyPings(t *testing.T) {
	d := &wailsDriver{}
	if !d.pageMessage(charName, "ping:visible") {
		t.Error("a ping is the page watch's")
	}
	for _, m := range []string{"", "click", "drag:1:2", "bubble:on"} {
		if d.pageMessage(charName, m) {
			t.Errorf("%q is the buddy's", m)
		}
	}
}

func TestWebView2NeededSaysWhereToGetIt(t *testing.T) {
	if !strings.Contains(webView2Needed, "https://developer.microsoft.com/microsoft-edge/webview2/") {
		t.Errorf("the message must give the download page:\n%s", webView2Needed)
	}
}

func TestSettings3ID(t *testing.T) {
	if iidSettings3.String() != "{FDB5AB74-AF33-4854-84F0-0A631DEB5EBA}" {
		t.Errorf("ICoreWebView2Settings3 is %s", iidSettings3)
	}
}
