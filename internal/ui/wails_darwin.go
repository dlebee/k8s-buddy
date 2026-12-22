package ui

// What the Mac windows need that Wails has no option for (wails_darwin.m does the work). The menu
// bar item is made there too: Wails' own can't say where it is or whether macOS is hiding it.

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
#include "wails_darwin.h"
*/
import "C"

import (
	"errors"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var appIcon []byte // the app bundle's

const (
	postMessage     = "" // the buddy's mouse input is native (BuddyHitView)
	pageBase        = 1.0
	overviewAtStart = false
	stateFile       = "mac-ui.json"
)

// macApp is what the native side calls back.
var macApp struct {
	d     *wailsDriver
	allow func(string) bool
}

func theApp(d *wailsDriver) { macApp.d = d }

var inspectable bool

func goErr(e *C.char) error {
	if e == nil {
		return nil
	}
	return errors.New(C.GoString(e))
}

func withC(s string, f func(*C.char)) {
	p := C.CString(s)
	defer C.free(unsafe.Pointer(p))
	f(p)
}

func cbool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func prepareDesktop() error { return goErr(C.buddy_prepare()) }

func withoutDesktop(o Options, why error) Driver {
	o.Log.Error("the windows can't be shown safely: k8s-buddy runs in the browser", "err", why)
	return newHeadless(o)
}

func (d *wailsDriver) platformOptions(a *application.Options) {
	inspectable = d.o.Inspectable
	a.Mac = application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory}
}

func floatingOptions(name, title string, w, h int) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{Name: name, Title: title, Width: w, Height: h, Frameless: true,
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel, CornerType: application.MacWindowCornerTypeSquare, DisableShadow: true,
			PanelPreferences: application.MacPanelPreferences{FloatingPanel: true, NonActivating: true},
		}}
}

func (d *wailsDriver) makeTray() {
	C.buddy_menus()
	// Clicking the Dock icon opens the overview. Wails would show every hidden window.
	d.app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		d.post(func() { d.showOverview("") })
	})
}

func (d *wailsDriver) setTrayText(title, tooltip string) {
	withC(title, func(t *C.char) { withC(tooltip, func(tt *C.char) { C.buddy_set_tray(t, tt) }) })
}

func (d *wailsDriver) started()                        {}
func (d *wailsDriver) overviewShown(open bool)         { C.buddy_overview_open(cbool(open)) }
func (d *wailsDriver) pageMessage(string, string) bool { return false }

func (d *wailsDriver) SetAppSwitcher(mode string) {
	m := map[string]C.int{"open": 1, "always": 2}[mode]
	d.post(func() { C.buddy_set_app_switcher(m) })
}

//export goBuddyAllow
func goBuddyAllow(u *C.char) C.int {
	return cbool(macApp.allow != nil && macApp.allow(C.GoString(u)))
}

//export goBuddyMouse
func goBuddyMouse(what C.int) {
	d := macApp.d
	switch what {
	case C.buddyMouseDown:
		d.charMessage("down")
	case C.buddyMouseClick:
		d.charMessage("click")
	case C.buddyMouseDrag:
		d.hidePanel()
	case C.buddyMouseDropped:
		b := d.char.bounds()
		d.state.CharRight, d.state.CharBottom, d.state.CharPlaced = b.right(), b.bottom(), true
		d.saveState()
	}
}

//export goBuddyMenu
func goBuddyMenu(item C.int) {
	d := macApp.d
	switch item {
	case C.buddyMenuAlerts:
		d.togglePanel()
	case C.buddyMenuOverview:
		d.showOverview("")
	case C.buddyMenuToggle:
		d.setCharacterVisible(!d.charShown, true)
	case C.buddyMenuSettings:
		d.showOverview("settings")
	case C.buddyMenuQuit:
		d.Quit()
	}
}

// --- the screen -----------------------------------------------------------------------------------

func toArea(r C.buddyRect) area { return area{int(r.x), int(r.y), int(r.w), int(r.h)} }
func toC(a area) C.buddyRect {
	return C.buddyRect{x: C.int(a.X), y: C.int(a.Y), w: C.int(a.W), h: C.int(a.H)}
}

func canPlaceWindows() bool  { return true }
func trayShown() bool        { return true } // or the Dock icon stands in for it (watchTray)
func trayIcon() area         { return toArea(C.buddy_tray_place()) }
func workArea(x, y int) area { return toArea(C.buddy_work_area(C.int(x), C.int(y))) }
func pointer() (int, int, bool) {
	var x, y, held C.int
	C.buddy_pointer(&x, &y, &held)
	return int(x), int(y), held != 0
}

// --- one window -----------------------------------------------------------------------------------

type view struct {
	win *application.WebviewWindow
	ns  unsafe.Pointer
}

// attach checks that the navigation rules (buddy_prepare) hold for a window Wails just made. A page
// whose process ends is loaded again by Wails.
func attach(win *application.WebviewWindow, allow func(string) bool, _ func()) (*view, error) {
	v := &view{win: win, ns: win.NativeWindow()}
	if v.ns == nil {
		return nil, errors.New("the window wasn't made")
	}
	macApp.allow = allow // the same for every window
	if err := goErr(C.buddy_attach(v.ns, cbool(inspectable))); err != nil {
		return nil, err
	}
	if win.Name() == overviewName {
		C.buddy_is_overview(v.ns)
	}
	return v, nil
}

func (v *view) addScript(js string) { withC(js, func(s *C.char) { C.buddy_view_script(v.ns, s) }) }
func (v *view) load(u string)       { withC(u, func(s *C.char) { C.buddy_view_load(v.ns, s) }) }
func (v *view) eval(js string)      { withC(js, func(s *C.char) { C.buddy_view_eval(v.ns, s) }) }
func (v *view) loading() bool       { return false }
func (v *view) reload()             { C.buddy_view_reload(v.ns) }

func (v *view) setZoom(z float64) {
	if v != nil {
		C.buddy_view_zoom(v.ns, C.double(z))
	}
}

func (v *view) scale() float64      { return 1 }
func (v *view) visible() bool       { return v != nil && C.buddy_view_visible(v.ns) != 0 }
func (v *view) focused() bool       { return C.buddy_view_focused(v.ns) != 0 }
func (v *view) hide()               { C.buddy_view_hide(v.ns) }
func (v *view) show()               { C.buddy_view_show(v.ns) }
func (v *view) present()            { C.buddy_view_present(v.ns) }
func (v *view) makeFloating()       { C.buddy_view_floating(v.ns, cbool(v.win.Name() == panelName)) }
func (v *view) bounds() area        { return toArea(C.buddy_view_bounds(v.ns)) }
func (v *view) setBounds(a area)    { C.buddy_view_set_bounds(v.ns, toC(a)) }
func (v *view) setMinSize(w, h int) { C.buddy_view_set_min(v.ns, C.int(w), C.int(h)) }

func (v *view) move(x, y int) {
	b := v.bounds()
	v.setBounds(area{x, y, b.W, b.H})
}

func (v *view) setInput(a area, _ bool) { C.buddy_view_mouse(v.ns, toC(a)) }

// oldPlace is where versions before Wails left the buddy: its window's bottom-right corner, kept by
// macOS.
func (v *view) oldPlace() (x, y int, ok bool) {
	withC("K8sBuddyCharacter", func(n *C.char) { ok = C.buddy_view_restore(v.ns, n) != 0 })
	b := v.bounds()
	return b.right(), b.bottom(), ok
}

// rememberPlace puts the overview where macOS last kept it, and says whether it had a place.
func (v *view) rememberPlace() (ok bool) {
	v.setMinSize(overMinW, overMinH)
	withC("K8sBuddyOverview", func(n *C.char) { ok = C.buddy_view_restore(v.ns, n) != 0 })
	if ok {
		v.keepPlace()
	}
	return ok
}

// keepPlace has macOS keep the overview's place and size from here on.
func (v *view) keepPlace() {
	withC("K8sBuddyOverview", func(n *C.char) { C.buddy_view_autosave(v.ns, n) })
}
