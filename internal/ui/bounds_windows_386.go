//go:build windows

package ui

// putBoundsArgs passes a RECT by value as the 386 calling convention wants it: on the stack, four
// 32-bit words.
func putBoundsArgs(r *rect) []uintptr {
	return []uintptr{uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom)}
}

// floatArgs says whether a double can be passed to a WebView2 method (see the arm64 file).
const floatArgs = true
