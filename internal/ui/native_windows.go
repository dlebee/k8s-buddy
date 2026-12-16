//go:build windows

// Native Windows shell: the same three windows as on macOS, each a WebView2 view of a page the
// Go process serves. The overview window (an ordinary window with a taskbar button, never on top
// of other apps), the alert panel that opens from the tray icon or the buddy, and the floating
// buddy itself (transparent, always on top, no taskbar button). All Win32 calls run on the
// process's main thread; other goroutines hand work to it with post().

package ui

import (
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const nativeAvailable = true

// Win32 windows belong to the thread that made them: keep main on one OS thread.
func init() { runtime.LockOSThread() }

//go:embed appicon_windows.ico
var appIcon []byte

// Must match the layout in web/character.html (CSS pixels, before the buddy's size and the
// screen's scale). Only the character and its click area shrink with the buddy's size: the window
// keeps the speech bubble's room on the left and its full height, as on macOS.
const (
	charW, charH   = 280, 200
	hitW, hitH     = 120, 140
	panelW, panelH = 400, 580
	overW, overH   = 1280, 780
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pRegisterClassExW              = user32.NewProc("RegisterClassExW")
	pCreateWindowExW               = user32.NewProc("CreateWindowExW")
	pDefWindowProcW                = user32.NewProc("DefWindowProcW")
	pGetMessageW                   = user32.NewProc("GetMessageW")
	pTranslateMessage              = user32.NewProc("TranslateMessage")
	pDispatchMessageW              = user32.NewProc("DispatchMessageW")
	pPostMessageW                  = user32.NewProc("PostMessageW")
	pSendMessageW                  = user32.NewProc("SendMessageW")
	pPostQuitMessage               = user32.NewProc("PostQuitMessage")
	pShowWindow                    = user32.NewProc("ShowWindow")
	pIsWindowVisible               = user32.NewProc("IsWindowVisible")
	pIsIconic                      = user32.NewProc("IsIconic")
	pSetWindowPos                  = user32.NewProc("SetWindowPos")
	pGetWindowRect                 = user32.NewProc("GetWindowRect")
	pGetClientRect                 = user32.NewProc("GetClientRect")
	pSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	pLoadCursorW                   = user32.NewProc("LoadCursorW")
	pCreateIconFromResourceEx      = user32.NewProc("CreateIconFromResourceEx")
	pGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	pMonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	pMonitorFromPoint              = user32.NewProc("MonitorFromPoint")
	pGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	pGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	pSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	pGetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	pCreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	pAppendMenuW                   = user32.NewProc("AppendMenuW")
	pTrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	pDestroyMenu                   = user32.NewProc("DestroyMenu")
	pGetCursorPos                  = user32.NewProc("GetCursorPos")
	pSetTimer                      = user32.NewProc("SetTimer")
	pKillTimer                     = user32.NewProc("KillTimer")
	pGetAsyncKeyState              = user32.NewProc("GetAsyncKeyState")
	pSetWindowRgn                  = user32.NewProc("SetWindowRgn")
	pRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	pGetDoubleClickTime            = user32.NewProc("GetDoubleClickTime")
	pCreateRectRgn                 = gdi32.NewProc("CreateRectRgn")
	pCreateSolidBrush              = gdi32.NewProc("CreateSolidBrush")
	pShellNotifyIconW              = shell32.NewProc("Shell_NotifyIconW")
	pShellNotifyIconGetRect        = shell32.NewProc("Shell_NotifyIconGetRect")
	pGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsPopup            = 0x80000000
	wsClipChildren     = 0x02000000
	wsExTopmost        = 0x00000008
	wsExToolWindow     = 0x00000080
	wsExAppWindow      = 0x00040000
	wsExNoActivate     = 0x08000000
	wsExNoRedirBitmap  = 0x00200000

	gwlExStyle = -20
	swHide     = 0
	swShow     = 5
	swShowNA   = 8
	swRestore  = 9

	swpNoSize         = 0x0001
	swpNoMove         = 0x0002
	swpNoZOrder       = 0x0004
	swpNoActivate     = 0x0010
	swpFrameChanged   = 0x0020
	swpShowWindow     = 0x0040
	hwndTopmost       = ^uintptr(0) // (HWND)-1
	monitorNearest    = 2
	idcArrow          = 32512
	smCxIcon, smCxSm  = 11, 49
	dpiAwarenessPMv2  = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (HANDLE)-4
	mfString          = 0x0000
	mfSeparator       = 0x0800
	tpmRightButton    = 0x0002
	tpmReturnCmd      = 0x0100
	tpmBottomAlign    = 0x0020
	nimAdd            = 0
	nimModify         = 1
	nimDelete         = 2
	nimSetVersion     = 4
	nifMessage        = 0x1
	nifIcon           = 0x2
	nifTip            = 0x4
	nifShowTip        = 0x80
	notifyIconVersion = 4

	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmActivate       = 0x0006
	wmClose          = 0x0010
	wmGetMinMaxInfo  = 0x0024
	sizeMinimized    = 1
	wmQueryEndSess   = 0x0011
	wmEndSession     = 0x0016
	wmLButtonUp      = 0x0202
	wmRButtonUp      = 0x0205
	wmContextMenu    = 0x007B
	wmTimer          = 0x0113
	wmDpiChanged     = 0x02E0
	wmUser           = 0x0400
	wmApp            = 0x8000
	wmAppRun         = wmApp + 1 // run queued work on the main thread
	wmAppTray        = wmApp + 2 // tray icon events
	ninSelect        = wmUser + 0
	ninKeySelect     = wmUser + 1
	waInactive       = 0
	menuAlerts       = 1
	menuOpen         = 2
	menuToggleBuddy  = 3
	menuSettings     = 4
	menuQuit         = 5
	overviewBGColour = 0x00140E0B // rgb(11,14,20), the page's own background, while it loads
	overMinW         = 720        // the overview's smallest size (CSS pixels), as on macOS
	overMinH         = 420
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

func (r rect) w() int32 { return r.Right - r.Left }
func (r rect) h() int32 { return r.Bottom - r.Top }

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	private uint32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        windows.GUID
	BalloonIcon     uintptr
}

type minMaxInfo struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}

type notifyIconIdentifier struct {
	Size     uint32
	Wnd      uintptr
	ID       uint32
	GUIDItem windows.GUID
}

// view is one window with its web view.
type view struct {
	hwnd uintptr
	web  *edge.Chromium
	nav  *navGuard
	page *pageState
}

// pageState follows one web view's page, so one that doesn't load (or whose WebView2 process
// fails) is loaded again, and the log says what happened.
type pageState struct {
	name     string    // the page's path, for the log
	url      string    // what it shows
	loaded   bool      // the last navigation finished
	navAt    time.Time // when the last navigation started
	pingAt   time.Time // the page's last "I'm alive" message (pingScript)
	asleep   bool      // the last ping said the page is hidden (Chromium slows its timers then)
	tries    int       // reloads since it last loaded
	rebuilds int       // times the web view was made again after its browser process ended
}

type winDriver struct {
	o       Options
	inst    uintptr
	dataDir string

	mu     sync.Mutex
	queue  []func()
	ready  bool
	msgWnd uintptr

	// Main-thread state.
	overview, panel, char view
	overviewOpen          bool
	charVisible           bool
	charScale             float64
	zoom                  float64 // the overview's and the panel's page zoom: Display size × winBase
	panelAutoHiddenAt     time.Time
	dragging              bool
	dragOffset            point // the cursor's place in the buddy's window while it's dragged
	panelFromTray         bool
	bubbleOn              bool
	makingOverview        bool      // its web view is being made (WebView2 handles messages meanwhile)
	clickAt               time.Time // when the last buddy click or double-click came in
	overviewShownAt       time.Time // when showOverview last showed the overview (for the log)
	watchedAt             time.Time // when watchPages last ran
	watchingSince         time.Time // when watchPages ran again after a pause (sleep, stuck thread)
	iconBig, iconSmall    uintptr
	tray                  notifyIconData
	taskbarCreated        uint32
	quitOnce              sync.Once
	state                 winState
}

// winState is where the windows were, kept across launches.
type winState struct {
	CharRight  int32 `json:"charRight,omitempty"` // the buddy's bottom-right corner on screen
	CharBottom int32 `json:"charBottom,omitempty"`
	OverviewW  int32 `json:"overviewW,omitempty"`
	OverviewH  int32 `json:"overviewH,omitempty"`
}

var active *winDriver

func newNative(o Options) Driver {
	ver, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil {
		o.Log.Error("the Microsoft WebView2 runtime isn't installed: k8s-buddy can't show its windows and quits",
			"err", err, "download", webView2Download)
		return &needsWebView2{newHeadless(o)}
	}
	o.Log.Info("WebView2 runtime", "version", ver)
	dir := o.DataDir
	if dir == "" {
		if d, err := os.UserConfigDir(); err == nil {
			dir = filepath.Join(d, "k8s-buddy")
		}
	}
	scale := o.CharacterScale
	if scale <= 0 || scale > 1 {
		scale = 1
	}
	active = &winDriver{o: o, dataDir: dir, charScale: scale, zoom: winBase}
	return active
}

// webView2Download is Microsoft's page for the WebView2 runtime (the Evergreen installer).
const webView2Download = "https://developer.microsoft.com/microsoft-edge/webview2/"

const webView2Needed = "k8s-buddy needs the Microsoft WebView2 runtime, which isn't installed on this computer.\n\n" +
	"Download it from:\n" + webView2Download + "\n\nOpen that page now?"

// needsWebView2 stands in for the app when the WebView2 runtime is missing: it says so, offers
// the download page and quits. The app is never opened in a browser instead: its page URLs carry
// the API token, which a browser would keep in its history.
type needsWebView2 struct{ *headless }

func (n *needsWebView2) Run() {
	const mbYesNo, mbIconWarning, mbSetForeground, idYes = 0x4, 0x30, 0x10000, 6
	r, _, _ := user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wstr(webView2Needed))),
		uintptr(unsafe.Pointer(wstr("k8s-buddy"))), mbYesNo|mbIconWarning|mbSetForeground)
	if r == idYes {
		if err := OpenInBrowser(webView2Download); err != nil {
			n.o.Log.Warn("couldn't open the WebView2 download page", "err", err)
		}
	}
	n.Quit()
}

func (n *needsWebView2) ShowOverview(string) {}

func wstr(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// post runs f on the main thread: right away if this is the main thread's message loop already
// running it, otherwise through a message to the hidden window.
func (d *winDriver) post(f func()) {
	d.mu.Lock()
	d.queue = append(d.queue, f)
	ready, w := d.ready, d.msgWnd
	d.mu.Unlock()
	if ready {
		pPostMessageW.Call(w, wmAppRun, 0, 0)
	}
}

func (d *winDriver) drain() {
	d.mu.Lock()
	q := d.queue
	d.queue = nil
	d.mu.Unlock()
	for _, f := range q {
		f()
	}
}

func (d *winDriver) Run() {
	pSetProcessDpiAwarenessContext.Call(dpiAwarenessPMv2)
	d.inst, _, _ = pGetModuleHandleW.Call(0)
	d.loadState()
	d.iconBig = iconFromICO(appIcon, getSystemMetric(smCxIcon))
	d.iconSmall = iconFromICO(appIcon, getSystemMetric(smCxSm))
	r, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(wstr("TaskbarCreated"))))
	d.taskbarCreated = uint32(r)

	proc := windows.NewCallback(wndProc)
	cursor, _, _ := pLoadCursorW.Call(0, idcArrow)
	brush, _, _ := pCreateSolidBrush.Call(overviewBGColour)
	register := func(name string, bg uintptr) {
		wc := wndClassEx{WndProc: proc, Instance: d.inst, Icon: d.iconBig, IconSm: d.iconSmall, Cursor: cursor, Background: bg, ClassName: wstr(name)}
		wc.Size = uint32(unsafe.Sizeof(wc))
		pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	}
	register("K8sBuddyMsg", 0)
	register("K8sBuddyOverview", brush)
	register("K8sBuddyPopup", 0)

	d.msgWnd = createWindow(0, "K8sBuddyMsg", "k8s-buddy", 0, 0, 0, 0, 0, d.inst)
	d.addTray()
	d.createCharacter()
	d.createPanel()
	d.createOverview()
	if d.o.ShowCharacter {
		d.setCharacterVisible(true, false)
	}

	d.mu.Lock()
	d.ready = true
	d.mu.Unlock()
	d.drain()
	go d.watch()

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	d.removeTray()
	d.saveState()
}

func createWindow(exStyle uint32, class, title string, style uint32, x, y, w, h int32, inst uintptr) uintptr {
	hwnd, _, _ := pCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(wstr(class))), uintptr(unsafe.Pointer(wstr(title))),
		uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, inst, 0)
	return hwnd
}

func getSystemMetric(i int) int {
	r, _, _ := pGetSystemMetrics.Call(uintptr(i))
	return int(r)
}

// iconFromICO makes an icon of about size pixels from an .ico file's images (PNG or bitmap).
func iconFromICO(ico []byte, size int) uintptr {
	if len(ico) < 6 {
		return 0
	}
	n := int(binary.LittleEndian.Uint16(ico[4:]))
	best, bestW := -1, 0
	for i := 0; i < n && 6+16*(i+1) <= len(ico); i++ {
		w := int(ico[6+16*i])
		if w == 0 {
			w = 256
		}
		// The smallest image at least as big as wanted, else the biggest.
		if best < 0 || (w >= size && (bestW < size || w < bestW)) || (bestW < size && w > bestW) {
			best, bestW = i, w
		}
	}
	if best < 0 {
		return 0
	}
	e := ico[6+16*best:]
	sz, off := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
	if int(off)+int(sz) > len(ico) {
		return 0
	}
	img := ico[off : off+sz]
	h, _, _ := pCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&img[0])), uintptr(sz), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func dpiScale(hwnd uintptr) float64 {
	if hwnd == 0 {
		return 1
	}
	r, _, _ := pGetDpiForWindow.Call(hwnd)
	if r == 0 {
		return 1
	}
	return float64(r) / 96
}

func windowRect(hwnd uintptr) rect {
	var r rect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func workAreaAt(p point) rect {
	m, _, _ := pMonitorFromPoint.Call(uintptr(*(*uint64)(unsafe.Pointer(&p))), monitorNearest)
	mi := monitorInfo{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi.Work
}

func workAreaOf(hwnd uintptr) rect {
	m, _, _ := pMonitorFromWindow.Call(hwnd, monitorNearest)
	mi := monitorInfo{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi.Work
}

func setPos(hwnd uintptr, x, y, w, h int32, flags uintptr) {
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags|swpNoZOrder|swpNoActivate)
}

func visible(hwnd uintptr) bool {
	r, _, _ := pIsWindowVisible.Call(hwnd)
	return hwnd != 0 && r != 0
}

func clamp(v, lo, hi int32) int32 {
	if hi < lo {
		return lo
	}
	return max(lo, min(v, hi))
}

// --- web views ---------------------------------------------------------------------------------

// navGuard keeps a web view on the app's own local server, as on macOS: the views have no
// address bar, so a page from anywhere else (a link that slipped into cluster data, a
// port-forwarded app) would look like part of k8s-buddy. Links meant for the browser go through
// the API. New windows (target=_blank) are refused too.
type navGuard struct{ host string }

func (g *navGuard) allowed(u string) bool {
	if u == "about:blank" {
		return true
	}
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "http" && p.Host == g.host
}

// makeView embeds a WebView2 in hwnd, showing u, and puts it in slot. transparent lets the desktop
// show through where the page draws nothing (the buddy). script runs before each page's own
// scripts.
func (d *winDriver) makeView(slot *view, hwnd uintptr, u string, transparent bool, script string, onMessage func(string)) {
	home, _ := url.Parse(d.o.OverviewURL)
	g := &navGuard{host: home.Host}
	ps := &pageState{name: "page", url: u}
	if p, err := url.Parse(u); err == nil {
		ps.name = p.Path
	}
	if slot.page != nil {
		ps.rebuilds = slot.page.rebuilds
	}
	c := edge.NewChromium()
	c.DataPath = d.webviewDataDir()
	c.Debug = d.o.Inspectable
	c.SetErrorCallback(func(err error) { d.o.Log.Error("WebView2 failed", "page", ps.name, "err", err) })
	c.MessageCallback = func(m string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		if m == "painted" {
			// The page's first frame after it became visible.
			if slot.hwnd == d.overview.hwnd && !d.overviewShownAt.IsZero() && time.Since(d.overviewShownAt) < 10*time.Second {
				args := []any{"sinceShown", time.Since(d.overviewShownAt).Round(time.Millisecond)}
				// Only when a buddy click opened it: without one, clickAt is zero and the time
				// since it overflows.
				if since := time.Since(d.clickAt); since < 15*time.Second {
					args = append(args, "sinceClick", since.Round(time.Millisecond))
				}
				d.o.Log.Info("overview painted", args...)
			}
			return
		}
		if state, ok := strings.CutPrefix(m, "ping:"); ok {
			if state == "visible" && ps.asleep && slot.hwnd == d.overview.hwnd && !d.overviewShownAt.IsZero() {
				d.o.Log.Info("overview page visible", "sinceShown", time.Since(d.overviewShownAt).Round(time.Millisecond))
			}
			if ps.pingAt.IsZero() || time.Since(ps.pingAt) > pingLost {
				// A hidden page's timers are slowed to about once a minute: that it still answers
				// is only worth the log when it is shown (the log file would grow by the minute).
				lvl := slog.LevelInfo
				if ps.asleep && state != "visible" {
					lvl = slog.LevelDebug
				}
				d.o.Log.Log(context.Background(), lvl, "page answers", "page", ps.name, "state", state)
			}
			ps.pingAt, ps.asleep = time.Now(), state != "visible"
			return
		}
		if onMessage != nil {
			// Never act inside a WebView2 event: WebView2 delivers nothing else (not this page's
			// next message, not the "web view created" a new window waits for) until the event
			// returns. A double-click that made the overview here never got its web view, and the
			// buddy stopped answering. Run it from the message loop instead.
			d.post(func() { onMessage(m) })
		}
	}
	start := time.Now()
	c.Embed(hwnd)
	d.o.Log.Info("web view ready", "page", ps.name, "took", time.Since(start).Round(time.Millisecond))
	if ctl3 := c.GetController().GetICoreWebView2Controller3(); ctl3 != nil {
		setRasterScale(ctl3, dpiScale(hwnd))
	}
	if transparent {
		c.SetBackgroundColour(0, 0, 0, 0)
	} else {
		c.SetBackgroundColour(11, 14, 20, 255)
	}
	if s, err := c.GetSettings(); err == nil {
		_ = s.PutAreDevToolsEnabled(d.o.Inspectable)
		_ = s.PutIsStatusBarEnabled(false)
		_ = s.PutIsZoomControlEnabled(false) // Ctrl+wheel belongs to the pages (the cluster map zooms)
		_ = s.PutAreDefaultContextMenusEnabled(!transparent || d.o.Inspectable)
	}
	if wv, err := c.GetController().GetCoreWebView2(); err == nil {
		guardNavigation(uintptr(unsafe.Pointer(wv)), func(u string) bool {
			if g.allowed(u) {
				return true
			}
			d.o.Log.Warn("a page tried to leave the app: stopped", "url", logURL(u))
			return false
		})
	}
	current := func() bool { return slot.web == c } // not replaced by a newer web view
	c.NavigationCompletedCallback = func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs) {
		var ok, status int32
		a := uintptr(unsafe.Pointer(args))
		comCall(a, 3, uintptr(unsafe.Pointer(&ok)))     // get_IsSuccess
		comCall(a, 4, uintptr(unsafe.Pointer(&status))) // get_WebErrorStatus
		switch {
		case ok != 0:
			if !ps.loaded {
				d.o.Log.Info("page loaded", "page", ps.name, "took", time.Since(ps.navAt).Round(time.Millisecond))
			}
			ps.loaded, ps.tries = true, 0
			if !floatArgs && (hwnd == d.panel.hwnd || hwnd == d.overview.hwnd) {
				d.post(func() { // the page's CSS zoom (zoomWeb) went with the page it replaced
					if current() {
						zoomWeb(c, d.zoom)
					}
				})
			}
		case status == webErrorOperationCanceled:
			// Stopped on purpose (a link out of the app, or a newer navigation): nothing to fix.
		default:
			d.o.Log.Warn("a window's page didn't load", "page", ps.name, "webErrorStatus", status)
			d.post(func() {
				if current() {
					d.reloadLater(slot, c, "it didn't load")
				}
			})
		}
	}
	c.ProcessFailedCallback = func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) {
		kind, _ := args.GetProcessFailedKind()
		d.o.Log.Warn("a WebView2 process failed", "page", ps.name, "kind", processFailedKind(kind))
		switch kind {
		case edge.COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED:
			// This web view is gone for good: make a new one in the same window.
			d.post(func() {
				if !current() {
					return
				}
				if ps.rebuilds >= 3 {
					d.o.Log.Error("WebView2 keeps failing: not making the web view again", "page", ps.name)
					return
				}
				ps.rebuilds++
				shown := visible(hwnd)
				if ctl := c.GetController(); ctl != nil {
					comCall(uintptr(unsafe.Pointer(ctl)), 24) // ICoreWebView2Controller::Close; it may be gone already
				}
				d.makeView(slot, hwnd, ps.url, transparent, script, onMessage)
				if shown {
					d.showView(*slot)
				}
			})
		case edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED,
			edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_UNRESPONSIVE,
			edge.COREWEBVIEW2_PROCESS_FAILED_KIND_FRAME_RENDER_PROCESS_EXITED,
			edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED:
			// The page (or what draws it) is gone: load it again.
			d.post(func() {
				if current() {
					d.loadPage(slot, c)
				}
			})
		}
	}
	c.Init(pingScript)
	// Pages here are zoomed by the web view (Display size), so they don't zoom themselves with CSS.
	c.Init("window.buddyNative = true;")
	if hwnd == d.panel.hwnd || hwnd == d.overview.hwnd {
		zoomWeb(c, d.zoom) // the buddy keeps its own size (Settings → Alerts & buddy)
	}
	if script != "" {
		c.Init(script)
	}
	resizeWeb(c, hwnd)
	*slot = view{hwnd: hwnd, web: c, nav: g, page: ps}
	d.loadPage(slot, c)
}

// pingScript has every page say it is alive every few seconds, through the same channel the
// buddy's clicks and drags take. A page that is shown and has stopped saying so is loaded again
// (watchPages): a page can stop answering without WebView2 reporting a failed process.
const pingScript = `if (window.top === window) {
  // WebView2's binding ends the app when a page posts anything but a string: send strings only.
  try {
    const wv = window.chrome.webview, send = wv.postMessage.bind(wv);
    wv.postMessage = (m) => send(String(m));
  } catch (e) {}
  const ping = () => { try { window.chrome.webview.postMessage('ping:' + document.visibilityState); } catch (e) {} };
  setInterval(ping, 5000);
  document.addEventListener('visibilitychange', () => {
    ping();
    // Two frames after it shows: the first frame drawn with the page in it.
    if (document.visibilityState === 'visible') requestAnimationFrame(() => requestAnimationFrame(() => {
      try { window.chrome.webview.postMessage('painted'); } catch (e) {}
    }));
  });
}`

// watchGap is how long between two page checks (normally 5 s apart) means the checks were held up.
const watchGap = 15 * time.Second

// threadStuck is how long the window thread may take to run posted work before the log gets a
// dump of every goroutine (the window thread's stack says where it is stuck).
const threadStuck = 15 * time.Second

// watch runs on its own goroutine: every few seconds it asks the window thread to check the pages
// (watchPages), and logs once per episode when the window thread doesn't get to it.
func (d *winDriver) watch() {
	var answeredAt atomic.Int64
	answeredAt.Store(time.Now().UnixNano())
	stuck := false
	for range time.Tick(5 * time.Second) {
		d.post(func() {
			answeredAt.Store(time.Now().UnixNano())
			d.watchPages()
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

// watchPages loads a shown window's page again when it has stopped pinging (main thread).
func (d *winDriver) watchPages() {
	now := time.Now()
	if !d.watchedAt.IsZero() && now.Sub(d.watchedAt) > watchGap {
		// The computer slept, or this thread was stuck: no ping could come in meanwhile.
		d.o.Log.Info("the page watch was paused: giving pages time to answer", "for", now.Sub(d.watchedAt).Round(time.Second))
		d.watchingSince = now
	}
	d.watchedAt = now
	for _, slot := range []*view{&d.char, &d.panel, &d.overview} {
		ps, c := slot.page, slot.web
		// Only a page that is shown and said so: Chromium slows a hidden page's timers (a covered
		// or minimized window) to as little as once a minute.
		iconic, _, _ := pIsIconic.Call(slot.hwnd)
		if ps == nil || c == nil || !visible(slot.hwnd) || iconic != 0 || !ps.loaded || ps.asleep {
			continue
		}
		if pageQuiet(now, ps.pingAt, ps.navAt, d.watchingSince) {
			d.o.Log.Warn("a shown window's page stopped answering: loading it again", "page", ps.name,
				"lastPing", time.Since(ps.pingAt).Round(time.Second))
			d.loadPage(slot, c)
		}
	}
}

// webErrorOperationCanceled is COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED (14 in
// WebView2.h; 16 is UNEXPECTED_ERROR).
const webErrorOperationCanceled = 14

// pageLoadWait is how long a page may take to load before it is loaded again.
const pageLoadWait = 20 * time.Second

// loadPage (re)loads slot's page in web view c and checks that it finishes loading.
func (d *winDriver) loadPage(slot *view, c *edge.Chromium) {
	ps := slot.page
	at := time.Now()
	ps.loaded, ps.navAt = false, at
	if err := navigateWeb(c, ps.url); err != nil {
		d.o.Log.Warn("a window's page couldn't be loaded", "page", ps.name, "err", err)
	}
	time.AfterFunc(pageLoadWait, func() {
		d.post(func() {
			if slot.web == c && !ps.loaded && ps.navAt.Equal(at) {
				d.reloadLater(slot, c, fmt.Sprintf("it hadn't loaded after %s", pageLoadWait))
			}
		})
	})
}

var reloadDelays = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute}

// reloadLater loads slot's page again after a growing pause, a few times at most.
func (d *winDriver) reloadLater(slot *view, c *edge.Chromium, why string) {
	ps := slot.page
	if ps.tries >= len(reloadDelays) {
		d.o.Log.Error("a window's page won't load: giving up", "page", ps.name, "why", why)
		return
	}
	wait := reloadDelays[ps.tries]
	ps.tries++
	d.o.Log.Info("loading a window's page again", "page", ps.name, "why", why, "in", wait, "try", ps.tries)
	at := ps.navAt
	time.AfterFunc(wait, func() {
		d.post(func() {
			// Not when the page has loaded since, or another load is under way: reloading a page
			// that works throws away what is open in it.
			if slot.web == c && !ps.loaded && ps.navAt.Equal(at) {
				d.loadPage(slot, c)
			}
		})
	})
}

func processFailedKind(k edge.COREWEBVIEW2_PROCESS_FAILED_KIND) string {
	names := []string{"browser process exited", "render process exited", "render process unresponsive",
		"frame render process exited", "utility process exited", "sandbox helper process exited",
		"GPU process exited", "PPAPI plugin process exited", "PPAPI broker process exited", "unknown process exited"}
	if int(k) >= 0 && int(k) < len(names) {
		return names[k]
	}
	return fmt.Sprint(int(k))
}

// The binding's own Navigate, Eval, Focus and Resize end the whole app (os.Exit) when WebView2
// reports an error, which it does for a web view whose browser process has just ended: between
// ProcessFailed and the new web view, a click on the tray or a queued reload would quit
// k8s-buddy. These make the same calls and leave the error to the caller or ignore it.

func navigateWeb(c *edge.Chromium, u string) error {
	ctl := c.GetController()
	if ctl == nil {
		return fmt.Errorf("no web view")
	}
	wv, err := ctl.GetCoreWebView2()
	if err != nil {
		return err
	}
	return wv.Navigate(u)
}

func evalWeb(c *edge.Chromium, js string) {
	if ctl := c.GetController(); ctl != nil {
		if wv, err := ctl.GetCoreWebView2(); err == nil {
			_ = wv.ExecuteScript(js, nil)
		}
	}
}

// zoomWeb zooms c's page by z (Display size). Where a double can't be passed to WebView2
// (floatArgs, ARM64) the page is zoomed with CSS instead, as in a browser: window.buddyCssZoom
// tells its popovers and resize handles (see cssZoom in web/common.js). A CSS zoom goes with the
// page, so it is set again whenever the page loads (makeView).
func zoomWeb(c *edge.Chromium, z float64) {
	if floatArgs {
		if ctl := c.GetController(); ctl != nil {
			_ = ctl.PutZoomFactor(z)
		}
		return
	}
	css := strconv.FormatFloat(z, 'f', -1, 64)
	if z == 1 {
		css = ""
	}
	evalWeb(c, fmt.Sprintf("document.documentElement.style.zoom = %q; window.buddyCssZoom = %s;", css, strconv.FormatFloat(z, 'f', -1, 64)))
}

func focusWeb(c *edge.Chromium) {
	if ctl := c.GetController(); ctl != nil {
		_ = ctl.MoveFocus(edge.COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC)
	}
}

// setRasterScale sets the web view's scale to the screen's. Where a double can't be passed
// (floatArgs, ARM64), WebView2 is told to follow the monitor's scale itself instead.
func setRasterScale(ctl3 *edge.ICoreWebView2Controller3, scale float64) {
	if floatArgs {
		_ = ctl3.PutRasterizationScale(scale)
		return
	}
	_ = ctl3.PutShouldDetectMonitorScaleChanges(true)
}

// putBounds is ICoreWebView2Controller::put_Bounds, whose RECT goes by value: how depends on the
// processor (putBoundsArgs). The binding's own PutBounds passes a pointer everywhere, which is only
// right on x64; on ARM64 the web view got bounds like -32768,0 65535x0 and showed nothing. Errors
// are ignored, as for the other calls here.
func putBounds(ctl *edge.ICoreWebView2Controller, r *rect) {
	const slotPutBounds = 6 // IUnknown 0-2, get_IsVisible, put_IsVisible, get_Bounds, put_Bounds
	comCall(uintptr(unsafe.Pointer(ctl)), slotPutBounds, putBoundsArgs(r)...)
}

// resizeWeb makes c fill hwnd's client area.
func resizeWeb(c *edge.Chromium, hwnd uintptr) {
	ctl := c.GetController()
	if ctl == nil || hwnd == 0 {
		return
	}
	var r rect
	if ok, _, _ := pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return
	}
	putBounds(ctl, &r)
}

// showView makes sure v's web view is visible and fills its window. It is called on every show
// (a web view made in a window that wasn't shown yet thinks it is hidden and paints nothing).
// The panel's and the overview's web views are never set hidden when their windows hide: turning
// a web view's visibility off and on again while clicks come in quickly can leave it blank.
func (d *winDriver) showView(v view) {
	if v.web == nil {
		return
	}
	_ = v.web.Show()
	resizeWeb(v.web, v.hwnd)
}

func (d *winDriver) webviewDataDir() string {
	if base, err := os.UserCacheDir(); err == nil {
		return filepath.Join(base, "k8s-buddy", "webview2")
	}
	return filepath.Join(d.dataDir, "webview2")
}

// --- the buddy ---------------------------------------------------------------------------------

// charScript turns the mouse over the buddy into the same click, drag and menu as the macOS hit
// view, and says when the speech bubble shows (the window only takes the mouse over the buddy
// otherwise, so the rest of it never blocks clicks meant for apps underneath).
func charScript(doubleClickMs int) string {
	return strings.ReplaceAll(charScriptTmpl, "DOUBLE_CLICK_MS", strconv.Itoa(doubleClickMs))
}

// A click acts right away (the alert panel), as on macOS. A second click within the system's
// double-click time is a 'dblclick', which goes on to the overview: where a double-click ends up
// on macOS too, and never a second click that closes the panel again.
const charScriptTmpl = `window.addEventListener('DOMContentLoaded', () => {
  const post = (m) => window.chrome.webview.postMessage(m);
  const buddy = document.getElementById('buddy');
  let down = null, pending = null;
  const cancelPending = () => { if (pending) { clearTimeout(pending); pending = null; } };
  if (buddy) buddy.addEventListener('pointerdown', (e) => { if (e.button === 0) down = { x: e.screenX, y: e.screenY }; });
  window.addEventListener('pointermove', (e) => {
    if (down && (Math.abs(e.screenX - down.x) > 3 || Math.abs(e.screenY - down.y) > 3)) { down = null; cancelPending(); post('drag'); }
  });
  window.addEventListener('pointerup', () => {
    if (!down) return;
    down = null;
    if (pending) { cancelPending(); post('dblclick'); return; }
    post('click');
    pending = setTimeout(() => { pending = null; }, DOUBLE_CLICK_MS);
  });
  window.addEventListener('contextmenu', (e) => { e.preventDefault(); cancelPending(); post('menu'); });
  const bubble = document.getElementById('bubble');
  if (bubble) new MutationObserver(() => post(bubble.classList.contains('on') ? 'bubble:on' : 'bubble:off'))
    .observe(bubble, { attributes: true, attributeFilter: ['class'] });
});`

// charSize is the buddy window's size in screen pixels: the character's part narrows with its
// size, the bubble's room and the height stay.
func (d *winDriver) charSize(hwnd uintptr) (int32, int32) {
	s := dpiScale(hwnd)
	return int32((charW - hitW + hitW*d.charScale) * s), int32(charH * s)
}

// hitSize is the character's own area (bottom right of its window) in screen pixels.
func (d *winDriver) hitSize(hwnd uintptr) (int32, int32) {
	s := dpiScale(hwnd) * d.charScale
	return int32(hitW * s), int32(hitH * s)
}

func (d *winDriver) createCharacter() {
	hwnd := createWindow(wsExTopmost|wsExToolWindow|wsExNoActivate|wsExNoRedirBitmap, "K8sBuddyPopup", "k8s-buddy",
		wsPopup|wsClipChildren, 0, 0, charW, charH, d.inst)
	d.char.hwnd = hwnd
	d.placeCharacter()
	// The page sizes the character itself (window.buddyScale, then buddySetScale), as on macOS.
	dbl, _, _ := pGetDoubleClickTime.Call()
	script := fmt.Sprintf("window.buddyScale = %g;\n%s", d.charScale, charScript(int(clamp(int32(dbl), 200, 500))))
	d.makeView(&d.char, hwnd, d.o.CharacterURL, true, script, d.charMessage)
	d.applyCharRegion()
}

// placeCharacter puts the buddy where it was (its bottom-right corner), or at the bottom right
// of the main screen, sized for its scale and kept on screen.
func (d *winDriver) placeCharacter() {
	hwnd := d.char.hwnd
	w, h := d.charSize(hwnd)
	right, bottom := d.state.CharRight, d.state.CharBottom
	if right == 0 && bottom == 0 {
		wa := workAreaAt(point{})
		right, bottom = wa.Right-16, wa.Bottom-16
	}
	wa := workAreaAt(point{right - 1, bottom - 1})
	hw, hh := d.hitSize(hwnd)
	// The buddy itself (bottom-right hit area) stays on screen; the empty part may hang off.
	right = clamp(right, wa.Left+hw, wa.Right)
	bottom = clamp(bottom, wa.Top+hh, wa.Bottom)
	pSetWindowPos.Call(hwnd, hwndTopmost, uintptr(right-w), uintptr(bottom-h), uintptr(w), uintptr(h), swpNoActivate)
	if d.char.web != nil {
		resizeWeb(d.char.web, hwnd)
	}
}

// applyCharRegion lets the buddy's window take the mouse only over the buddy, or over the whole
// window while its speech bubble shows.
func (d *winDriver) applyCharRegion() {
	hwnd := d.char.hwnd
	w, h := d.charSize(hwnd)
	if d.bubbleOn {
		pSetWindowRgn.Call(hwnd, 0, 1)
		return
	}
	hw, hh := d.hitSize(hwnd)
	rgn, _, _ := pCreateRectRgn.Call(uintptr(w-hw), uintptr(h-hh), uintptr(w), uintptr(h))
	pSetWindowRgn.Call(hwnd, rgn, 1) // the window owns the region from here on
}

// overviewSlow is how long the overview may be shown with its page not loaded before it is
// loaded again.
const overviewSlow = 3 * time.Second

// bubbleFade is a little longer than the speech bubble's fade-out in web/character.html.
const bubbleFade = 350 * time.Millisecond

// charMessages are the messages the buddy's page sends (charScript). Anything else is ignored.
var charMessages = map[string]bool{"click": true, "dblclick": true, "drag": true, "menu": true, "bubble:on": true, "bubble:off": true}

func (d *winDriver) charMessage(m string) {
	if !charMessages[m] {
		d.o.Log.Debug("buddy: unknown message ignored", "length", len(m))
		return
	}
	if m == "bubble:on" || m == "bubble:off" {
		d.o.Log.Debug("buddy", "event", m)
	} else {
		d.o.Log.Info("buddy", "event", m, "panelShown", visible(d.panel.hwnd), "overviewShown", visible(d.overview.hwnd))
	}
	if m == "click" || m == "dblclick" {
		d.clickAt = time.Now()
	}
	if d.makingOverview && (m == "click" || m == "dblclick") {
		d.o.Log.Info("buddy click ignored: the overview's web view is still being made")
		return // a click meanwhile would only put the panel over it
	}
	switch m {
	case "dblclick":
		d.showOverview("")
	case "click":
		// A second click while the alert panel is open goes on to the full overview.
		if visible(d.panel.hwnd) || time.Since(d.panelAutoHiddenAt) < 300*time.Millisecond {
			d.showOverview("")
		} else {
			d.togglePanel(false)
		}
	case "drag":
		d.hidePanel()
		d.startDrag()
	case "menu":
		d.showMenu(d.char.hwnd)
	case "bubble:on":
		d.bubbleOn = true
		d.applyCharRegion()
	case "bubble:off":
		// The bubble fades out (.25 s in web/character.html): keep the whole window until it has,
		// so the fading bubble isn't cut off at the character's edge.
		d.bubbleOn = false
		time.AfterFunc(bubbleFade, func() {
			d.post(func() {
				if !d.bubbleOn {
					d.applyCharRegion()
				}
			})
		})
	}
}

// The buddy follows the mouse itself while it's dragged. Handing the drag to the system (a
// caption mouse-down) doesn't work here: the mouse belongs to the web view's input window, which
// lives in the WebView2 browser process, so the system's move loop never gets it.
const dragTimer = 1

func (d *winDriver) startDrag() {
	if d.dragging {
		return
	}
	var cur point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
	r := windowRect(d.char.hwnd)
	d.dragOffset = point{cur.X - r.Left, cur.Y - r.Top}
	d.dragging = true
	pSetTimer.Call(d.char.hwnd, dragTimer, 15, 0)
}

func (d *winDriver) dragStep() {
	button := uintptr(0x01)                            // VK_LBUTTON, by its physical button
	if r, _, _ := pGetSystemMetrics.Call(23); r != 0 { // SM_SWAPBUTTON
		button = 0x02
	}
	var cur point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
	r := windowRect(d.char.hwnd)
	x, y := cur.X-d.dragOffset.X, cur.Y-d.dragOffset.Y
	if x != r.Left || y != r.Top {
		pSetWindowPos.Call(d.char.hwnd, hwndTopmost, uintptr(x), uintptr(y), 0, 0, swpNoSize|swpNoActivate)
	}
	// Kept as it moves, so a change of screen (and of scale) on the way places it right.
	d.state.CharRight, d.state.CharBottom = x+r.w(), y+r.h()
	if k, _, _ := pGetAsyncKeyState.Call(button); k&0x8000 == 0 {
		pKillTimer.Call(d.char.hwnd, dragTimer)
		d.dragging = false
		d.placeCharacter() // back on screen if it was dropped half off
		r := windowRect(d.char.hwnd)
		d.state.CharRight, d.state.CharBottom = r.Right, r.Bottom
		d.saveState()
	}
}

func (d *winDriver) setCharacterVisible(v, notify bool) {
	if v == d.charVisible {
		return
	}
	d.charVisible = v
	if v {
		pShowWindow.Call(d.char.hwnd, swShowNA)
		pSetWindowPos.Call(d.char.hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		d.showView(d.char)
	} else {
		pShowWindow.Call(d.char.hwnd, swHide)
		if d.char.web != nil {
			_ = d.char.web.Hide() // nothing to animate while hidden
		}
		d.hidePanel()
	}
	if notify && d.o.OnCharacterVisible != nil {
		go d.o.OnCharacterVisible(v)
	}
}

// --- the alert panel ---------------------------------------------------------------------------

func (d *winDriver) createPanel() {
	hwnd := createWindow(wsExTopmost|wsExToolWindow|wsExNoRedirBitmap, "K8sBuddyPopup", "k8s-buddy",
		wsPopup|wsClipChildren, 0, 0, panelW, panelH, d.inst)
	d.panel.hwnd = hwnd
	s := dpiScale(hwnd) * d.zoom // the page inside is zoomed by Display size: the window follows
	setPos(hwnd, 0, 0, int32(panelW*s), int32(panelH*s), swpNoMove)
	d.makeView(&d.panel, hwnd, d.o.PanelURL, true, "", nil)
}

// positionPanel puts the panel beside the buddy, or above the tray icon when the buddy is hidden
// (or the tray icon opened it).
func (d *winDriver) positionPanel(fromTray bool) {
	hwnd := d.panel.hwnd
	s := dpiScale(hwnd)
	// The page inside is zoomed by Display size: the window grows with it, so it isn't cut off.
	w, h := int32(panelW*s*d.zoom), int32(panelH*s*d.zoom)
	var x, y int32
	var wa rect
	if fromTray || !d.charVisible {
		anchor, ok := d.trayRect()
		if !ok {
			var cur point
			pGetCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
			anchor = rect{cur.X, cur.Y, cur.X + 1, cur.Y + 1}
		}
		wa = workAreaAt(point{anchor.Left, anchor.Top})
		x = (anchor.Left+anchor.Right)/2 - w/2
		y = wa.Bottom - h // the taskbar is usually at the bottom; clamped below otherwise
		if anchor.Top < wa.Top {
			y = wa.Top
		}
	} else {
		cr := windowRect(d.char.hwnd)
		hw, hh := d.hitSize(d.char.hwnd)
		hit := rect{cr.Right - hw, cr.Bottom - hh, cr.Right, cr.Bottom}
		wa = workAreaOf(d.char.hwnd)
		x = hit.Left - w + int32(14*s)
		if x < wa.Left {
			x = hit.Right - int32(14*s)
		}
		y = hit.Bottom - h
	}
	w, h = min(w, wa.w()), min(h, wa.h()) // at a large Display size, never bigger than the screen
	x = clamp(x, wa.Left, wa.Right-w)
	y = clamp(y, wa.Top, wa.Bottom-h)
	pSetWindowPos.Call(hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
	resizeWeb(d.panel.web, hwnd)
}

func (d *winDriver) togglePanel(fromTray bool) {
	if visible(d.panel.hwnd) {
		d.hidePanel()
		return
	}
	if time.Since(d.panelAutoHiddenAt) < 300*time.Millisecond {
		return
	}
	d.panelFromTray = fromTray
	d.positionPanel(fromTray)
	pShowWindow.Call(d.panel.hwnd, swShow)
	pSetForegroundWindow.Call(d.panel.hwnd)
	d.showView(d.panel)
	if d.panel.web != nil {
		focusWeb(d.panel.web)
	}
}

func (d *winDriver) hidePanel() {
	if visible(d.panel.hwnd) {
		pShowWindow.Call(d.panel.hwnd, swHide)
	}
}

// --- the overview window -----------------------------------------------------------------------

// createOverview makes the overview window, hidden, with its web view and page, at start-up like
// the buddy's and the panel's. Opening it later only shows it: making a web view waits on
// WebView2 in a message loop, and doing that on a click raced with the clicks that followed.
// overviewMin is the overview window's smallest size in pixels: the page's smallest size, zoomed
// by winBase, but never more than the screen it is on (a small laptop screen at 100%).
func (d *winDriver) overviewMin(hwnd uintptr) (int32, int32) {
	s := dpiScale(hwnd) * winBase
	wa := workAreaOf(hwnd)
	return min(int32(overMinW*s), wa.w()), min(int32(overMinH*s), wa.h())
}

func (d *winDriver) createOverview() {
	// An ordinary window with a taskbar button while it is open, not on top of other apps:
	// a sign-in window an exec plugin opens (az, kubelogin) must be able to come in front.
	hwnd := createWindow(wsExAppWindow, "K8sBuddyOverview", "k8s-buddy", wsOverlappedWindow|wsClipChildren,
		0, 0, overW, overH, d.inst)
	d.overview.hwnd = hwnd
	// The page inside is winBase times larger than on macOS: the window is too, so it shows as much.
	s := dpiScale(hwnd) * winBase
	wa := workAreaOf(hwnd)
	w, h := int32(overW*s), int32(overH*s)
	minW, minH := d.overviewMin(hwnd)
	if d.state.OverviewW >= minW && d.state.OverviewH >= minH {
		w, h = d.state.OverviewW, d.state.OverviewH
	}
	w, h = min(w, wa.w()), min(h, wa.h())
	setPos(hwnd, wa.Left+(wa.w()-w)/2, wa.Top+(wa.h()-h)/2, w, h, 0)
	d.makingOverview = true
	d.makeView(&d.overview, hwnd, d.o.OverviewURL, false, "", nil)
	d.makingOverview = false
}

func (d *winDriver) showOverview(tab string) {
	d.hidePanel()
	tab = sanitizeTab(tab)
	if d.overview.hwnd == 0 {
		d.o.Log.Warn("the overview window wasn't made at start-up: making it now")
		d.createOverview()
	}
	if ps := d.overview.page; ps != nil && tab != "" {
		if ps.loaded && d.overview.web != nil {
			evalWeb(d.overview.web, fmt.Sprintf("window.buddyShowTab && buddyShowTab('%s')", tab))
		} else {
			ps.url = d.o.OverviewURL + "#" + tab // not loaded yet: load it at that tab
			d.loadPage(&d.overview, d.overview.web)
		}
	}
	d.overviewOpen = true
	if r, _, _ := pIsIconic.Call(d.overview.hwnd); r != 0 {
		pShowWindow.Call(d.overview.hwnd, swRestore)
	} else {
		pShowWindow.Call(d.overview.hwnd, swShow)
	}
	pSetForegroundWindow.Call(d.overview.hwnd)
	// Every time, also when it is already open: a web view whose window wasn't shown yet, or was
	// hidden or minimized, paints nothing until it is told otherwise.
	d.showView(d.overview)
	if d.overview.web != nil {
		focusWeb(d.overview.web)
	}
	d.overviewShownAt = time.Now()
	if since := time.Since(d.clickAt); since < 5*time.Second {
		d.o.Log.Info("overview shown", "sinceClick", since.Round(time.Millisecond))
	} else {
		d.o.Log.Info("overview shown")
	}
	// A safety net: a page that still hasn't loaded shortly after it's shown is loaded again.
	if ps, c := d.overview.page, d.overview.web; ps != nil && c != nil && !ps.loaded {
		at := ps.navAt
		time.AfterFunc(overviewSlow, func() {
			d.post(func() {
				if d.overview.web == c && !ps.loaded && ps.navAt.Equal(at) {
					d.o.Log.Warn("the overview was shown but its page hasn't loaded: loading it again", "after", overviewSlow)
					d.loadPage(&d.overview, c)
				}
			})
		})
	}
}

// --- tray icon and menu ------------------------------------------------------------------------

func (d *winDriver) addTray() {
	tip := d.tray.Tip // kept when Explorer restarts and the icon is added again
	d.tray = notifyIconData{Wnd: d.msgWnd, ID: 1, Flags: nifMessage | nifIcon | nifTip | nifShowTip, CallbackMessage: wmAppTray, Icon: d.iconSmall}
	d.tray.Size = uint32(unsafe.Sizeof(d.tray))
	d.tray.Tip = tip
	if d.tray.Tip[0] == 0 {
		copy(d.tray.Tip[:127], windows.StringToUTF16("k8s-buddy"))
	}
	pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&d.tray)))
	d.tray.Version = notifyIconVersion
	pShellNotifyIconW.Call(nimSetVersion, uintptr(unsafe.Pointer(&d.tray)))
}

func (d *winDriver) removeTray() {
	pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&d.tray)))
}

func (d *winDriver) trayRect() (rect, bool) {
	id := notifyIconIdentifier{Wnd: d.msgWnd, ID: 1}
	id.Size = uint32(unsafe.Sizeof(id))
	var r rect
	hr, _, _ := pShellNotifyIconGetRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&r)))
	return r, hr == 0 && r.w() > 0
}

// setTrayTip: Windows has no text beside a tray icon, so the tooltip says it all.
func (d *winDriver) setTrayTip(title, tooltip string) {
	u := windows.StringToUTF16(trayTip(title, tooltip))
	d.tray.Tip = [128]uint16{}
	copy(d.tray.Tip[:], u)
	pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&d.tray)))
}

func (d *winDriver) showMenu(owner uintptr) {
	m, _, _ := pCreatePopupMenu.Call()
	add := func(id uintptr, title string) {
		pAppendMenuW.Call(m, mfString, id, uintptr(unsafe.Pointer(wstr(title))))
	}
	add(menuAlerts, "Alerts…")
	add(menuOpen, "Multi-cluster Overview")
	pAppendMenuW.Call(m, mfSeparator, 0, 0)
	if d.charVisible {
		add(menuToggleBuddy, "Hide Buddy")
	} else {
		add(menuToggleBuddy, "Show Buddy")
	}
	add(menuSettings, "Settings…")
	pAppendMenuW.Call(m, mfSeparator, 0, 0)
	add(menuQuit, "Quit k8s-buddy")
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	// The menu closes when clicked away from only if its owner is in front.
	pSetForegroundWindow.Call(d.msgWnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, tpmRightButton|tpmReturnCmd|tpmBottomAlign, uintptr(p.X), uintptr(p.Y), 0, d.msgWnd, 0)
	pDestroyMenu.Call(m)
	switch cmd {
	case menuAlerts:
		d.togglePanel(owner == d.msgWnd)
	case menuOpen:
		d.showOverview("")
	case menuToggleBuddy:
		d.setCharacterVisible(!d.charVisible, true)
	case menuSettings:
		d.showOverview("settings")
	case menuQuit:
		d.quit("Quit in the menu")
	}
}

// --- window procedure --------------------------------------------------------------------------

func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	d := active
	if d == nil {
		r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	switch uint32(m) {
	case wmAppRun:
		d.drain()
		return 0
	case wmAppTray:
		if hwnd == d.msgWnd {
			switch uint32(lp & 0xFFFF) {
			case wmLButtonUp, ninSelect, ninKeySelect:
				d.togglePanel(true)
			case wmRButtonUp, wmContextMenu:
				d.showMenu(d.msgWnd)
			}
		}
		return 0
	case wmSize:
		for _, v := range []view{d.overview, d.panel, d.char} {
			if v.hwnd == hwnd && v.web != nil && wp != sizeMinimized {
				resizeWeb(v.web, v.hwnd)
			}
		}
	case wmDpiChanged:
		if hwnd == d.overview.hwnd || hwnd == d.panel.hwnd {
			r := (*rect)(unsafe.Add(nil, lp)) // the suggested new window rect
			setPos(hwnd, r.Left, r.Top, r.w(), r.h(), 0)
		}
		for _, v := range []view{d.overview, d.panel, d.char} {
			if v.hwnd == hwnd && v.web != nil {
				if ctl3 := v.web.GetController().GetICoreWebView2Controller3(); ctl3 != nil {
					setRasterScale(ctl3, float64(wp&0xFFFF)/96)
				}
			}
		}
		if hwnd == d.char.hwnd {
			d.placeCharacter()
			d.applyCharRegion()
		}
		return 0
	case wmGetMinMaxInfo:
		if hwnd == d.overview.hwnd && hwnd != 0 {
			mm := (*minMaxInfo)(unsafe.Add(nil, lp))
			minW, minH := d.overviewMin(hwnd)
			mm.MinTrackSize = point{minW, minH}
			return 0
		}
	case wmActivate:
		if hwnd == d.panel.hwnd && wp&0xFFFF == waInactive && visible(hwnd) {
			pShowWindow.Call(hwnd, swHide)
			d.panelAutoHiddenAt = time.Now()
		}
	case wmTimer:
		if hwnd == d.char.hwnd && wp == dragTimer {
			d.dragStep()
			return 0
		}
	case wmClose:
		if hwnd == d.overview.hwnd {
			// Closing the overview hides it; the app keeps running in the tray, as on macOS.
			d.o.Log.Info("overview closed: k8s-buddy keeps running in the tray")
			r := windowRect(hwnd)
			d.state.OverviewW, d.state.OverviewH = r.w(), r.h()
			d.saveState()
			pShowWindow.Call(hwnd, swHide)
			d.overviewOpen = false
			return 0
		}
		if hwnd == d.panel.hwnd {
			d.hidePanel()
			return 0
		}
		if hwnd == d.char.hwnd {
			// Nothing: the buddy hides from its menu. Something that asks every window of the app
			// to close (taskkill, an installer) must not turn the buddy off in Settings on its way.
			return 0
		}
		if hwnd == d.msgWnd {
			// The app itself is asked to close. Without this the hidden window that runs the
			// window thread's work would be destroyed: no tray icon, no windows, and a process
			// left behind that keeps a new k8s-buddy from starting.
			d.quit("asked to close")
			return 0
		}
	case wmQueryEndSess:
		return 1
	case wmEndSession:
		if wp != 0 {
			d.quit("Windows is signing out or shutting down")
		}
		return 0
	default:
		if d.taskbarCreated != 0 && uint32(m) == d.taskbarCreated {
			d.addTray() // Explorer restarted: put the icon back
			return 0
		}
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

func (d *winDriver) quit(why string) {
	d.quitOnce.Do(func() {
		d.o.Log.Info("quitting", "why", why)
		if d.o.OnQuit != nil {
			d.o.OnQuit()
		}
		pPostQuitMessage.Call(0)
	})
}

// --- kept window positions ---------------------------------------------------------------------

func (d *winDriver) statePath() string { return filepath.Join(d.dataDir, "windows-ui.json") }

func (d *winDriver) loadState() {
	b, err := os.ReadFile(d.statePath())
	if err == nil {
		_ = json.Unmarshal(b, &d.state)
	}
}

func (d *winDriver) saveState() {
	if d.dataDir == "" {
		return
	}
	b, _ := json.Marshal(d.state)
	_ = os.WriteFile(d.statePath(), b, 0o600)
}

// --- Driver ------------------------------------------------------------------------------------

func (d *winDriver) SetTray(title, tooltip string) {
	d.post(func() { d.setTrayTip(title, tooltip) })
}

func (d *winDriver) ShowOverview(tab string) { d.post(func() { d.showOverview(tab) }) }
func (d *winDriver) TogglePanel()            { d.post(func() { d.togglePanel(false) }) }
func (d *winDriver) HidePanel()              { d.post(d.hidePanel) }
func (d *winDriver) Quit()                   { d.post(func() { d.quit("asked to quit") }) }

func (d *winDriver) SetCharacterVisible(v bool) {
	d.post(func() { d.setCharacterVisible(v, false) })
}

// SetAppSwitcher has nothing to switch on Windows: the overview window has a taskbar button
// while it is open, and the tray icon is always there (Settings → Buddy is a macOS choice).
func (d *winDriver) SetAppSwitcher(string) {}

// winBase is how much larger Windows shows the pages at Display size 100%: they are sized for
// macOS, where a Retina screen draws every point with two pixels. At Windows' 96 dpi the same
// page drew at half that size, so 100% here is twice the CSS size to look like 100% on a Mac.
const winBase = 2.0

// SetDisplaySize zooms the overview's and the panel's pages (percent; 0 is 100), times winBase.
func (d *winDriver) SetDisplaySize(percent int) {
	z := zoomOf(percent) * winBase
	d.post(func() {
		if z == d.zoom {
			return
		}
		d.zoom = z
		for _, v := range []view{d.overview, d.panel} {
			if v.web != nil {
				zoomWeb(v.web, z)
			}
		}
		if visible(d.panel.hwnd) {
			d.positionPanel(d.panelFromTray) // the panel's window grows or shrinks with its page
		}
	})
}

// SetCharacterSize sets the buddy's size, as a share of its full size (1, 0.75, 0.5).
func (d *winDriver) SetCharacterSize(scale float64) {
	if scale <= 0 || scale > 1 {
		scale = 1
	}
	d.post(func() {
		if scale == d.charScale {
			return
		}
		d.charScale = scale
		if d.char.hwnd == 0 {
			return
		}
		// Keep the bottom-right corner (where the character stands) where it is.
		r := windowRect(d.char.hwnd)
		d.state.CharRight, d.state.CharBottom = r.Right, r.Bottom
		d.placeCharacter()
		d.applyCharRegion()
		if d.char.web != nil {
			evalWeb(d.char.web, fmt.Sprintf("window.buddySetScale && window.buddySetScale(%g)", scale))
		}
		if visible(d.panel.hwnd) {
			d.positionPanel(false)
		}
	})
}
