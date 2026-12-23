//go:build !windows

package update

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// macTeam is the Apple developer team that signs the releases.
const macTeam = "BJNLYJTA8W"

// helperPipe stays open until this process ends, which is what the helper waits for.
var helperPipe *os.File

// startHelper starts a small shell script that outlives k8s-buddy: once k8s-buddy has ended it
// removes the old version and starts the new one.
func (u upgrade) startHelper() error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	leftover := u.Leftover
	if u.kind == "exe" {
		leftover = u.target + ".old"
	}
	script, args := `cat >/dev/null; rm -rf "$1"; shift; exec "$@"`, []string{leftover, u.exe}
	if u.kind == "app" {
		args = []string{leftover, "/usr/bin/open", "-n", u.target, "--args"}
	}
	args = append(args, u.Args...)
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, "k8s-buddy-update"}, args...)...)
	cmd.Dir = u.Dir
	cmd.Stdin = r
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // closing a terminal doesn't end it
	if err := cmd.Start(); err != nil {
		w.Close()
		return err
	}
	helperPipe = w
	return cmd.Process.Release()
}

// FinishUpdate is only needed on Windows.
func FinishUpdate([]string) bool { return false }

func unpackApp(ctx context.Context, archive, dir string) (string, error) {
	// ditto keeps the signature and Apple's notarization ticket.
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archive, dir).CombinedOutput(); err != nil {
		return "", errors.New("couldn't unpack the download: " + strings.TrimSpace(string(out)))
	}
	app := filepath.Join(dir, "k8s-buddy.app")
	if st, err := os.Lstat(app); err != nil || !st.IsDir() {
		return "", errors.New("the download has no k8s-buddy in it")
	}
	return app, nil
}

// verifySigner accepts only an app this project signed. Linux has no signatures to check: there it is
// the checksum over HTTPS.
func verifySigner(ctx context.Context, app string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("signatures can't be checked on this system")
	}
	req := `=anchor apple generic and identifier "io.github.dlebee.k8s-buddy" and certificate leaf[subject.OU] = "` + macTeam + `"`
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", req, app).CombinedOutput(); err != nil {
		return errors.New("the download isn't signed by k8s-buddy's developer: " + strings.TrimSpace(string(out)))
	}
	return nil
}
