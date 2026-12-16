//go:build windows

package ui

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The two WebView2 events the navigation guard needs, called straight through the COM vtables:
// the binding's own wrappers for them live in a package whose init panics on current Go.

// Method slots, in WebView2.h order (IUnknown is 0-2).
const (
	slotAddNavigationStarting   = 7  // ICoreWebView2::add_NavigationStarting
	slotAddNewWindowRequested   = 44 // ICoreWebView2::add_NewWindowRequested
	slotArgsGetURI              = 3  // both event args: get_Uri
	slotNavArgsPutCancel        = 8  // ICoreWebView2NavigationStartingEventArgs::put_Cancel
	slotNewWindowArgsPutHandled = 6  // ICoreWebView2NewWindowRequestedEventArgs::put_Handled
)

var pCoTaskMemFree = windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree")

// comCall calls method slot of the COM object at obj.
func comCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Add(nil, obj))
	fn := *(*uintptr)(unsafe.Add(unsafe.Add(nil, vtbl), slot*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

// argsURI reads an event's URI (a string WebView2 allocates and the caller frees).
func argsURI(args uintptr) (string, bool) {
	var p *uint16
	if hr := comCall(args, slotArgsGetURI, uintptr(unsafe.Pointer(&p))); int32(hr) < 0 || p == nil {
		return "", false
	}
	s := windows.UTF16PtrToString(p)
	pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return s, true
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

// guardNavigation keeps the web view wv (an ICoreWebView2) on allowed pages and refuses new
// windows.
func guardNavigation(wv uintptr, allowed func(string) bool) {
	var token int64
	nav := newComHandler(func(args uintptr) {
		if u, ok := argsURI(args); !ok || !allowed(u) {
			comCall(args, slotNavArgsPutCancel, 1)
		}
	})
	comCall(wv, slotAddNavigationStarting, uintptr(unsafe.Pointer(nav)), uintptr(unsafe.Pointer(&token)))
	nw := newComHandler(func(args uintptr) { comCall(args, slotNewWindowArgsPutHandled, 1) })
	comCall(wv, slotAddNewWindowRequested, uintptr(unsafe.Pointer(nw)), uintptr(unsafe.Pointer(&token)))
}
