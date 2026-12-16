package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLogFileAppendsAndRotates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k8s-buddy.log")
	w := logFile(dir)
	if _, err := w.Write([]byte("first run\n")); err != nil {
		t.Fatal(err)
	}
	w.(io.Closer).Close()
	w = logFile(dir)
	w.Write([]byte("second run\n"))
	w.(io.Closer).Close()
	if b, _ := os.ReadFile(p); string(b) != "first run\nsecond run\n" {
		t.Fatalf("log = %q, want both runs appended", b)
	}

	big := strings.Repeat("x", int(logRotateAt)+1)
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	w = logFile(dir)
	w.Write([]byte("after rotation\n"))
	w.(io.Closer).Close()
	if b, _ := os.ReadFile(p); string(b) != "after rotation\n" {
		t.Fatalf("log after rotation = %q", b)
	}
	if fi, err := os.Stat(p + ".1"); err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("previous log not kept as .1: %v", err)
	}
}

// The app runs for weeks in the tray: the log starts over while it runs, not only at start-up.
func TestLogFileRotatesWhileRunning(t *testing.T) {
	old := logRotateAt
	logRotateAt = 100
	t.Cleanup(func() { logRotateAt = old })
	dir := t.TempDir()
	p := filepath.Join(dir, "k8s-buddy.log")
	w := logFile(dir)
	defer w.(io.Closer).Close()
	line := strings.Repeat("a", 39) + "\n" // 40 bytes
	for range 3 {
		if n, err := w.Write([]byte(line)); err != nil || n != len(line) {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	cur, _ := os.ReadFile(p)
	prev, _ := os.ReadFile(p + ".1")
	if len(cur) != 40 || len(prev) != 80 {
		t.Fatalf("after 120 bytes with a 100-byte limit: log %d bytes, .1 %d bytes; want 40 and 80", len(cur), len(prev))
	}
}

func TestLogFileKeepsNoToken(t *testing.T) {
	dir := t.TempDir()
	w := logFile(dir)
	w.Write([]byte(`level=INFO msg="running headless" url="http://127.0.0.1:7411/overview?t=0123abcd&x=1#settings"` + "\n"))
	w.Write([]byte(`level=WARN msg=stopped url=http://localhost:7411/panel?c=feedbeef` + "\n"))
	w.Write([]byte("level=INFO msg=ok note=\"what=1 not=2\"\n"))
	w.(io.Closer).Close()
	b, _ := os.ReadFile(filepath.Join(dir, "k8s-buddy.log"))
	got := string(b)
	for _, secret := range []string{"0123abcd", "feedbeef"} {
		if strings.Contains(got, secret) {
			t.Errorf("the log keeps %q:\n%s", secret, got)
		}
	}
	for _, kept := range []string{"?t=REDACTED&x=1#settings", "?c=REDACTED", "what=1 not=2"} {
		if !strings.Contains(got, kept) {
			t.Errorf("the log lost %q:\n%s", kept, got)
		}
	}
}

func TestQuitsOn(t *testing.T) {
	if !quitsOn(os.Interrupt, false) || !quitsOn(syscall.SIGTERM, false) {
		t.Error("from a terminal, Ctrl+C and SIGTERM quit")
	}
	if quitsOn(os.Interrupt, true) {
		t.Error("a Ctrl+C on the hidden console comes from a helper program: it must not quit the app")
	}
	if !quitsOn(syscall.SIGTERM, true) {
		t.Error("Windows ending the session must still quit")
	}
}
