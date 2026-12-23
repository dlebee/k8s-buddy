//go:build linux && purego

package ui

// What the Linux windows need from GTK, WebKitGTK and X11 that Wails has no option for: rules for
// where a page may go, scripts that run before a page's own, a window that takes the mouse only in
// a part of it, and one that shows without taking the focus or a place in the task list.

import (
	_ "embed"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/godbus/dbus/v5"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed appicon_linux.png
var appIcon []byte

const (
	postMessage     = "window.webkit.messageHandlers.external.postMessage"
	pageBase        = 1.0
	overviewAtStart = false
	stateFile       = "linux-ui.json"
)

// withoutDesktop: a server, or a desktop without the libraries. k8s-buddy works in the browser.
func withoutDesktop(o Options, why error) Driver {
	if isSandboxBlocked(why) {
		return withoutSandbox(o, why)
	}
	o.Log.Info("no window of its own: k8s-buddy runs in the browser", "why", why)
	return newHeadless(o)
}

func (d *wailsDriver) platformOptions(a *application.Options) {
	a.Icon = appIcon
	a.Linux = application.LinuxOptions{
		DisableQuitOnLastWindowClosed: true,
		ProgramName:                   "k8s-buddy",
		ApplicationID:                 applicationID(d.o.DataDir),
	}
}

// applicationID: GTK hands a second app with the same ID over to the first one, and two k8s-buddys with
// their own --data-dir are two apps. The desktop's portal service takes a dash only in the last part of
// an ID; on Ubuntu 26.04 it crashes on one anywhere else, so it's k8s_buddy here.
func applicationID(dataDir string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(dataDir))
	return fmt.Sprintf("io.github.dlebee.k8s_buddy.d%08x", h.Sum32())
}

func floatingOptions(name, title string, w, h int) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{Name: name, Title: title, Width: w, Height: h, Frameless: true,
		BackgroundType: application.BackgroundTypeTransparent}
}

func theApp(*wailsDriver)                              {}
func (d *wailsDriver) started()                        {}
func (d *wailsDriver) overviewShown(bool)              {}
func (d *wailsDriver) pageMessage(string, string) bool { return false }

// SetAppSwitcher has nothing to switch on Linux: the overview is in the task list while it is open.
func (d *wailsDriver) SetAppSwitcher(string) {}

func (d *wailsDriver) dressTray() {
	d.tray.SetIcon(appIcon)
	d.tray.SetLabel("k8s-buddy")
	d.tray.OnClick(func() { d.post(func() { d.togglePanelFrom(true) }) })
}

func (d *wailsDriver) setTrayText(title, tooltip string) { d.tray.SetTooltip(trayTip(title, tooltip)) }

var gtk struct {
	setAllowedBackends func(string)
	initCheck          func() int32
	checkVersion       func(uint32, uint32, uint32) uintptr

	realize, present, reload         func(uintptr)
	setVisible                       func(uintptr, int32)
	isVisible, isActive              func(uintptr) int32
	setDefaultSize                   func(uintptr, int32, int32)
	cssNew                           func() uintptr
	cssLoad                          func(uintptr, string, int)
	cssUse                           func(uintptr, uintptr, uint32)
	addClass                         func(uintptr, string)
	getWidth, getHeight              func(uintptr) int32
	windowChild, lastChild, surface  func(uintptr) uintptr
	typeName                         func(uintptr) string
	signalConnect                    func(uintptr, string, uintptr, uintptr, uintptr, uint32) uint64
	unref                            func(uintptr)
	surfaceScale                     func(uintptr) int32
	setInputRegion                   func(uintptr, uintptr)
	displayDefault                   func() uintptr
	monitors                         func(uintptr) uintptr
	listLen                          func(uintptr) uint32
	listItem                         func(uintptr, uint32) uintptr
	monitorGeometry, monitorWorkArea func(uintptr, *gdkRect)
	monitorScale                     func(uintptr) int32
	xdisplay                         func(uintptr) uintptr
	xid                              func(uintptr) uint64
	skipTaskbar, skipPager           func(uintptr, int32)
	setUserTime                      func(uintptr, uint32)
	regionCreate                     func(*gdkRect) uintptr
	regionDestroy                    func(uintptr)
	webkitMinor, webkitMajor         func() uint32
	contentManager, actionRequest    func(uintptr) uintptr
	navigationAction                 func(uintptr) uintptr
	requestURI                       func(uintptr) string
	policyIgnore                     func(uintptr)
	scriptNew                        func(string, int32, int32, uintptr, uintptr) uintptr
	managerAddScript                 func(uintptr, uintptr)
	scriptUnref                      func(uintptr)
	evaluate                         func(uintptr, string, int, uintptr, uintptr, uintptr, uintptr, uintptr)
	loadURI                          func(uintptr, string)
	setZoom                          func(uintptr, float64)
	xMove                            func(uintptr, uintptr, int32, int32) int32
	xTranslate                       func(uintptr, uintptr, uintptr, int32, int32, *int32, *int32, *uint64) int32
	xRoot                            func(uintptr) uintptr
	xAtom                            func(uintptr, string, int32) uint64
	xSend                            func(uintptr, uintptr, int32, int64, unsafe.Pointer) int32
	xFlush                           func(uintptr) int32
	xQueryPointer                    func(uintptr, uintptr, *uint64, *uint64, *int32, *int32, *int32, *int32, *uint32) int32
}

type gdkRect struct{ X, Y, W, H int32 }

// onX11 says whether the windows are X11 ones (XWayland's included), which can be placed.
var onX11 bool

func canPlaceWindows() bool { return onX11 }

const installHint = "install GTK 4 and WebKitGTK 6.0 (Debian/Ubuntu: libgtk-4-1 libwebkitgtk-6.0-4, Fedora: gtk4 webkitgtk6.0, Arch: gtk4 webkitgtk-6.0)"

// prepareDesktop checks that windows can be shown before Wails tries to: without the libraries or
// a display Wails ends the process, and k8s-buddy must keep running on a server.
func prepareDesktop() (err error) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("there is no desktop session")
	}
	for _, l := range []struct {
		name  string
		funcs map[string]any
	}{
		{"libglib-2.0.so.0", nil},
		{"libgio-2.0.so.0", map[string]any{"g_list_model_get_n_items": &gtk.listLen, "g_list_model_get_item": &gtk.listItem}},
		{"libgobject-2.0.so.0", map[string]any{
			"g_type_name_from_instance": &gtk.typeName, "g_signal_connect_data": &gtk.signalConnect, "g_object_unref": &gtk.unref}},
		{"libgtk-4.so.1", map[string]any{
			"gdk_set_allowed_backends": &gtk.setAllowedBackends, "gtk_init_check": &gtk.initCheck, "gtk_check_version": &gtk.checkVersion,
			"gtk_widget_realize": &gtk.realize, "gtk_window_present": &gtk.present, "gtk_widget_set_visible": &gtk.setVisible,
			"gtk_widget_get_visible": &gtk.isVisible, "gtk_window_is_active": &gtk.isActive,
			"gtk_window_set_default_size": &gtk.setDefaultSize, "gtk_widget_get_width": &gtk.getWidth, "gtk_widget_get_height": &gtk.getHeight,
			"gtk_css_provider_new": &gtk.cssNew, "gtk_css_provider_load_from_data": &gtk.cssLoad,
			"gtk_style_context_add_provider_for_display": &gtk.cssUse, "gtk_widget_add_css_class": &gtk.addClass,
			"gtk_window_get_child": &gtk.windowChild, "gtk_widget_get_last_child": &gtk.lastChild, "gtk_native_get_surface": &gtk.surface,
			"gdk_surface_get_scale_factor": &gtk.surfaceScale, "gdk_surface_set_input_region": &gtk.setInputRegion,
			"gdk_display_get_default": &gtk.displayDefault, "gdk_display_get_monitors": &gtk.monitors,
			"gdk_monitor_get_geometry": &gtk.monitorGeometry, "gdk_monitor_get_scale_factor": &gtk.monitorScale}},
		{"libcairo.so.2", map[string]any{"cairo_region_create_rectangle": &gtk.regionCreate, "cairo_region_destroy": &gtk.regionDestroy}},
		{"libsoup-3.0.so.0", nil},
		{"libjavascriptcoregtk-6.0.so.1", nil},
		{"libwebkitgtk-6.0.so.4", map[string]any{
			"webkit_get_major_version": &gtk.webkitMajor, "webkit_get_minor_version": &gtk.webkitMinor,
			"webkit_web_view_get_user_content_manager":                &gtk.contentManager,
			"webkit_navigation_policy_decision_get_navigation_action": &gtk.navigationAction,
			"webkit_navigation_action_get_request":                    &gtk.actionRequest, "webkit_uri_request_get_uri": &gtk.requestURI,
			"webkit_policy_decision_ignore": &gtk.policyIgnore, "webkit_user_script_new": &gtk.scriptNew,
			"webkit_user_content_manager_add_script": &gtk.managerAddScript, "webkit_user_script_unref": &gtk.scriptUnref,
			"webkit_web_view_evaluate_javascript": &gtk.evaluate, "webkit_web_view_load_uri": &gtk.loadURI,
			"webkit_web_view_reload": &gtk.reload, "webkit_web_view_set_zoom_level": &gtk.setZoom}},
	} {
		if err := bind(l.name, l.funcs); err != nil {
			return fmt.Errorf("%w; %s", err, installHint)
		}
	}
	if gtk.checkVersion(4, 8, 0) != 0 {
		return fmt.Errorf("GTK is older than 4.8; %s", installHint)
	}
	if gtk.webkitMajor() < 2 || gtk.webkitMajor() == 2 && gtk.webkitMinor() < 40 {
		return fmt.Errorf("WebKitGTK is older than 2.40; %s", installHint)
	}
	if err := checkSandbox(); err != nil {
		return err
	}
	// XWayland rather than Wayland where there is a choice: on Wayland an app can't place its
	// windows or keep one on top, which is all the buddy does. (GDK_BACKEND still wins.)
	gtk.setAllowedBackends("x11,*")
	if gtk.initCheck() == 0 {
		return errors.New("the desktop's display can't be opened")
	}
	css := gtk.cssNew()
	gtk.cssLoad(css, "window.buddy-clear { background: none; box-shadow: none; }", -1)
	gtk.cssUse(gtk.displayDefault(), css, 800) // above the theme's
	if gtk.typeName(gtk.displayDefault()) == "GdkX11Display" {
		err := errors.Join(
			bind("libgtk-4.so.1", map[string]any{
				"gdk_x11_display_get_xdisplay": &gtk.xdisplay, "gdk_x11_surface_get_xid": &gtk.xid,
				"gdk_x11_surface_set_skip_taskbar_hint": &gtk.skipTaskbar, "gdk_x11_surface_set_skip_pager_hint": &gtk.skipPager,
				"gdk_x11_surface_set_user_time": &gtk.setUserTime, "gdk_x11_monitor_get_workarea": &gtk.monitorWorkArea}),
			bind("libX11.so.6", map[string]any{
				"XMoveWindow": &gtk.xMove, "XTranslateCoordinates": &gtk.xTranslate, "XDefaultRootWindow": &gtk.xRoot,
				"XInternAtom": &gtk.xAtom, "XSendEvent": &gtk.xSend, "XFlush": &gtk.xFlush, "XQueryPointer": &gtk.xQueryPointer}))
		onX11 = err == nil
	}
	return nil
}

func bind(lib string, funcs map[string]any) error {
	h, err := purego.Dlopen(lib, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("%s is missing", lib)
	}
	for name, f := range funcs {
		sym, err := purego.Dlsym(h, name)
		if err != nil || sym == 0 {
			return fmt.Errorf("%s has no %s", lib, name)
		}
		purego.RegisterFunc(f, sym)
	}
	return nil
}

// trayIcon is where the tray icon is: the desktop doesn't say, but the pointer is on it.
func trayIcon() area {
	x, y, _ := pointer()
	return area{x, y, 1, 1}
}

// trayShown says whether the desktop shows tray icons: GNOME doesn't without its extension.
func trayShown() bool {
	c, err := dbus.SessionBus() // shared with Wails' tray icon: not ours to close
	if err != nil {
		return false
	}
	var shown dbus.Variant
	err = c.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher").Call("org.freedesktop.DBus.Properties.Get",
		dbus.FlagNoAutoStart, "org.kde.StatusNotifierWatcher", "IsStatusNotifierHostRegistered").Store(&shown)
	host, ok := shown.Value().(bool)
	return err == nil && (host || !ok)
}

// --- the screen (in GTK's units: pixels divided by the scale) -------------------------------------

func screenScale() int {
	s := 1
	eachMonitor(func(m uintptr) { s = max(s, int(gtk.monitorScale(m))) })
	return s
}

func eachMonitor(f func(uintptr)) {
	list := gtk.monitors(gtk.displayDefault())
	for i := range gtk.listLen(list) {
		m := gtk.listItem(list, i)
		f(m)
		gtk.unref(m)
	}
}

// workArea is the part of the screen at x, y that panels leave free; the nearest screen's when no
// screen is there (it was unplugged).
func workArea(x, y int) area {
	best, bestDist := area{0, 0, overW, overH}, -1
	eachMonitor(func(m uintptr) {
		var g gdkRect
		gtk.monitorGeometry(m, &g)
		dx := max(int(g.X)-x, 0, x-int(g.X+g.W)+1)
		dy := max(int(g.Y)-y, 0, y-int(g.Y+g.H)+1)
		if dist := dx*dx + dy*dy; bestDist < 0 || dist < bestDist {
			bestDist = dist
			if onX11 {
				gtk.monitorWorkArea(m, &g)
			}
			best = area{int(g.X), int(g.Y), int(g.W), int(g.H)}
		}
	})
	return best
}

// pointer is where the mouse is, and whether its main button is held.
func pointer() (x, y int, held bool) {
	if !onX11 {
		return 0, 0, false
	}
	xd := gtk.xdisplay(gtk.displayDefault())
	var root, child uint64
	var rx, ry, wx, wy int32
	var mask uint32
	gtk.xQueryPointer(xd, gtk.xRoot(xd), &root, &child, &rx, &ry, &wx, &wy, &mask)
	s := screenScale()
	return int(rx) / s, int(ry) / s, mask&(1<<8) != 0
}

// --- one window -----------------------------------------------------------------------------------

type view struct {
	win      *application.WebviewWindow
	gtk, web uintptr
	floating bool
}

// rules are the web views' navigation rules and what to do when a page's process ends. The
// callbacks are made once: purego has a fixed number of them for the life of the process.
var (
	rulesMu sync.Mutex
	rules   = map[uintptr]pageRules{}
)

type pageRules struct {
	allow  func(string) bool
	died   func()
	diedAt time.Time
}

const (
	policyNavigation = 0
	policyNewWindow  = 1
)

var onDecidePolicy = purego.NewCallback(func(web, decision uintptr, kind uint32, _ uintptr) uintptr {
	switch kind {
	case policyNavigation:
		rulesMu.Lock()
		r, ok := rules[web]
		rulesMu.Unlock()
		if ok && r.allow(gtk.requestURI(gtk.actionRequest(gtk.navigationAction(decision)))) {
			return 0 // WebKit goes on
		}
	case policyNewWindow: // target=_blank: refused, as on macOS
	default:
		return 0
	}
	gtk.policyIgnore(decision)
	return 1
})

var onPageDied = purego.NewCallback(func(web uintptr, _ uint32, _ uintptr) uintptr {
	rulesMu.Lock()
	r, ok := rules[web]
	again := time.Since(r.diedAt) > 10*time.Second // not over and over when it can't work
	r.diedAt = time.Now()
	if ok {
		rules[web] = r
	}
	rulesMu.Unlock()
	if ok && again {
		r.died()
		gtk.reload(web)
	}
	return 0
})

// attach finds the web view in a window Wails just made and puts the navigation rules on it.
func attach(win *application.WebviewWindow, allow func(string) bool, died func()) (*view, error) {
	v := &view{win: win, gtk: uintptr(win.NativeWindow())}
	if v.gtk == 0 {
		return nil, errors.New("the window wasn't made")
	}
	if box := gtk.windowChild(v.gtk); box != 0 {
		v.web = gtk.lastChild(box)
	}
	if v.web == 0 || !strings.HasPrefix(gtk.typeName(v.web), "WebKitWebView") {
		return nil, errors.New("its web view isn't where Wails puts it")
	}
	rulesMu.Lock()
	rules[v.web] = pageRules{allow: allow, died: died}
	rulesMu.Unlock()
	if gtk.signalConnect(v.web, "decide-policy", onDecidePolicy, 0, 0, 0) == 0 {
		return nil, errors.New("the navigation rules couldn't be added")
	}
	gtk.signalConnect(v.web, "web-process-terminated", onPageDied, 0, 0, 0)
	return v, nil
}

// addScript has js run in every page before the page's own scripts.
func (v *view) addScript(js string) {
	const topFrame, atStart = 1, 0
	s := gtk.scriptNew(js, topFrame, atStart, 0, 0)
	gtk.managerAddScript(gtk.contentManager(v.web), s)
	gtk.scriptUnref(s)
}

func (v *view) load(u string) { gtk.loadURI(v.web, u) }
func (v *view) reload()       { gtk.reload(v.web) }
func (v *view) eval(js string) {
	gtk.evaluate(v.web, js, -1, 0, 0, 0, 0, 0)
}

func (v *view) setZoom(z float64) {
	if v != nil {
		gtk.setZoom(v.web, z)
	}
}

func (v *view) scale() float64                { return 1 }
func (v *view) oldPlace() (x, y int, ok bool) { return 0, 0, false }
func (v *view) rememberPlace() bool           { return false }
func (v *view) keepPlace()                    {}
func (v *view) loading() bool                 { return false }
func (v *view) setMinSize(w, h int)           { v.win.SetMinSize(w, h) }

func (v *view) visible() bool { return v != nil && gtk.isVisible(v.gtk) != 0 }
func (v *view) focused() bool { return gtk.isActive(v.gtk) != 0 }
func (v *view) hide()         { gtk.setVisible(v.gtk, 0) }

// present shows the window in front, with the focus.
func (v *view) present() {
	gtk.present(v.gtk)
	v.keepOnTop()
}

// show shows the window without taking the focus from the app in use.
func (v *view) show() {
	gtk.realize(v.gtk)
	if onX11 {
		gtk.setUserTime(gtk.surface(v.gtk), 0)
	}
	gtk.setVisible(v.gtk, 1)
	v.keepOnTop()
}

// makeFloating keeps the window on top of others and out of the task list.
func (v *view) makeFloating() {
	v.floating = true
	gtk.addClass(v.gtk, "buddy-clear") // the desktop shows through where the page draws nothing
	if !onX11 {
		return
	}
	gtk.realize(v.gtk)
	s := gtk.surface(v.gtk)
	gtk.skipTaskbar(s, 1)
	gtk.skipPager(s, 1)
}

// xClientMessage is an XClientMessageEvent, padded to the size of an XEvent.
type xClientMessage struct {
	kind      int32
	serial    uint64
	sendEvent int32
	display   uintptr
	window    uint64
	message   uint64
	format    int32
	data      [5]int64
	_         [12]int64
}

// keepOnTop asks the window manager to keep a floating window above others, on every workspace.
// It has to be asked each time the window is shown.
func (v *view) keepOnTop() {
	if !v.floating || !onX11 {
		return
	}
	xd, id := gtk.xdisplay(gtk.displayDefault()), gtk.xid(gtk.surface(v.gtk))
	const clientMessage, add, fromApp, toManager = 33, 1, 1, 1<<19 | 1<<20
	e := xClientMessage{kind: clientMessage, display: xd, window: id, message: gtk.xAtom(xd, "_NET_WM_STATE", 0), format: 32}
	e.data = [5]int64{add, int64(gtk.xAtom(xd, "_NET_WM_STATE_ABOVE", 0)), int64(gtk.xAtom(xd, "_NET_WM_STATE_STICKY", 0)), fromApp}
	gtk.xSend(xd, gtk.xRoot(xd), 0, toManager, unsafe.Pointer(&e))
	gtk.xFlush(xd)
}

// bounds is where the window is. Its place is only known on X11.
func (v *view) bounds() area {
	b := area{W: int(gtk.getWidth(v.gtk)), H: int(gtk.getHeight(v.gtk))}
	if s := gtk.surface(v.gtk); onX11 && s != 0 {
		xd := gtk.xdisplay(gtk.displayDefault())
		var x, y int32
		var child uint64
		gtk.xTranslate(xd, uintptr(gtk.xid(s)), gtk.xRoot(xd), 0, 0, &x, &y, &child)
		scale := int(gtk.surfaceScale(s))
		b.X, b.Y = int(x)/scale, int(y)/scale
	}
	return b
}

func (v *view) setBounds(a area) {
	gtk.setDefaultSize(v.gtk, int32(a.W), int32(a.H))
	v.move(a.X, a.Y)
}

func (v *view) move(x, y int) {
	s := gtk.surface(v.gtk)
	if !onX11 || s == 0 {
		return
	}
	xd, scale := gtk.xdisplay(gtk.displayDefault()), int(gtk.surfaceScale(s))
	gtk.xMove(xd, uintptr(gtk.xid(s)), int32(x*scale), int32(y*scale))
	gtk.xFlush(xd)
}

// setInput has the window take the mouse only in a; clicks elsewhere go to what is underneath.
func (v *view) setInput(a area, _ bool) {
	s := gtk.surface(v.gtk)
	if s == 0 {
		return
	}
	r := gtk.regionCreate(&gdkRect{int32(a.X), int32(a.Y), int32(a.W), int32(a.H)})
	gtk.setInputRegion(s, r)
	gtk.regionDestroy(r)
}
