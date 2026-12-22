package ui

// What the Windows windows need that Wails has no option for: rules for where a page may go, a
// buddy that takes the mouse only where it is drawn, and pages that come back when WebView2 fails.
// Wails owns the app, the windows, their web views and the tray icon.

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

//go:embed appicon_windows.ico
var appIcon []byte

const (
	postMessage = "window.chrome.webview.postMessage"
	// pageBase is how much larger Windows shows the pages at Display size 100%: they are sized for
	// macOS, where a Retina screen draws every point with two pixels. At Windows' 96 dpi the same
	// page drew at half that size, so 100% here is twice the CSS size to look like 100% on a Mac.
	pageBase = 2.0
	// The overview is made at the start and later only shown: making a web view waits on WebView2 in
	// a message loop, and doing that on a click raced with the clicks that followed.
	overviewAtStart = true
	stateFile       = "windows-ui.json"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	pShowWindow          = user32.NewProc("ShowWindow")
	pIsWindowVisible     = user32.NewProc("IsWindowVisible")
	pIsIconic            = user32.NewProc("IsIconic")
	pSetWindowPos        = user32.NewProc("SetWindowPos")
	pGetWindowRect       = user32.NewProc("GetWindowRect")
	pSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	pGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	pGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	pMonitorFromPoint    = user32.NewProc("MonitorFromPoint")
	pGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
	pGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	pSetWindowLongW      = user32.NewProc("SetWindowLongW")
	pGetCursorPos        = user32.NewProc("GetCursorPos")
	pGetAsyncKeyState    = user32.NewProc("GetAsyncKeyState")
	pSetWindowRgn        = user32.NewProc("SetWindowRgn")
	pCreateRectRgn       = gdi32.NewProc("CreateRectRgn")
)

const (
	wsPopup           = 0x80000000
	wsClipChildren    = 0x02000000
	wsExTopmost       = 0x00000008
	wsExToolWindow    = 0x00000080
	wsExNoActivate    = 0x08000000
	wsExNoRedirBitmap = 0x00200000

	gwlStyle  = -16
	swHide    = 0
	swShow    = 5
	swShowNA  = 8
	swRestore = 9

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	hwndTopmost     = ^uintptr(0) // (HWND)-1

	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmQueryEndSess  = 0x0011
	wmEndSession    = 0x0016
	wmGetMinMaxInfo = 0x0024
	wmDpiChanged    = 0x02E0
	sizeMinimized   = 1
	waInactive      = 0
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

func (r rect) area() area {
	return area{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top)}
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}

// --- the app --------------------------------------------------------------------------------------

func prepareDesktop() error {
	_, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	return err
}

// webView2Download is Microsoft's page for the WebView2 runtime (the Evergreen installer).
const webView2Download = "https://developer.microsoft.com/microsoft-edge/webview2/"

const webView2Needed = "k8s-buddy needs the Microsoft WebView2 runtime, which isn't installed on this computer.\n\n" +
	"Download it from:\n" + webView2Download + "\n\nOpen that page now?"

// needsWebView2 stands in for the app when the WebView2 runtime is missing: it says so, offers
// the download page and quits. The app is never opened in a browser instead: its page URLs carry
// the API token, which a browser would keep in its history.
type needsWebView2 struct{ *headless }

func withoutDesktop(o Options, why error) Driver {
	o.Log.Error("the Microsoft WebView2 runtime isn't installed: k8s-buddy can't show its windows and quits",
		"err", why, "download", webView2Download)
	return &needsWebView2{newHeadless(o)}
}

func (n *needsWebView2) Run() {
	const mbYesNo, mbIconWarning, mbSetForeground, idYes = 0x4, 0x30, 0x10000, 6
	text, _ := windows.UTF16PtrFromString(webView2Needed)
	title, _ := windows.UTF16PtrFromString("k8s-buddy")
	r, _ := windows.MessageBox(0, text, title, mbYesNo|mbIconWarning|mbSetForeground)
	if r == idYes {
		if err := OpenInBrowser(webView2Download); err != nil {
			n.o.Log.Warn("couldn't open the WebView2 download page", "err", err)
		}
	}
	n.Quit()
}

func (n *needsWebView2) ShowOverview(string) {}

func (d *wailsDriver) platformOptions(a *application.Options) {
	a.Icon = appIcon
	pages := filepath.Join(d.o.DataDir, "webview2")
	if base, err := os.UserCacheDir(); err == nil {
		pages = filepath.Join(base, "k8s-buddy", "webview2")
	}
	a.Windows = application.WindowsOptions{
		WndClass:                      "K8sBuddy",
		DisableQuitOnLastWindowClosed: true,
		WebviewUserDataPath:           pages,
		WndProcInterceptor:            d.onWindowMessage,
	}
}

func floatingOptions(name, title string, w, h int) application.WebviewWindowOptions {
	ex := wsExTopmost | wsExToolWindow | wsExNoRedirBitmap
	if name == charName {
		ex |= wsExNoActivate
	}
	return application.WebviewWindowOptions{Name: name, Title: title, Width: w, Height: h, Frameless: true,
		DisableResize: true, BackgroundType: application.BackgroundTypeTransparent, DefaultContextMenuDisabled: true,
		Windows: application.WindowsWindow{ExStyle: ex, DisableFramelessWindowDecorations: true}}
}

// onWindowMessage sees every message to one of the app's windows before Wails does; true means it is
// dealt with.
func (d *wailsDriver) onWindowMessage(hwnd uintptr, m uint32, wp, lp uintptr) (uintptr, bool) {
	switch m {
	case wmQueryEndSess:
		return 1, true
	case wmEndSession:
		if wp != 0 {
			d.o.Log.Info("quitting", "why", "Windows is signing out or shutting down")
			d.app.Quit()
		}
		return 0, true // not when the sign-out was called off
	case wmActivate:
		if d.panel.is(hwnd) && wp&0xFFFF == waInactive {
			// Hide it once the focus has moved. Hidden in the middle of that, Windows gives the focus
			// to the app behind, and the click on the buddy that took it is lost.
			later(d.panelLostFocus)
		}
	case wmSize:
		// Wails would hide a minimized window's web view, and only show it again in a window it
		// showed itself.
		if wp == sizeMinimized && (d.overview.is(hwnd) || d.panel.is(hwnd) || d.char.is(hwnd)) {
			return 0, true
		}
	case wmGetMinMaxInfo:
		if d.overview.is(hwnd) {
			// The page's smallest size, but never more than the screen the window is on.
			b := d.overview.bounds()
			wa, s := workArea(b.X+b.W/2, b.Y+b.H/2), d.overview.scale()*pageBase
			mm := (*minMaxInfo)(unsafe.Add(nil, lp))
			mm.MinTrackSize = point{int32(min(int(overMinW*s), wa.W)), int32(min(int(overMinH*s), wa.H))}
			return 0, true
		}
	case wmDpiChanged:
		if d.char.is(hwnd) { // it keeps its corner; the others take the size Windows suggests
			d.placeCharacter()
			return 0, true
		}
	}
	return 0, false
}

func (d *wailsDriver) started() { go d.watch() }

// overviewSlow is how long the overview may be shown with its page not loaded before it is
// loaded again.
const overviewSlow = 3 * time.Second

func (d *wailsDriver) overviewShown(open bool) {
	if !open {
		d.o.Log.Info("overview closed: k8s-buddy keeps running in the tray")
		return
	}
	d.o.Log.Info("overview shown")
	v, at := d.overview, d.overview.page.navAt
	time.AfterFunc(overviewSlow, func() {
		d.post(func() {
			if !v.page.loaded && v.page.navAt.Equal(at) {
				d.o.Log.Warn("the overview was shown but its page hasn't loaded: loading it again", "after", overviewSlow)
				v.loadPage()
			}
		})
	})
}

// SetAppSwitcher has nothing to switch on Windows: the overview window has a taskbar button
// while it is open, and the tray icon is always there (Settings → Buddy is a macOS choice).
func (d *wailsDriver) SetAppSwitcher(string) {}

func (d *wailsDriver) dressTray() {
	d.tray.SetIcon(appIcon)
	d.tray.OnClick(func() { d.post(func() { d.togglePanelFrom(true) }) })
}

// setTrayText: Windows has no text beside a tray icon, so the tooltip says it all.
func (d *wailsDriver) setTrayText(title, tooltip string) { d.tray.SetTooltip(trayTip(title, tooltip)) }

// --- the screen (in pixels) -----------------------------------------------------------------------

func canPlaceWindows() bool { return true }
func trayShown() bool       { return true }

// trayIcon is where the tray icon is: the pointer is on it, or on its menu.
func trayIcon() area {
	x, y, _ := pointer()
	return area{x, y, 1, 1}
}

func workArea(x, y int) area {
	const nearest = 2
	p := point{int32(x), int32(y)}
	var m uintptr
	if unsafe.Sizeof(m) == 8 { // a POINT goes by value: one register, or two words on 386
		m, _, _ = pMonitorFromPoint.Call(uintptr(*(*uint64)(unsafe.Pointer(&p))), nearest)
	} else {
		m, _, _ = pMonitorFromPoint.Call(uintptr(p.X), uintptr(p.Y), nearest)
	}
	mi := monitorInfo{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi.Work.area()
}

func pointer() (x, y int, held bool) {
	const swapButton, leftButton, rightButton = 23, 1, 2
	button := uintptr(leftButton) // by its physical button
	if r, _, _ := pGetSystemMetrics.Call(swapButton); r != 0 {
		button = rightButton
	}
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	k, _, _ := pGetAsyncKeyState.Call(button)
	return int(p.X), int(p.Y), k&0x8000 != 0
}

// --- one window -----------------------------------------------------------------------------------

type view struct {
	win     *application.WebviewWindow
	hwnd    uintptr
	made    uintptr // the web view the rules below are on; Wails makes a new one when WebView2 ends
	web     uintptr // its ICoreWebView2
	ctl     uintptr // its ICoreWebView2Controller
	allow   func(string) bool
	scripts []string
	zoom    float64
	page    pageState
}

// pageState follows one web view's page, so one that doesn't load (or whose WebView2 process
// fails) is loaded again, and the log says what happened.
type pageState struct {
	url    string    // what it shows
	loaded bool      // the last navigation finished
	navAt  time.Time // when the last navigation started
	pingAt time.Time // the page's last "I'm alive" message (pingScript)
	asleep bool      // the last ping said the page is hidden (Chromium slows its timers then)
	tries  int       // reloads since it last loaded
}

// winApp is the running app, for what WebView2 calls back.
var winApp *wailsDriver

func theApp(d *wailsDriver) { winApp = d }

// attach puts the navigation rules on the web view of a window Wails just made.
func attach(win *application.WebviewWindow, allow func(string) bool, _ func()) (*view, error) {
	v := &view{win: win, hwnd: uintptr(win.NativeWindow()), allow: allow, scripts: []string{pingScript}}
	if v.hwnd == 0 {
		return nil, errors.New("the window wasn't made")
	}
	return v, v.adopt()
}

// webViewOf finds the web view Wails made for win. Wails keeps it to itself; when a later version
// keeps it elsewhere this fails, and no page is shown without the rules.
func webViewOf(win *application.WebviewWindow) (made, web, ctl uintptr, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("its web view isn't where Wails keeps it")
		}
	}()
	c := reflect.ValueOf(win).Elem().FieldByName("impl").Elem().Elem().FieldByName("chromium")
	made = c.Pointer()
	web, ctl = c.Elem().FieldByName("webview").Pointer(), c.Elem().FieldByName("controller").Pointer()
	if web == 0 || ctl == 0 {
		err = errors.New("its web view isn't ready")
	}
	return made, web, ctl, err
}

// adopt puts the rules, the scripts and the zoom on the window's web view, which must not have shown
// any page of k8s-buddy's yet.
func (v *view) adopt() error {
	made, web, ctl, err := webViewOf(v.win)
	if err != nil {
		return err
	}
	if err := guardNavigation(web, v.allow); err != nil {
		return err
	}
	v.made, v.web, v.ctl = made, web, ctl
	current := func() bool { return v.made == made } // not replaced by a newer web view
	onEvent(web, slotAddNavigationCompleted, func(args uintptr) {
		var ok, status int32
		comCall(args, 3, uintptr(unsafe.Pointer(&ok)))     // get_IsSuccess
		comCall(args, 4, uintptr(unsafe.Pointer(&status))) // get_WebErrorStatus
		blank := sourceOf(web) == "about:blank"            // the empty page Wails starts (and starts again) with
		later(func() {
			if !current() {
				return
			}
			if v.visible() {
				v.setWebVisible(true) // Wails hides it after the first page, in a window it didn't show itself
			}
			if !blank {
				v.navigated(ok != 0, status)
			} else if v.page.url != "" {
				v.loadPage()
			}
		})
	})
	onEvent(web, slotAddProcessFailed, func(args uintptr) {
		var kind int32
		comCall(args, 3, uintptr(unsafe.Pointer(&kind))) // get_ProcessFailedKind
		winApp.o.Log.Warn("a WebView2 process failed", "window", v.win.Name(), "kind", processFailedKind(int(kind)))
		if kind == failedBrowser && current() {
			// Wails lets go of this web view now. Until adopt has the next one there is none to call.
			v.web, v.ctl = 0, 0
		}
		if kind <= failedFrameRender || kind == failedGPU {
			// Wails makes the web view again, or shows the empty page it started with. Then ours.
			time.AfterFunc(recoverAfter, func() { winApp.post(v.recover) })
		}
	})
	for _, js := range v.scripts {
		v.register(js)
	}
	if v.zoom != 0 {
		v.win.SetZoom(v.zoom)
	}
	allowBrowserKeys(web)
	return nil
}

// later runs f on the main thread, but never inside the WebView2 event that asks for it: WebView2
// delivers nothing else (not the page's next message, not the "web view created" a new window waits
// for) until the event returns.
func later(f func()) { go winApp.post(f) }

const (
	failedBrowser     = 0
	failedFrameRender = 3 // COREWEBVIEW2_PROCESS_FAILED_KIND: 0 browser, 1 render, 2 unresponsive, 3 frame
	failedGPU         = 6
	recoverAfter      = time.Second
)

func processFailedKind(k int) string {
	names := []string{"browser process exited", "render process exited", "render process unresponsive",
		"frame render process exited", "utility process exited", "sandbox helper process exited",
		"GPU process exited", "PPAPI plugin process exited", "PPAPI broker process exited", "unknown process exited"}
	if k >= 0 && k < len(names) {
		return names[k]
	}
	return fmt.Sprint(k)
}

// recover shows the page again after a WebView2 process failed.
func (v *view) recover() {
	if made, _, _, err := webViewOf(v.win); err != nil {
		v.page.loaded = false
		v.reloadLater("WebView2 isn't back yet")
		return
	} else if made != v.made {
		if err := v.adopt(); err != nil {
			winApp.o.Log.Error("a new web view can't be shown safely", "window", v.win.Name(), "err", err)
			return
		}
	}
	v.loadPage()
	if v.visible() {
		v.setWebVisible(true)
	}
}

func (v *view) addScript(js string) {
	v.scripts = append(v.scripts, js)
	v.register(js)
}

func (v *view) register(js string) {
	p, _ := windows.UTF16PtrFromString(js)
	comCall(v.web, slotAddScript, uintptr(unsafe.Pointer(p)), 0)
}

// load shows u. The first time it waits for the empty page Wails starts every web view with: Wails
// opens that one a moment after making the window, and it would replace a page loaded before it.
// adopt loads u once the empty page is there, now and after Wails has made the web view again.
func (v *view) load(u string) {
	first := v.page.url == ""
	v.page.url = u
	if first {
		v.expectPage()
	} else {
		v.loadPage()
	}
}

func (v *view) loading() bool { return !v.page.loaded }
func (v *view) reload()       { v.loadPage() }

func (v *view) eval(js string) {
	p, _ := windows.UTF16PtrFromString(js)
	comCall(v.web, slotExecuteScript, uintptr(unsafe.Pointer(p)), 0)
}

func (v *view) setZoom(z float64) {
	if v != nil {
		v.zoom = z
		v.win.SetZoom(z)
	}
}

func (v *view) setWebVisible(on bool) {
	var b uintptr
	if on {
		b = 1
	}
	comCall(v.ctl, slotPutIsVisible, b)
}

func (v *view) is(hwnd uintptr) bool { return v != nil && v.hwnd == hwnd }

func (v *view) scale() float64 {
	r, _, _ := pGetDpiForWindow.Call(v.hwnd)
	if r == 0 {
		return 1
	}
	return float64(r) / 96
}

func (v *view) visible() bool {
	if v == nil {
		return false
	}
	r, _, _ := pIsWindowVisible.Call(v.hwnd)
	return r != 0
}

func (v *view) minimized() bool {
	r, _, _ := pIsIconic.Call(v.hwnd)
	return r != 0
}

func (v *view) focused() bool {
	r, _, _ := pGetForegroundWindow.Call()
	return r == v.hwnd
}

// hide leaves the panel's and the overview's web views as they are: turning a web view's visibility
// off and on again while clicks come in quickly can leave it blank.
func (v *view) hide() {
	pShowWindow.Call(v.hwnd, swHide)
	if v.win.Name() == charName {
		v.setWebVisible(false) // nothing to animate while hidden
	}
}

// show shows the window without taking the focus from the app in use.
func (v *view) show() {
	pShowWindow.Call(v.hwnd, swShowNA)
	pSetWindowPos.Call(v.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	v.setWebVisible(true)
}

// present shows the window in front, with the focus.
func (v *view) present() {
	how := uintptr(swShow)
	if v.minimized() {
		how = swRestore
	}
	pShowWindow.Call(v.hwnd, how)
	pSetForegroundWindow.Call(v.hwnd)
	// Every time, also when it is already open: a web view whose window wasn't shown yet paints
	// nothing until it is told otherwise.
	v.setWebVisible(true)
	comCall(v.ctl, slotMoveFocus, 0)
}

// makeFloating takes the window's frame away for good (Wails keeps one and paints over it).
func (v *view) makeFloating() {
	style, index := uint32(wsPopup|wsClipChildren), gwlStyle
	pSetWindowLongW.Call(v.hwnd, uintptr(index), uintptr(style))
	pSetWindowPos.Call(v.hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}

func (v *view) bounds() area {
	var r rect
	pGetWindowRect.Call(v.hwnd, uintptr(unsafe.Pointer(&r)))
	return r.area()
}

func (v *view) setBounds(a area) {
	pSetWindowPos.Call(v.hwnd, 0, uintptr(a.X), uintptr(a.Y), uintptr(a.W), uintptr(a.H), swpNoZOrder|swpNoActivate)
}

func (v *view) move(x, y int) {
	pSetWindowPos.Call(v.hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoZOrder|swpNoActivate)
}

func (v *view) setMinSize(int, int)           {} // see wmGetMinMaxInfo
func (v *view) oldPlace() (x, y int, ok bool) { return 0, 0, false }
func (v *view) rememberPlace() bool           { return false }
func (v *view) keepPlace()                    {}

// setInput cuts the window to a, so clicks elsewhere go to what is underneath; or not at all while
// the speech bubble (whole) shows, which the cut would hide.
func (v *view) setInput(a area, whole bool) {
	var rgn uintptr
	if !whole {
		rgn, _, _ = pCreateRectRgn.Call(uintptr(a.X), uintptr(a.Y), uintptr(a.right()), uintptr(a.bottom()))
	}
	pSetWindowRgn.Call(v.hwnd, rgn, 1) // the window owns the region from here on
}

// --- pages that come back -------------------------------------------------------------------------

// pingScript has every page say it is alive every few seconds, through the same channel the
// buddy's clicks and drags take. A page that is shown and has stopped saying so is loaded again
// (watchPages): a page can stop answering without WebView2 reporting a failed process.
const pingScript = `if (window.top === window) {
  // The WebView2 binding ends the app when a page posts anything but a string: send strings only.
  try {
    const wv = window.chrome.webview, send = wv.postMessage.bind(wv);
    wv.postMessage = (m) => send(String(m));
  } catch (e) {}
  const ping = () => { try { window.chrome.webview.postMessage('ping:' + document.visibilityState); } catch (e) {} };
  setInterval(ping, 5000);
  document.addEventListener('visibilitychange', ping);
}`

// pageMessage takes a page's pings; false for anything else.
func (d *wailsDriver) pageMessage(window, m string) bool {
	state, ok := strings.CutPrefix(m, "ping:")
	if !ok {
		return false
	}
	for _, v := range []*view{d.char, d.panel, d.overview} {
		if v == nil || v.win.Name() != window {
			continue
		}
		if v.page.pingAt.IsZero() || time.Since(v.page.pingAt) > pingLost {
			// A hidden page's timers are slowed to about once a minute: that it still answers
			// is only worth the log when it is shown (the log file would grow by the minute).
			if state == "visible" || !v.page.asleep {
				d.o.Log.Info("page answers", "page", window, "state", state)
			}
		}
		v.page.pingAt, v.page.asleep = time.Now(), state != "visible"
	}
	return true
}

// watchGap is how long between two page checks (normally 5 s apart) means the checks were held up.
const watchGap = 15 * time.Second

// threadStuck is how long the window thread may take to run posted work before the log gets a
// dump of every goroutine (the window thread's stack says where it is stuck).
const threadStuck = 15 * time.Second

// watch runs on its own goroutine: every few seconds it asks the window thread to check the pages
// (watchPages), and logs once per episode when the window thread doesn't get to it.
func (d *wailsDriver) watch() {
	var answeredAt atomic.Int64
	answeredAt.Store(time.Now().UnixNano())
	var watchedAt, since time.Time // main thread only
	stuck := false
	for range time.Tick(5 * time.Second) {
		d.post(func() {
			now := time.Now()
			answeredAt.Store(now.UnixNano())
			if !watchedAt.IsZero() && now.Sub(watchedAt) > watchGap {
				// The computer slept, or this thread was stuck: no ping could come in meanwhile.
				d.o.Log.Info("the page watch was paused: giving pages time to answer", "for", now.Sub(watchedAt).Round(time.Second))
				since = now
			}
			watchedAt = now
			d.watchPages(now, since)
		})
		late := time.Since(time.Unix(0, answeredAt.Load()))
		switch {
		case late > threadStuck && !stuck:
			stuck = true
			buf := make([]byte, 1<<20)
			buf = buf[:runtime.Stack(buf, true)]
			d.o.Log.Error("the window thread is stuck: windows won't update", "for", late.Round(time.Second), "goroutines", string(buf))
		case late <= threadStuck && stuck:
			stuck = false
			d.o.Log.Info("the window thread answers again")
		}
	}
}

// watchPages loads a shown window's page again when it has stopped pinging, and any window's when
// Wails has replaced its web view (main thread).
func (d *wailsDriver) watchPages(now, since time.Time) {
	for _, v := range []*view{d.char, d.panel, d.overview} {
		if v == nil {
			continue
		}
		if made, _, _, err := webViewOf(v.win); err == nil && made != v.made {
			v.recover()
			continue
		}
		// Only a page that is shown and said so: Chromium slows a hidden page's timers (a covered
		// or minimized window) to as little as once a minute.
		if !v.visible() || v.minimized() || !v.page.loaded || v.page.asleep {
			continue
		}
		if pageQuiet(now, v.page.pingAt, v.page.navAt, since) {
			d.o.Log.Warn("a shown window's page stopped answering: loading it again", "window", v.win.Name(),
				"lastPing", time.Since(v.page.pingAt).Round(time.Second))
			v.loadPage()
		}
	}
}

// navigated notes how a load of k8s-buddy's page ended.
func (v *view) navigated(ok bool, status int32) {
	// webErrorOperationCanceled is COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED.
	const webErrorOperationCanceled = 14
	log := winApp.o.Log
	switch {
	case ok:
		if !v.page.loaded {
			log.Info("page loaded", "window", v.win.Name(), "took", time.Since(v.page.navAt).Round(time.Millisecond))
		}
		v.page.loaded, v.page.tries = true, 0
	case status == webErrorOperationCanceled:
		// Stopped on purpose (a link out of the app, or a newer navigation): nothing to fix.
	default:
		log.Warn("a window's page didn't load", "window", v.win.Name(), "webErrorStatus", status)
		v.reloadLater("it didn't load")
	}
}

// pageLoadWait is how long a page may take to load before it is loaded again.
const pageLoadWait = 20 * time.Second

// loadPage (re)loads the page and checks that it finishes loading.
func (v *view) loadPage() {
	v.expectPage()
	p, err := windows.UTF16PtrFromString(v.page.url)
	if err == nil {
		if hr := comCall(v.web, slotNavigate, uintptr(unsafe.Pointer(p))); int32(hr) < 0 {
			winApp.o.Log.Warn("a window's page couldn't be loaded", "window", v.win.Name(), "result", fmt.Sprintf("%#x", uint32(hr)))
		}
	}
}

// expectPage starts waiting for the page: when it hasn't loaded in time, it is loaded again.
func (v *view) expectPage() {
	at := time.Now()
	v.page.loaded, v.page.navAt = false, at
	time.AfterFunc(pageLoadWait, func() {
		winApp.post(func() {
			if !v.page.loaded && v.page.navAt.Equal(at) {
				v.reloadLater(fmt.Sprintf("it hadn't loaded after %s", pageLoadWait))
			}
		})
	})
}

var reloadDelays = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute}

// reloadLater loads the page again after a growing pause, a few times at most.
func (v *view) reloadLater(why string) {
	log := winApp.o.Log
	if v.page.tries >= len(reloadDelays) {
		log.Error("a window's page won't load: giving up", "window", v.win.Name(), "why", why)
		return
	}
	wait := reloadDelays[v.page.tries]
	v.page.tries++
	log.Info("loading a window's page again", "window", v.win.Name(), "why", why, "in", wait, "try", v.page.tries)
	at := v.page.navAt
	time.AfterFunc(wait, func() {
		winApp.post(func() {
			// Not when the page has loaded since, or another load is under way: reloading a page
			// that works throws away what is open in it.
			if !v.page.loaded && v.page.navAt.Equal(at) {
				v.recover()
			}
		})
	})
}
