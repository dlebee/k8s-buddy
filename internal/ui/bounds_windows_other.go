//go:build windows && !arm64 && !386

package ui

import "unsafe"

// putBoundsArgs passes a RECT by value as the x64 calling convention wants it: a 16-byte struct
// goes by reference.
func putBoundsArgs(r *rect) []uintptr {
	return []uintptr{uintptr(unsafe.Pointer(r))}
}

// floatArgs says whether a double can be passed to a WebView2 method (see the arm64 file).
const floatArgs = true
