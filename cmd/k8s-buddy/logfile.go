package main

import (
	"io"
	"os"
	"path/filepath"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// logRotateAt is the log file's size at which it is moved aside (to k8s-buddy.log.1).
const logRotateAt = 5 << 20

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
	p := filepath.Join(dataDir, "k8s-buddy.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > logRotateAt {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return io.Discard
	}
	return f
}
