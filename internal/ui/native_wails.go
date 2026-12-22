//go:build darwin || windows || (linux && purego)

package ui

// The app's windows: the floating buddy, the alert panel, the overview and the menu bar or tray
// icon, made with Wails. This file holds how they behave, the same on macOS, Windows and Linux;
// wails_darwin.go, wails_windows.go and wails_linux.go hold what each needs that Wails has no
// option for. All pages are HTML served by the app's own local server.
//
// Places on screen are in the system's own units, from the top left: points on macOS and Linux,
// pixels on Windows, where a view's scale says how many go in a point.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const nativeAvailable = true

// AppKit and GTK must own the process main thread.
func init() { runtime.LockOSThread() }

const (
	// Must match the layout in web/character.html.
	charW, charH, hitW, hitH = 280, 200, 120, 140
	panelW, panelH           = 400, 580
	overW, overH             = 1280, 780
	overMinW, overMinH       = 720, 420

	charName, panelName, overviewName = "buddy", "panel", "overview"

	// panelReopen: a click on the buddy or the tray takes the focus from the panel, which hides it
	// just before the click arrives. Within this time the panel counts as still open.
	panelReopen = 300 * time.Millisecond
	// bubbleFade is a little longer than the speech bubble's fade-out in web/character.html.
	bubbleFade = 350 * time.Millisecond
)

type wailsDriver struct {
	o    Options
	app  *application.App
	home *url.URL

	mu    sync.Mutex
	ready bool     // the windows exist: work goes straight to the main thread
	queue []func() // work that came in before that

	quitOnce sync.Once

	// Main-thread state.
	char, panel, overview *view
	tray                  *application.SystemTray
	toggles               []*application.MenuItem // "Hide Buddy", in the tray's menu and the buddy's
	charShown             bool
	panelWasOpen          bool // when the mouse went down on the buddy
	panelFromTray         bool // the panel was opened from the tray icon
	bubbleOn              bool
	charScale             float64
	zoom                  float64
	panelHiddenAt         time.Time
	dragging              bool
	dragX, dragY          int // the pointer's place in the buddy's window while it's dragged
	state                 windowState
}

// windowState is where the windows were, kept across launches.
type windowState struct {
	CharRight  int  `json:"charRight"` // the buddy's bottom-right corner on screen
	CharBottom int  `json:"charBottom"`
	CharPlaced bool `json:"charPlaced"`
	OverviewW  int  `json:"overviewW,omitempty"`
	OverviewH  int  `json:"overviewH,omitempty"`
}

// noTransport takes the place of Wails' own way for pages to call Go. k8s-buddy's pages use the
// app's local API: they get no calls, events, window or dialog functions from Wails.
type noTransport struct{}

func (noTransport) Start(context.Context, *application.MessageProcessor) error { return nil }
func (noTransport) JSClient() []byte                                           { return nil }
func (noTransport) Stop() error                                                { return nil }
func (noTransport) DispatchWailsEvent(*application.CustomEvent)                {}

func newNative(o Options) Driver {
	if err := prepareDesktop(); err != nil {
		return withoutDesktop(o, err)
	}
	clearWailsEnv()
	home, err := url.Parse(o.OverviewURL)
	if err != nil {
		o.Log.Error("overview URL", "err", err)
		return newHeadless(o)
	}
	scale := o.CharacterScale
	if scale <= 0 || scale > 1 {
		scale = 1
	}
	d := &wailsDriver{o: o, home: home, charScale: scale, zoom: pageBase}
	theApp(d)
	d.loadState()
	nothing := http.HandlerFunc(http.NotFound) // Wails serves no pages: they come from the local server
	opts := application.Options{
		Name:   "k8s-buddy",
		Icon:   appIcon,
		Logger: o.Log,
		Assets: application.AssetOptions{
			Handler:        nothing,
			Middleware:     func(http.Handler) http.Handler { return nothing },
			DisableLogging: true,
		},
		Transport:                   noTransport{},
		RawMessageHandler:           d.onMessage,
		DisableDefaultSignalHandler: true, // main.go has its own
		OnShutdown:                  d.onQuit,
		ErrorHandler:                func(err error) { o.Log.Warn("window", "err", err) },
	}
	d.platformOptions(&opts)
	d.app = application.New(opts)
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		application.InvokeSync(d.start)
	})
	return d
}

// clearWailsEnv drops the environment variables Wails acts on: one has it replace an app bundle and
// exit instead of starting (its updater, which k8s-buddy doesn't use), another points the windows at
// a development server.
func clearWailsEnv() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "WAILS_") || name == "FRONTEND_DEVSERVER_URL" {
			_ = os.Unsetenv(name)
		}
	}
}

func (d *wailsDriver) Run() {
	if err := d.app.Run(); err != nil {
		d.o.Log.Error("the window system stopped", "err", err)
	}
	d.onQuit()
}

func (d *wailsDriver) onQuit() {
	d.quitOnce.Do(func() {
		if d.o.OnQuit != nil {
			d.o.OnQuit()
		}
	})
}

// post runs f on the main thread, once the windows exist.
func (d *wailsDriver) post(f func()) {
	d.mu.Lock()
	if !d.ready {
		d.queue = append(d.queue, f)
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	application.InvokeAsync(f)
}

func (d *wailsDriver) start() {
	d.makeTray()
	d.makePanel()
	if canPlaceWindows() {
		d.makeCharacter()
	} else {
		d.o.Log.Info("the floating buddy needs X11 or XWayland: Wayland doesn't let an app place a window or keep it on top")
	}
	if overviewAtStart {
		d.makeOverview("")
	}
	d.started()
	d.mu.Lock()
	d.ready = true
	queue := d.queue
	d.queue = nil
	d.mu.Unlock()
	for _, f := range queue {
		f()
	}
	if d.o.ShowCharacter {
		d.setCharacterVisible(true, false)
	}
	d.stayReachable()
}

// stayReachable opens the overview when nothing else of k8s-buddy can be seen: the buddy is
// hidden and the desktop shows no tray icons (GNOME, without its extension).
func (d *wailsDriver) stayReachable() {
	if !d.charShown && !trayShown() && (d.overview == nil || !d.overview.visible()) {
		d.showOverview("")
	}
}

// --- pages ----------------------------------------------------------------------------------------

// makeView makes a hidden window and shows u in it. The window starts on an empty page: k8s-buddy's
// own is only loaded once the navigation rules are on the web view, and never without them.
func (d *wailsDriver) makeView(o application.WebviewWindowOptions, u, script string) *view {
	o.URL, o.Hidden = "about:blank", true
	o.DevToolsEnabled = d.o.Inspectable
	o.Permissions = map[application.PermissionType]application.Permission{}
	for _, p := range []application.PermissionType{application.PermissionMicrophone, application.PermissionCamera,
		application.PermissionGeolocation, application.PermissionNotifications, application.PermissionClipboardRead} {
		o.Permissions[p] = application.PermissionDeny
	}
	v, err := attach(d.app.Window.NewWithOptions(o), func(to string) bool {
		if pageAllowed(d.home, to) {
			return true
		}
		d.o.Log.Warn("a page tried to leave the app: stopped", "url", logURL(to))
		return false
	}, func() {
		d.o.Log.Warn("a window's page stopped working: loading it again", "window", o.Name)
	})
	if err != nil {
		d.o.Log.Error("a window can't be shown safely", "window", o.Name, "err", err)
		return nil
	}
	// Pages here are zoomed by the web view (Display size), so they don't zoom themselves with CSS.
	v.addScript("window.buddyNative = true;\n" + script)
	v.load(u)
	return v
}

// pageAllowed keeps the web views on the app's own local server, as on macOS and Windows: they
// have no address bar, so a page from anywhere else (a link that slipped into cluster data, a
// port-forwarded app) would look like part of k8s-buddy. Links meant for the browser go through
// the API.
func pageAllowed(home *url.URL, to string) bool {
	if to == "about:blank" {
		return true
	}
	u, err := url.Parse(to)
	return err == nil && home.Host != "" && u.Scheme == "http" && u.Host == home.Host && u.User == nil
}

// --- the buddy ------------------------------------------------------------------------------------

// charScript has the buddy's page say when it is clicked, dragged or right-clicked, and when its
// speech bubble shows. The drag itself follows the pointer (dragStep). POST is the platform's
// way for a page to send a message (postMessage).
const charScript = `window.addEventListener('DOMContentLoaded', () => {
  const post = (m) => POST(m);
  const buddy = document.getElementById('buddy');
  let down = null;
  if (buddy) buddy.addEventListener('pointerdown', (e) => { if (e.button === 0) { down = { x: e.clientX, y: e.clientY }; post('down'); } });
  window.addEventListener('pointermove', (e) => {
    if (down && (Math.abs(e.clientX - down.x) > 3 || Math.abs(e.clientY - down.y) > 3)) { post('drag:' + Math.round(down.x) + ':' + Math.round(down.y)); down = null; }
  });
  window.addEventListener('pointerup', () => { if (down) { down = null; post('click'); } });
  window.addEventListener('contextmenu', (e) => { e.preventDefault(); down = null; post('menu:' + Math.round(e.clientX) + ':' + Math.round(e.clientY)); });
  const bubble = document.getElementById('bubble');
  if (bubble) new MutationObserver(() => post(bubble.classList.contains('on') ? 'bubble:on' : 'bubble:off'))
    .observe(bubble, { attributes: true, attributeFilter: ['class'] });
});`

func (d *wailsDriver) charSize() (int, int) {
	s := d.char.scale()
	return int((charW - hitW + hitW*d.charScale) * s), int(charH * s)
}

func (d *wailsDriver) hitSize() (int, int) {
	s := d.char.scale() * d.charScale
	return int(hitW * s), int(hitH * s)
}

func (d *wailsDriver) makeCharacter() {
	o := floatingOptions(charName, "k8s-buddy", int(charW-hitW+hitW*d.charScale), charH)
	mouse := ""
	if postMessage != "" {
		mouse = strings.ReplaceAll(charScript, "POST", postMessage)
	}
	d.char = d.makeView(o, d.o.CharacterURL, fmt.Sprintf("window.buddyScale = %g;\n%s", d.charScale, mouse))
	if d.char == nil {
		return
	}
	d.char.makeFloating()
	d.neverClose(d.char)
	if x, y, ok := d.char.oldPlace(); ok && !d.state.CharPlaced {
		d.state.CharRight, d.state.CharBottom, d.state.CharPlaced = x, y, true
	}
}

// placeCharacter puts the buddy where it was (its bottom-right corner), or at the bottom right of
// the screen, sized for its scale and kept on screen.
func (d *wailsDriver) placeCharacter() {
	if d.char == nil {
		return
	}
	w, h := d.charSize()
	right, bottom := d.state.CharRight, d.state.CharBottom
	if !d.state.CharPlaced {
		wa := workArea(0, 0)
		right, bottom = wa.right()-16, wa.bottom()-16
	}
	hw, hh := d.hitSize()
	right, bottom = keepOnScreen(right, bottom, hw, hh, workArea(right-1, bottom-1))
	d.char.setBounds(area{right - w, bottom - h, w, h})
	d.applyCharRegion()
}

// keepOnScreen moves a buddy whose bottom-right corner is at right, bottom so its own area (hw by
// hh, without the bubble's room beside it) is inside the screen's work area.
func keepOnScreen(right, bottom, hw, hh int, wa area) (int, int) {
	return min(max(right, wa.X+hw), wa.right()), min(max(bottom, wa.Y+hh), wa.bottom())
}

// applyCharRegion lets the buddy's window take the mouse only over the buddy, so the rest of it
// never blocks clicks meant for apps underneath.
func (d *wailsDriver) applyCharRegion() {
	w, h := d.charSize()
	hw, hh := d.hitSize()
	d.char.setInput(area{w - hw, h - hh, hw, hh}, d.bubbleOn)
}

func (d *wailsDriver) setCharacterVisible(v, notify bool) {
	if d.char == nil || v == d.charShown {
		return
	}
	d.charShown = v
	if v {
		d.placeCharacter()
		d.char.show()
		d.placeCharacter() // again: some window managers only place a window that is shown
	} else {
		d.char.hide()
		d.hidePanel()
	}
	label := "Show Buddy"
	if v {
		label = "Hide Buddy"
	}
	for _, t := range d.toggles {
		t.SetLabel(label)
	}
	if notify && d.o.OnCharacterVisible != nil {
		go d.o.OnCharacterVisible(v)
	}
}

// onMessage gets what the buddy's page says (charScript), on a goroutine of Wails'.
func (d *wailsDriver) onMessage(w application.Window, m string, from *application.OriginInfo) {
	if w == nil || from == nil || !fromHome(d.home, from.Origin) {
		return
	}
	d.post(func() {
		if !d.pageMessage(w.Name(), m) && w.Name() == charName {
			d.charMessage(m)
		}
	})
}

// fromHome says whether a message came from the app's own server. Some platforms give the whole
// address, others only its origin.
func fromHome(home *url.URL, origin string) bool {
	return origin != "about:blank" && pageAllowed(home, origin)
}

func (d *wailsDriver) charMessage(m string) {
	var x, y int
	switch {
	case m == "down":
		// The click takes the focus from the panel, which hides it: look before it's over.
		d.panelWasOpen = d.panel.visible() || time.Since(d.panelHiddenAt) < panelReopen
	case m == "click":
		// A second click while the alert panel is open goes on to the full overview.
		if d.panelWasOpen {
			d.showOverview("")
		} else {
			d.togglePanel()
		}
	case scan(m, "drag:%d:%d", &x, &y):
		d.hidePanel()
		d.startDrag(x, y)
	case scan(m, "menu:%d:%d", &x, &y):
		d.hidePanel()
		d.char.win.OpenContextMenu(&application.ContextMenuData{Id: charName, X: x, Y: y})
	case m == "bubble:on":
		d.bubbleOn = true
		d.applyCharRegion()
	case m == "bubble:off":
		// Where the buddy's window is cut to its input area, wait until the bubble has faded out.
		d.bubbleOn = false
		time.AfterFunc(bubbleFade, func() { d.post(d.applyCharRegion) })
	}
}

func scan(s, format string, args ...any) bool {
	n, err := fmt.Sscanf(s, format, args...)
	return err == nil && n == len(args)
}

func (d *wailsDriver) startDrag(x, y int) {
	if d.dragging {
		return
	}
	s := d.char.scale()
	d.dragging, d.dragX, d.dragY = true, int(float64(x)*s), int(float64(y)*s)
	go func() {
		t := time.NewTicker(15 * time.Millisecond)
		defer t.Stop()
		for more := true; more; <-t.C {
			more = application.InvokeSyncWithResult(d.dragStep)
		}
	}()
}

// dragStep moves the buddy under the pointer; false once the button is let go.
func (d *wailsDriver) dragStep() bool {
	x, y, held := pointer()
	w, h := d.charSize()
	d.state.CharRight, d.state.CharBottom, d.state.CharPlaced = x-d.dragX+w, y-d.dragY+h, true
	if held {
		d.char.move(x-d.dragX, y-d.dragY)
		return true
	}
	d.dragging = false
	hw, hh := d.hitSize()
	d.state.CharRight, d.state.CharBottom = keepOnScreen(d.state.CharRight, d.state.CharBottom, hw, hh, workArea(x, y))
	d.placeCharacter()
	d.saveState()
	return false
}

// --- the alert panel ------------------------------------------------------------------------------

func (d *wailsDriver) makePanel() {
	d.panel = d.makeView(floatingOptions(panelName, "k8s-buddy alerts", panelW, panelH), d.o.PanelURL, "")
	if d.panel == nil {
		return
	}
	d.panel.makeFloating()
	d.panel.setZoom(d.zoom)
	d.neverClose(d.panel)
	d.panel.win.OnWindowEvent(events.Common.WindowLostFocus, func(*application.WindowEvent) {
		d.post(d.panelLostFocus)
	})
}

// panelLostFocus hides the panel when something else is used, unless it has the focus again by now.
func (d *wailsDriver) panelLostFocus() {
	if d.panel.visible() && !d.panel.focused() {
		d.hidePanel()
		d.panelHiddenAt = time.Now()
	}
}

// neverClose keeps a window that something asks to close (an installer, the task list): it only
// hides from k8s-buddy's own menu, and a floating window that was gone couldn't come back.
func (d *wailsDriver) neverClose(v *view) {
	v.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) { e.Cancel() })
}

// positionPanel puts the panel beside the buddy, or by the menu bar or tray icon when the buddy
// is hidden.
func (d *wailsDriver) positionPanel() {
	var anchor area
	beside := d.charShown && !d.panelFromTray
	if beside {
		b := d.char.bounds()
		hw, hh := d.hitSize()
		anchor = area{b.right() - hw, b.bottom() - hh, hw, hh}
	} else {
		anchor = trayIcon()
	}
	wa := workArea(anchor.X, anchor.Y)
	d.panel.setBounds(panelPlace(anchor, wa, d.zoom, d.panel.scale(), beside))
}

// panelPlace is where the panel goes for the buddy (or the pointer) at anchor. The page inside is
// zoomed by Display size: the panel grows with it, never past the screen.
func panelPlace(anchor, wa area, zoom, scale float64, beside bool) area {
	w, h := min(int(panelW*zoom*scale), wa.W), min(int(panelH*zoom*scale), wa.H)
	overlap := int(14 * scale)
	x, y := anchor.X-w/2, anchor.bottom()-h
	if beside {
		x = anchor.X - w + overlap
		if x < wa.X {
			x = anchor.right() - overlap
		}
	}
	return area{min(max(x, wa.X), wa.right()-w), min(max(y, wa.Y), wa.bottom()-h), w, h}
}

func (d *wailsDriver) togglePanel() { d.togglePanelFrom(false) }

// togglePanelFrom opens or closes the panel, by the tray icon when that is what was clicked.
func (d *wailsDriver) togglePanelFrom(tray bool) {
	switch {
	case d.panel == nil:
		d.showOverview("")
	case d.panel.visible():
		d.hidePanel()
	case time.Since(d.panelHiddenAt) < panelReopen:
	default:
		d.panelFromTray = tray
		if canPlaceWindows() {
			d.positionPanel()
		}
		d.panel.present()
		if canPlaceWindows() {
			d.positionPanel() // again: some window managers only place a window that is shown
		}
	}
}

func (d *wailsDriver) hidePanel() {
	if d.panel.visible() {
		d.panel.hide()
	}
}

// --- the overview ---------------------------------------------------------------------------------

func (d *wailsDriver) showOverview(tab string) {
	d.hidePanel()
	tab = sanitizeTab(tab)
	if d.overview == nil {
		if !d.makeOverview(tab) {
			return
		}
	} else if tab != "" && d.overview.loading() {
		d.overview.load(d.o.OverviewURL + "#" + tab)
	} else if tab != "" {
		d.overview.eval(fmt.Sprintf("window.buddyShowTab && buddyShowTab('%s')", tab))
	}
	d.overview.present()
	d.overviewShown(true)
}

func (d *wailsDriver) makeOverview(tab string) bool {
	u := d.o.OverviewURL
	if tab != "" {
		u += "#" + tab
	}
	d.overview = d.makeView(application.WebviewWindowOptions{
		Name: overviewName, Title: "k8s-buddy", Width: overW, Height: overH,
		BackgroundColour: application.NewRGB(11, 14, 20), // the page's own background, while it loads
		KeyBindings:      d.overviewKeys(),
	}, u, "")
	if d.overview == nil {
		return false
	}
	d.overview.setZoom(d.zoom)
	d.sizeOverview()
	d.overview.win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		// Closing the overview hides it; the app keeps running, as on macOS and Windows.
		e.Cancel()
		d.post(d.closeOverview)
	})
	return true
}

// overviewKeys: on macOS the menu has these, with Cmd, and WebView2 has its own.
func (d *wailsDriver) overviewKeys() map[string]func(application.Window) {
	if runtime.GOOS != "linux" {
		return nil
	}
	return map[string]func(application.Window){
		"ctrl+w": func(w application.Window) { w.Close() },
		"ctrl+q": func(application.Window) { d.Quit() },
		"ctrl+r": func(application.Window) { d.post(func() { d.overview.reload() }) },
	}
}

// sizeOverview gives the overview the size it had, or its first one, never more than the screen.
// The page inside is pageBase times larger on some platforms: the window is too, so it shows as
// much.
func (d *wailsDriver) sizeOverview() {
	if d.overview.rememberPlace() {
		return
	}
	x, y, _ := pointer()
	wa := workArea(x, y)
	s := d.overview.scale() * pageBase
	minW, minH := min(int(overMinW*s), wa.W), min(int(overMinH*s), wa.H)
	w, h := int(overW*s), int(overH*s)
	if d.state.OverviewW >= minW && d.state.OverviewH >= minH {
		w, h = d.state.OverviewW, d.state.OverviewH
	}
	w, h = min(w, wa.W), min(h, wa.H)
	d.overview.setMinSize(minW, minH)
	d.overview.setBounds(area{wa.X + (wa.W-w)/2, wa.Y + (wa.H-h)/2, w, h})
	d.overview.keepPlace()
}

func (d *wailsDriver) closeOverview() {
	if b := d.overview.bounds(); b.W > 0 && b.H > 0 {
		d.state.OverviewW, d.state.OverviewH = b.W, b.H
		d.saveState()
	}
	d.overview.hide()
	d.overviewShown(false)
	if !d.charShown && !trayShown() {
		d.o.Log.Info("quitting: the overview was closed, and there is no buddy or tray icon to open it again")
		d.Quit()
	}
}

// --- kept window positions ------------------------------------------------------------------------

func (d *wailsDriver) statePath() string { return filepath.Join(d.o.DataDir, stateFile) }

func (d *wailsDriver) loadState() {
	if b, err := os.ReadFile(d.statePath()); err == nil {
		_ = json.Unmarshal(b, &d.state)
		// The Windows app's file from before there was a charPlaced.
		d.state.CharPlaced = d.state.CharPlaced || d.state.CharRight != 0 || d.state.CharBottom != 0
	}
}

func (d *wailsDriver) saveState() {
	if d.o.DataDir == "" {
		return
	}
	b, _ := json.Marshal(d.state)
	_ = os.WriteFile(d.statePath(), b, 0o600)
}

// --- Driver ---------------------------------------------------------------------------------------

func (d *wailsDriver) SetTray(title, tooltip string) {
	d.post(func() { d.setTrayText(title, tooltip) })
}

func (d *wailsDriver) ShowOverview(tab string)    { d.post(func() { d.showOverview(tab) }) }
func (d *wailsDriver) TogglePanel()               { d.post(d.togglePanel) }
func (d *wailsDriver) HidePanel()                 { d.post(d.hidePanel) }
func (d *wailsDriver) SetCharacterVisible(v bool) { d.post(func() { d.setCharacterVisible(v, false) }) }
func (d *wailsDriver) Quit()                      { d.post(d.app.Quit) }

func (d *wailsDriver) SetDisplaySize(percent int) {
	z := zoomOf(percent) * pageBase
	d.post(func() {
		if z == d.zoom {
			return
		}
		d.zoom = z
		d.overview.setZoom(z)
		d.panel.setZoom(z)
		if d.panel.visible() && canPlaceWindows() {
			d.positionPanel()
		}
	})
}

func (d *wailsDriver) SetCharacterSize(scale float64) {
	if scale <= 0 || scale > 1 {
		scale = 1
	}
	d.post(func() {
		if scale == d.charScale || d.char == nil {
			return
		}
		// Keep the bottom-right corner (where the character stands) where it is.
		if d.charShown {
			b := d.char.bounds()
			d.state.CharRight, d.state.CharBottom, d.state.CharPlaced = b.right(), b.bottom(), true
			d.saveState()
		}
		d.charScale = scale
		d.char.eval(fmt.Sprintf("window.buddyScale = %g; window.buddySetScale && window.buddySetScale(%g)", scale, scale))
		if d.charShown {
			d.placeCharacter()
		}
	})
}
