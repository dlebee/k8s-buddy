//go:build darwin || windows || (linux && purego)

package ui

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestPagesStayInTheApp(t *testing.T) {
	home, _ := url.Parse("http://127.0.0.1:7411/overview.html?token=x")
	for to, want := range map[string]bool{
		"about:blank":                          true,
		"http://127.0.0.1:7411/panel.html":     true,
		"http://127.0.0.1:7411/#settings":      true,
		"https://127.0.0.1:7411/":              false,
		"http://127.0.0.1:7412/":               false, // a port-forwarded app
		"http://shop.example.com/":             false,
		"http://127.0.0.1:7411@example.com/":   false,
		"http://user@127.0.0.1:7411/":          false,
		"http://127.0.0.1:7411.example.com/":   false,
		"javascript:alert(1)":                  false,
		"data:text/html,hello":                 false,
		"file:///etc/hosts":                    false,
		"wails://wails.localhost/":             false,
		"http://wails.localhost/":              false,
		"about:srcdoc":                         false,
		"":                                     false,
		"http://127.0.0.1:7411/%zz":            false,
		"//127.0.0.1:7411/":                    false,
		"blob:http://127.0.0.1:7411/some-uuid": false,
	} {
		if got := pageAllowed(home, to); got != want {
			t.Errorf("pageAllowed(%q) = %v", to, got)
		}
	}
	if pageAllowed(&url.URL{}, "http:///x") {
		t.Error("without a home address no page is allowed")
	}
	if !fromHome(home, "http://127.0.0.1:7411") || fromHome(home, "about:blank") || fromHome(home, "null") || fromHome(home, "") {
		t.Error("only the app's own pages may talk to their window")
	}
}

func TestKeepOnScreen(t *testing.T) {
	wa := area{0, 25, 1600, 900} // its bottom is at 925
	for _, c := range []struct{ right, bottom, wantR, wantB int }{
		{1000, 500, 1000, 500},
		{5000, 5000, 1600, 925}, // its screen was unplugged
		{10, 30, 120, 165},      // dropped half off the top left
		{-900, 500, 120, 500},
	} {
		if r, b := keepOnScreen(c.right, c.bottom, 120, 140, wa); r != c.wantR || b != c.wantB {
			t.Errorf("keepOnScreen(%d, %d) = %d, %d", c.right, c.bottom, r, b)
		}
	}
}

func TestPanelPlace(t *testing.T) {
	wa := area{0, 25, 1600, 900}
	buddy := area{1464, 769, 120, 140}
	if got := panelPlace(buddy, wa, 1, 1, true); got != (area{1464 - 400 + 14, 909 - 580, 400, 580}) {
		t.Errorf("beside the buddy: %v", got)
	}
	if got := panelPlace(area{0, 500, 120, 140}, wa, 1, 1, true); got.X != 120-14 {
		t.Errorf("no room on the left: %v", got)
	}
	// By a menu bar icon at the top, or a tray icon at the bottom right.
	if got := panelPlace(area{1200, 0, 40, 25}, wa, 1, 1, false); got.X != 1000 || got.Y != 25 {
		t.Errorf("under the menu bar: %v", got)
	}
	if got := panelPlace(area{1590, 940, 1, 1}, wa, 1, 1, false); got.right() != wa.right() || got.bottom() != wa.bottom() {
		t.Errorf("above the tray: %v", got)
	}
	// Twice as large (Display size, or the screen's scale): never past the screen.
	if got := panelPlace(buddy, wa, 2, 1, true); got.W != 800 || got.H != wa.H || got.Y != wa.Y {
		t.Errorf("display size 200%%: %v", got)
	}
	if got := panelPlace(buddy, wa, 1, 1.5, true); got.W != 600 || got.right() != buddy.X+21 {
		t.Errorf("screen at 150%%: %v", got)
	}
}

func TestScanTakesWholeMessages(t *testing.T) {
	var x, y int
	if !scan("drag:12:-3", "drag:%d:%d", &x, &y) || x != 12 || y != -3 {
		t.Errorf("drag: %d %d", x, y)
	}
	for _, m := range []string{"", "drag", "drag:1", "menu:1:2", "drag:a:b"} {
		if scan(m, "drag:%d:%d", &x, &y) {
			t.Errorf("%q isn't a drag", m)
		}
	}
}

func TestClearWailsEnv(t *testing.T) {
	t.Setenv("WAILS_UPDATER_HELPER", "1")
	t.Setenv("FRONTEND_DEVSERVER_URL", "http://shop.example.com")
	t.Setenv("BUDDY_KEEP", "1")
	clearWailsEnv()
	for _, k := range []string{"WAILS_UPDATER_HELPER", "FRONTEND_DEVSERVER_URL"} {
		if _, ok := os.LookupEnv(k); ok {
			t.Errorf("%s is still set", k)
		}
	}
	if os.Getenv("BUDDY_KEEP") != "1" {
		t.Error("another variable was dropped")
	}
}

func TestStateIsKept(t *testing.T) {
	d := &wailsDriver{o: Options{DataDir: t.TempDir()}, state: windowState{CharRight: 900, CharBottom: 700, CharPlaced: true, OverviewW: 1300, OverviewH: 800}}
	d.saveState()
	got := &wailsDriver{o: d.o}
	got.loadState()
	if got.state != d.state {
		t.Errorf("got %+v", got.state)
	}
	// The Windows app's file from before Wails.
	if err := os.WriteFile(d.statePath(), []byte(`{"charRight":900,"charBottom":700}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = &wailsDriver{o: d.o}
	got.loadState()
	if !got.state.CharPlaced || got.state.CharRight != 900 {
		t.Errorf("an older version's place was lost: %+v", got.state)
	}
}

func TestCharScriptSendsKnownMessages(t *testing.T) {
	for _, m := range []string{"post('down')", "post('click')", "post('drag:'", "post('menu:'", "'bubble:on'", "'bubble:off'"} {
		if !strings.Contains(charScript, m) {
			t.Errorf("the buddy's page never sends %s", m)
		}
	}
}
