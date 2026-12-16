//go:build windows

package proc

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestBackgroundHidesWindow(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "exit")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_UNICODE_ENVIRONMENT}
	Background(cmd)
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow not set")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Error("CREATE_NO_WINDOW not set")
	}
	if cmd.SysProcAttr.CreationFlags&windows.CREATE_UNICODE_ENVIRONMENT == 0 {
		t.Error("existing creation flags were dropped")
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

// The test binary re-runs itself as a process with no console, the way a windowsgui build
// starts, and checks there that ShareHiddenConsole leaves it with a console that has no visible
// window and that a plain child process (as client-go starts kubelogin) shares that console.
const helperEnv = "K8S_BUDDY_PROC_HELPER"

func TestShareHiddenConsole(t *testing.T) {
	for _, mode := range []string{"default", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "-test.v")
			cmd.Env = append(os.Environ(), helperEnv+"="+mode)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Run(); err != nil {
				t.Fatalf("helper: %v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), "HELPER OK") {
				t.Fatalf("helper did not finish:\n%s", out.String())
			}
			t.Log(strings.TrimSpace(out.String()))
		})
	}
}

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnv)
	if mode == "" {
		t.Skip("only runs as the helper of TestShareHiddenConsole")
	}
	if hasConsole() {
		t.Fatal("helper started with a console; it should have none")
	}
	skipAllocWithOptions = mode == "fallback"
	how, err := ShareHiddenConsole()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("console via %s", how)
	if !hasConsole() {
		t.Fatal("no console after ShareHiddenConsole")
	}
	if hwnd, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call(); hwnd != 0 && windows.IsWindowVisible(windows.HWND(hwnd)) {
		t.Fatal("the console window is visible")
	}

	// A child started without any flags must join our console rather than get a new one.
	sysDir, _ := windows.GetSystemDirectory()
	child := exec.Command(filepath.Join(sysDir, "cmd.exe"), "/d", "/q")
	r, w, _ := os.Pipe()
	child.Stdin = r
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer func() { w.Close(); _ = child.Wait() }()
	found := false
	for deadline := time.Now().Add(3 * time.Second); !found && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		found = slices.Contains(consoleProcesses(), uint32(child.Process.Pid))
	}
	if !found {
		t.Fatalf("child %d is not on this process's console %v", child.Process.Pid, consoleProcesses())
	}
	_, _ = io.WriteString(w, "exit\r\n")
	t.Log("HELPER OK")
}

func consoleProcesses() []uint32 {
	pids := make([]uint32, 64)
	n, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if int(n) > len(pids) {
		n = uintptr(len(pids))
	}
	return pids[:n]
}
