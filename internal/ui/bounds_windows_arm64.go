//go:build windows

package ui

import "unsafe"

// putBoundsArgs passes a RECT by value as the ARM64 calling convention wants it: a 16-byte struct
// goes in two registers, not as a pointer. (go-webview2's ICoreWebView2Controller.PutBounds
// always passes a pointer, which on ARM64 gives the web view nonsense bounds: it draws nothing.)
func putBoundsArgs(r *rect) []uintptr {
	w := (*[2]uintptr)(unsafe.Pointer(r))
	return []uintptr{w[0], w[1]}
}

// floatArgs says whether a double can be passed to a WebView2 method. Not on ARM64: Go's Windows
// system calls there only load the integer registers, and a double goes in a floating-point one,
// so the method would get whatever happened to be there.
const floatArgs = false
