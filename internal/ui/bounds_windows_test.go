//go:build windows

package ui

import (
	"runtime"
	"testing"
	"unsafe"
)

// The RECT for put_Bounds goes by value: two registers on ARM64, four words on 386, a pointer on x64.
func TestPutBoundsArgs(t *testing.T) {
	r := rect{Left: 1, Top: 2, Right: 640, Bottom: 480}
	args := putBoundsArgs(&r)
	switch runtime.GOARCH {
	case "arm64":
		if len(args) != 2 || *(*rect)(unsafe.Pointer(&[2]uintptr{args[0], args[1]})) != r {
			t.Fatalf("arm64: %v", args)
		}
	case "386":
		if len(args) != 4 || args[0] != 1 || args[3] != 480 {
			t.Fatalf("386: %v", args)
		}
	default:
		if len(args) != 1 || args[0] != uintptr(unsafe.Pointer(&r)) {
			t.Fatalf("%s: %v", runtime.GOARCH, args)
		}
	}
}
