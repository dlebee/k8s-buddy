package main

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// logRotateAt is the log file's size at which it is moved aside (to k8s-buddy.log.1).
var logRotateAt int64 = 5 << 20

// logOutput is stderr, or, when there is none (the Windows app is a GUI program, so nothing
// shows it), k8s-buddy.log in the data directory, appended to. Past 5 MB it starts over and the
// previous log is kept beside it as k8s-buddy.log.1.
func logOutput(dataDir string) io.Writer {
	if _, err := os.Stderr.Stat(); err == nil {
		return os.Stderr
	}
	return logFile(dataDir)
}

func logFile(dataDir string) io.Writer {
	if dataDir == "" {
		d, err := config.Dir()
		if err != nil {
			return io.Discard
		}
		dataDir = d
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return io.Discard
	}
	w := &fileLog{path: filepath.Join(dataDir, "k8s-buddy.log")}
	if fi, err := os.Stat(w.path); err == nil && fi.Size() > logRotateAt {
		_ = os.Rename(w.path, w.path+".1")
	}
	if err := w.open(); err != nil {
		return io.Discard
	}
	return w
}

// fileLog is the log file. It starts over while the app runs too (the app can run for weeks
// in the tray), and it never keeps the API token: page URLs carry it as ?t=, and the file is
// kept on disk and may be attached to a bug report.
type fileLog struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

func (w *fileLog) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.f, w.size = f, 0
	if fi, err := f.Stat(); err == nil {
		w.size = fi.Size()
	}
	return nil
}

func (w *fileLog) Write(p []byte) (int, error) {
	n := len(p)
	p = redactLog(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return n, nil
	}
	if w.size > 0 && w.size+int64(len(p)) > logRotateAt {
		_ = w.f.Close()
		_ = os.Rename(w.path, w.path+".1")
		if err := w.open(); err != nil {
			w.f = nil // nowhere to write: drop the log rather than fail the caller
			return n, nil
		}
	}
	m, err := w.f.Write(p)
	w.size += int64(m)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (w *fileLog) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// tokenParam matches the API token in a page URL (…/overview?t=<token>), and the one-time code
// a browser URL carries instead (…?c=<code>).
var tokenParam = regexp.MustCompile(`([?&](?:t|c)=)[^&#\s"]+`)

func redactLog(p []byte) []byte {
	if !tokenParam.Match(p) {
		return p
	}
	return tokenParam.ReplaceAll(p, []byte("${1}REDACTED"))
}
