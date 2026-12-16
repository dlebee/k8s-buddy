package ui

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
#include "ui_darwin.h"
*/
import "C"

import (
	"runtime"
	"sync"
	"unsafe"
)

const nativeAvailable = true

// AppKit must own the process main thread.
func init() { runtime.LockOSThread() }

var active *native

type native struct{ o Options }

func newNative(o Options) Driver {
	active = &native{o: o}
	return active
}

func cstr(s string) (*C.char, func()) {
	p := C.CString(s)
	return p, func() { C.free(unsafe.Pointer(p)) }
}

func cbool(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (n *native) Run() {
	ch, f1 := cstr(n.o.CharacterURL)
	defer f1()
	pa, f2 := cstr(n.o.PanelURL)
	defer f2()
	ov, f3 := cstr(n.o.OverviewURL)
	defer f3()
	scale := n.o.CharacterScale
	if scale <= 0 {
		scale = 1
	}
	C.buddy_run(ch, pa, ov, cbool(n.o.ShowCharacter), cbool(n.o.Inspectable), C.double(scale))
}

func (n *native) SetTray(title, tooltip string) {
	t, f1 := cstr(title)
	defer f1()
	tt, f2 := cstr(tooltip)
	defer f2()
	C.buddy_set_tray(t, tt)
}

func (n *native) ShowOverview(tab string) {
	t, f := cstr(sanitizeTab(tab))
	defer f()
	C.buddy_show_overview(t)
}

func (n *native) TogglePanel()               { C.buddy_toggle_panel() }
func (n *native) HidePanel()                 { C.buddy_hide_panel() }
func (n *native) SetCharacterVisible(v bool) { C.buddy_set_character_visible(cbool(v)) }
func (n *native) Quit()                      { C.buddy_quit() }

func (n *native) SetAppSwitcher(mode string) {
	m := 0
	switch mode {
	case "open":
		m = 1
	case "always":
		m = 2
	}
	C.buddy_set_app_switcher(C.int(m))
}

func (n *native) SetCharacterSize(scale float64) { C.buddy_set_character_size(C.double(scale)) }

// pairAnswers holds the callbacks of pairing questions shown in a native dialog, by request id.
var (
	pairMu      sync.Mutex
	pairAnswers = map[string]func(bool){}
)

// AskPair asks, in a native dialog, whether app may pair with k8s-buddy (see server.PairAsker).
func (n *native) AskPair(id, app string, answer func(bool)) {
	pairMu.Lock()
	pairAnswers[id] = answer
	pairMu.Unlock()
	i, freeID := cstr(id)
	defer freeID()
	a, freeApp := cstr(app)
	defer freeApp()
	C.buddy_ask_pair(i, a)
}

// DismissPair closes the dialog for a request that ended without an answer.
func (n *native) DismissPair(id string) {
	pairMu.Lock()
	delete(pairAnswers, id)
	pairMu.Unlock()
	i, free := cstr(id)
	defer free()
	C.buddy_dismiss_pair(i)
}

//export goBuddyPairAnswer
func goBuddyPairAnswer(id *C.char, allow C.int) {
	pairMu.Lock()
	answer := pairAnswers[C.GoString(id)]
	delete(pairAnswers, C.GoString(id))
	pairMu.Unlock()
	if answer != nil {
		go answer(allow != 0)
	}
}

//export goBuddyWillTerminate
func goBuddyWillTerminate() {
	if active != nil && active.o.OnQuit != nil {
		active.o.OnQuit()
	}
}

//export goBuddyCharacterVisible
func goBuddyCharacterVisible(v C.int) {
	if active != nil && active.o.OnCharacterVisible != nil {
		go active.o.OnCharacterVisible(v != 0)
	}
}
