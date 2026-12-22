//go:build !darwin && !windows && !(linux && purego)

package ui

// Linux builds without the purego tag (a plain `go build`) have no window of their own: the
// overview opens in the browser. See native_wails.go.
const nativeAvailable = false

func newNative(o Options) Driver { return newHeadless(o) }
