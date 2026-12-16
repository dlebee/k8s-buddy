//go:build windows

package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createNoWindow is CREATE_NO_WINDOW: "a console application that is being run without a
// console window". Windows ignores it for GUI programs, so it is safe on any command.
const createNoWindow = 0x08000000

func background(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

var (
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procAllocConsoleWithOptions = kernel32.NewProc("AllocConsoleWithOptions")
	procAttachConsole           = kernel32.NewProc("AttachConsole")
	procGetConsoleProcessList   = kernel32.NewProc("GetConsoleProcessList")
)

// allocConsoleOptions is ALLOC_CONSOLE_OPTIONS.
type allocConsoleOptions struct {
	mode          uint32
	useShowWindow int32
	showWindow    uint16
}

const allocConsoleModeNoWindow = 2 // ALLOC_CONSOLE_MODE_NO_WINDOW

// skipAllocWithOptions lets the test exercise the fallback on Windows versions that have
// AllocConsoleWithOptions.
var skipAllocWithOptions = false

func shareHiddenConsole() (string, error) {
	if hasConsole() {
		// Started from a terminal, or a console build: children already share that console.
		return "existing console", nil
	}
	// Windows 11 24H2 / Server 2025 and later can make a windowless console directly.
	if !skipAllocWithOptions && procAllocConsoleWithOptions.Find() == nil {
		opts := allocConsoleOptions{mode: allocConsoleModeNoWindow}
		var result uint32
		hr, _, _ := procAllocConsoleWithOptions.Call(uintptr(unsafe.Pointer(&opts)), uintptr(unsafe.Pointer(&result)))
		if hr == 0 && hasConsole() {
			return "AllocConsoleWithOptions", nil
		}
	}
	// Older Windows: AllocConsole would show a window. Instead start cmd.exe with
	// CREATE_NO_WINDOW, so it gets a console without a window, attach to that console, and
	// let cmd.exe go. The console stays as long as a process (this one) is attached to it.
	if err := attachWindowlessConsole(); err != nil {
		return "", err
	}
	return "attached windowless console", nil
}

func hasConsole() bool {
	var pids [4]uint32
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return n != 0
}

func attachWindowlessConsole() error {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer w.Close()
	// cmd.exe reading commands from a pipe we never write to waits until we close it.
	cmd := Background(exec.Command(filepath.Join(sysDir, "cmd.exe"), "/d", "/q"))
	cmd.Stdin = r
	err = cmd.Start()
	r.Close()
	if err != nil {
		return err
	}
	defer func() {
		w.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	var lastErr error
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		ok, _, err := procAttachConsole.Call(uintptr(cmd.Process.Pid))
		if ok != 0 {
			return nil
		}
		lastErr = err
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) { // attached to a console after all
			return nil
		}
	}
	return fmt.Errorf("attach to a windowless console: %w", lastErr)
}
