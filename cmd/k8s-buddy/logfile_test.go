package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogFileAppendsAndRotates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k8s-buddy.log")
	w := logFile(dir)
	if _, err := w.Write([]byte("first run\n")); err != nil {
		t.Fatal(err)
	}
	w.(*os.File).Close()
	w = logFile(dir)
	w.Write([]byte("second run\n"))
	w.(*os.File).Close()
	if b, _ := os.ReadFile(p); string(b) != "first run\nsecond run\n" {
		t.Fatalf("log = %q, want both runs appended", b)
	}

	big := strings.Repeat("x", logRotateAt+1)
	if err := os.WriteFile(p, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	w = logFile(dir)
	w.Write([]byte("after rotation\n"))
	w.(*os.File).Close()
	if b, _ := os.ReadFile(p); string(b) != "after rotation\n" {
		t.Fatalf("log after rotation = %q", b)
	}
	if fi, err := os.Stat(p + ".1"); err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("previous log not kept as .1: %v", err)
	}
}
