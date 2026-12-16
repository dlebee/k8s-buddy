package ui

import (
	"log/slog"
	"os/exec"
	"regexp"
	"runtime"
	"sync"
)

type Options struct {
	CharacterURL string
	PanelURL     string
	OverviewURL  string
	// BrowserOverviewURL returns an overview URL for the default browser (a one-time code, not the
	// token, so the token never lands in browser history).
	BrowserOverviewURL func() string
	ShowCharacter      bool
	// CharacterScale is the buddy's saved size (1, 0.75, 0.5), so its window starts at that size.
	CharacterScale float64
	// Inspectable lets Safari's Web Inspector attach to the web views (development builds only).
	Inspectable bool
	// OnQuit runs synchronously right before the process exits.
	OnQuit func()
	// OnCharacterVisible reports visibility changes made from native UI (tray / context menu).
	OnCharacterVisible func(bool)
	// DataDir is the app's data directory (window positions are kept there on Windows).
	DataDir string
	Log     *slog.Logger
}

// Driver is the platform UI. Run must be called from the main goroutine and blocks.
type Driver interface {
	Run()
	SetTray(title, tooltip string)
	ShowOverview(tab string)
	TogglePanel()
	HidePanel()
	SetCharacterVisible(bool)
	// SetAppSwitcher sets where the app shows: "menubar", "open" or "always" (see config).
	SetAppSwitcher(mode string)
	// SetCharacterSize sets the floating buddy's size, as a share of its full size (1, 0.75, 0.5).
	SetCharacterSize(scale float64)
	// SetDisplaySize zooms the overview and the panel (Settings → Appearance → Display size, in
	// percent; 0 is 100). The buddy keeps its own size.
	SetDisplaySize(percent int)
	Quit()
}

var validTab = regexp.MustCompile(`^[a-z]*$`)

func sanitizeTab(tab string) string {
	if validTab.MatchString(tab) {
		return tab
	}
	return ""
}

func New(o Options, headless bool) Driver {
	if headless || !nativeAvailable {
		return newHeadless(o)
	}
	return newNative(o)
}

type headless struct {
	o    Options
	done chan struct{}
	once sync.Once
}

func newHeadless(o Options) *headless { return &headless{o: o, done: make(chan struct{})} }

func (h *headless) Run() {
	msg, attrs := headlessStart(runtime.GOOS, h.o.OverviewURL)
	h.o.Log.Info(msg, attrs...)
	<-h.done
}

// headlessStart is what a headless run logs when it starts: the overview's URL, to open in a
// browser. Not on Windows: the URL carries the API token, the Windows app's log is a file, and
// the browser would keep the URL in its history. There --open opens the overview with a
// one-time link instead (on the first start, or run again while it is running).
func headlessStart(goos, overviewURL string) (string, []any) {
	if goos == "windows" {
		return "running headless; run k8s-buddy --open (with the same --data-dir) to open the overview in your browser", nil
	}
	return "running headless; open the overview in your browser", []any{"url", overviewURL}
}

func (h *headless) SetTray(string, string)   {}
func (h *headless) TogglePanel()             {}
func (h *headless) HidePanel()               {}
func (h *headless) SetCharacterVisible(bool) {}
func (h *headless) SetAppSwitcher(string)    {}
func (h *headless) SetCharacterSize(float64) {}
func (h *headless) SetDisplaySize(int)       {} // the page zooms itself in a browser

// zoomOf turns a display size in percent into a zoom factor (1 when unset or odd).
func zoomOf(percent int) float64 {
	if percent < 50 || percent > 200 {
		return 1
	}
	return float64(percent) / 100
}

func (h *headless) ShowOverview(tab string) {
	u := h.o.OverviewURL
	if h.o.BrowserOverviewURL != nil {
		u = h.o.BrowserOverviewURL()
	}
	if t := sanitizeTab(tab); t != "" {
		u += "#" + t
	}
	_ = OpenInBrowser(u)
}

// OpenInBrowser opens u in the user's default browser.
func OpenInBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}

func (h *headless) Quit() {
	h.once.Do(func() {
		if h.o.OnQuit != nil {
			h.o.OnQuit()
		}
		close(h.done)
	})
}
