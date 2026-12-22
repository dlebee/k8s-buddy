//go:build windows

package ui

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The parts of WebView2 that Wails keeps to itself or doesn't offer (the navigation rules above all),
// called straight through the COM vtables.

// Method slots, in WebView2.h order (IUnknown is 0-2).
const (
	slotGetSettings             = 3  // ICoreWebView2::get_Settings
	slotGetSource               = 4  // ICoreWebView2::get_Source
	slotNavigate                = 5  // ICoreWebView2::Navigate
	slotAddNavigationStarting   = 7  // ICoreWebView2::add_NavigationStarting
	slotAddNavigationCompleted  = 15 // ICoreWebView2::add_NavigationCompleted
	slotAddProcessFailed        = 25 // ICoreWebView2::add_ProcessFailed
	slotAddScript               = 27 // ICoreWebView2::AddScriptToExecuteOnDocumentCreated
	slotExecuteScript           = 29 // ICoreWebView2::ExecuteScript
	slotAddNewWindowRequested   = 44 // ICoreWebView2::add_NewWindowRequested
	slotArgsGetURI              = 3  // both event args: get_Uri
	slotNavArgsPutCancel        = 8  // ICoreWebView2NavigationStartingEventArgs::put_Cancel
	slotPutIsVisible            = 4  // ICoreWebView2Controller::put_IsVisible
	slotMoveFocus               = 12 // ICoreWebView2Controller::MoveFocus
	slotPutBrowserKeys          = 24 // ICoreWebView2Settings3::put_AreBrowserAcceleratorKeysEnabled
	slotNewWindowArgsPutHandled = 6  // ICoreWebView2NewWindowRequestedEventArgs::put_Handled
)

var pCoTaskMemFree = windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree")

// comCall calls method slot of the COM object at obj. The directive keeps what the arguments point to
// alive and in place during the call.
//
//go:uintptrescapes
func comCall(obj uintptr, slot int, args ...uintptr) uintptr {
	if obj == 0 { // its WebView2 has ended
		return uintptr(windows.E_POINTER)
	}
	vtbl := *(*uintptr)(unsafe.Add(nil, obj))
	fn := *(*uintptr)(unsafe.Add(unsafe.Add(nil, vtbl), slot*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

// comString reads a string WebView2 allocates and the caller frees.
func comString(obj uintptr, slot int) (string, bool) {
	var p *uint16
	if hr := comCall(obj, slot, uintptr(unsafe.Pointer(&p))); int32(hr) < 0 || p == nil {
		return "", false
	}
	s := windows.UTF16PtrToString(p)
	pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return s, true
}

// sourceOf is the address of the page in web view wv.
func sourceOf(wv uintptr) string {
	s, _ := comString(wv, slotGetSource)
	return s
}

var iidSettings3 = windows.GUID{Data1: 0xfdb5ab74, Data2: 0xaf33, Data3: 0x4854, Data4: [8]byte{0x84, 0xf0, 0x0a, 0x63, 0x1d, 0xeb, 0x5e, 0xba}}

// allowBrowserKeys turns the browser's own shortcuts (Ctrl+F, Ctrl+R) back on: Wails turns them off.
func allowBrowserKeys(wv uintptr) {
	const queryInterface, release = 0, 2
	var settings, settings3 uintptr
	if hr := comCall(wv, slotGetSettings, uintptr(unsafe.Pointer(&settings))); int32(hr) < 0 || settings == 0 {
		return
	}
	defer comCall(settings, release)
	if hr := comCall(settings, queryInterface, uintptr(unsafe.Pointer(&iidSettings3)), uintptr(unsafe.Pointer(&settings3))); int32(hr) < 0 || settings3 == 0 {
		return // an older WebView2
	}
	comCall(settings3, slotPutBrowserKeys, 1)
	comCall(settings3, release)
}

// comHandler is a minimal COM event handler: IUnknown plus Invoke(sender, args).
type comHandler struct {
	vtbl   *[4]uintptr
	invoke func(args uintptr)
}

var (
	handlerVtbl     [4]uintptr
	handlerVtblOnce sync.Once
	handlersMu      sync.Mutex
	handlers        = map[uintptr]*comHandler{} // native code holds these: keep them alive and findable
)

func newComHandler(invoke func(args uintptr)) *comHandler {
	handlerVtblOnce.Do(func() {
		handlerVtbl = [4]uintptr{
			windows.NewCallback(func(this, iid, out uintptr) uintptr { // QueryInterface
				if out != 0 {
					*(*uintptr)(unsafe.Add(nil, out)) = this
				}
				return 0
			}),
			windows.NewCallback(func(this uintptr) uintptr { return 1 }), // AddRef
			windows.NewCallback(func(this uintptr) uintptr { return 1 }), // Release
			windows.NewCallback(func(this, sender, args uintptr) uintptr { // Invoke
				handlersMu.Lock()
				h := handlers[this]
				handlersMu.Unlock()
				if h != nil {
					h.invoke(args)
				}
				return 0
			}),
		}
	})
	h := &comHandler{vtbl: &handlerVtbl, invoke: invoke}
	handlersMu.Lock()
	handlers[uintptr(unsafe.Pointer(h))] = h
	handlersMu.Unlock()
	return h
}

// onEvent has f called for an event of web view wv; add is the slot of its add_ method.
func onEvent(wv uintptr, add int, f func(args uintptr)) error {
	var token int64
	if hr := comCall(wv, add, uintptr(unsafe.Pointer(newComHandler(f))), uintptr(unsafe.Pointer(&token))); int32(hr) < 0 {
		return fmt.Errorf("WebView2 refused an event handler (%#x)", uint32(hr))
	}
	return nil
}

// guardNavigation keeps the web view wv (an ICoreWebView2) on allowed pages and refuses new
// windows.
func guardNavigation(wv uintptr, allowed func(string) bool) error {
	return errors.Join(
		onEvent(wv, slotAddNavigationStarting, func(args uintptr) {
			if u, ok := comString(args, slotArgsGetURI); !ok || !allowed(u) {
				comCall(args, slotNavArgsPutCancel, 1)
			}
		}),
		onEvent(wv, slotAddNewWindowRequested, func(args uintptr) { comCall(args, slotNewWindowArgsPutHandled, 1) }))
}
