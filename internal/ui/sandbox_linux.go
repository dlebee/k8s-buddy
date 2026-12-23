//go:build linux && purego

package ui

// WebKitGTK runs its pages in a sandbox (bubblewrap) and ends the whole app when that can't start.
// Ubuntu 24.04 lets a program use one only when AppArmor has a profile for it, so a k8s-buddy unpacked
// from the tarball would crash there. (26.04 comes with a profile for bubblewrap itself.) It looks first
// and offers to add the profile; until that is done it runs in the browser.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	profileInstalled = "/etc/apparmor.d/k8s-buddy"
	// installProfile runs as root, with the profile on its standard input: a file of the user's could
	// be swapped while the password is typed.
	installProfile = "cat > " + profileInstalled + " && chmod 644 " + profileInstalled + " && apparmor_parser -r " + profileInstalled
	profileTried   = "K8S_BUDDY_PROFILE_ADDED" // set for the restart, so that it doesn't ask in circles
	profileAsk     = "Ubuntu keeps k8s-buddy from showing its windows and the buddy until it has a security profile (AppArmor).\n\n" +
		"k8s-buddy can add one now. Ubuntu asks for an administrator's password. The profile only lets k8s-buddy start the sandbox its windows run in."
)

type sandboxBlocked struct{ reason string }

func (e sandboxBlocked) Error() string {
	return "the sandbox its windows need can't start: " + e.reason
}

// checkSandbox starts an empty sandbox the way WebKitGTK does.
func checkSandbox() error {
	if os.Getenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS") == "1" || os.Getenv("SNAP") != "" {
		return nil
	}
	for _, f := range []string{"/.flatpak-info", "/.dockerenv", "/run/.containerenv"} { // WebKitGTK has other ways there
		if _, err := os.Stat(f); err == nil {
			return nil
		}
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return nil // nothing to try it with
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bwrap, "--ro-bind", "/", "/", "true").CombinedOutput()
	if err == nil || ctx.Err() != nil {
		return nil // a busy computer isn't a blocked one
	}
	reason, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if reason == "" {
		reason = err.Error()
	}
	return sandboxBlocked{reason}
}

// appArmorBlocks says whether it is AppArmor that keeps programs without a profile from a sandbox.
func appArmorBlocks() bool {
	b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// appArmorProfile is like the ones Ubuntu has for its own browsers: it limits nothing, and lets the
// program at exe start a sandbox.
func appArmorProfile(exe string) string {
	path := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `*`, `\*`, `?`, `\?`, `[`, `\[`, `]`, `\]`, `{`, `\{`, `}`, `\}`, `^`, `\^`, `@`, `\@`).Replace(exe)
	return fmt.Sprintf(`# Lets k8s-buddy start the sandbox its windows run in. It limits nothing else.
abi <abi/4.0>,
include <tunables/global>

profile k8s-buddy "%s" flags=(unconfined) {
  userns,
}
`, path)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// profileCommand writes the profile for this program to dir and returns the command that installs it.
func profileCommand(dir string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	file := filepath.Join(dir, "apparmor-profile")
	if err := os.WriteFile(file, []byte(appArmorProfile(exe)), 0o600); err != nil {
		return "", err
	}
	return "sudo install -m 644 " + shellQuote(file) + " " + profileInstalled + " && sudo apparmor_parser -r " + profileInstalled, nil
}

// inBrowser is k8s-buddy on a desktop that can't show its windows. There is no buddy or tray icon
// to click, so it opens the overview by itself.
type inBrowser struct {
	*headless
	opened atomic.Bool
}

func (b *inBrowser) ShowOverview(tab string) {
	b.opened.Store(true)
	b.headless.ShowOverview(tab)
}

func (b *inBrowser) Run() {
	time.AfterFunc(time.Second, func() { // --open may have done it
		if !b.opened.Load() {
			b.ShowOverview("")
		}
	})
	b.headless.Run()
}

// offerProfile asks to add the profile and says whether it was added. The system asks for the
// password itself: k8s-buddy never sees it.
func offerProfile(o Options) bool {
	zenity, err := exec.LookPath("zenity")
	if err != nil {
		return false
	}
	pkexec, err := exec.LookPath("pkexec")
	if err != nil {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if exec.Command(zenity, "--question", "--title=k8s-buddy", "--width=440", "--ok-label=Add the profile", "--cancel-label=Use the browser", "--text="+profileAsk).Run() != nil {
		return false
	}
	add := exec.Command(pkexec, "/bin/sh", "-c", installProfile)
	add.Stdin = strings.NewReader(appArmorProfile(exe))
	if out, err := add.CombinedOutput(); err != nil {
		o.Log.Warn("the AppArmor profile was not added", "err", err, "output", strings.TrimSpace(string(out)))
		return false
	}
	o.Log.Info("added the AppArmor profile", "file", profileInstalled)
	return true
}

// restart starts k8s-buddy over in this process: a profile counts from a program's start.
func restart() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, append(os.Environ(), profileTried+"=1"))
}

func withoutSandbox(o Options, why error) Driver {
	if appArmorBlocks() && os.Getenv(profileTried) == "" && offerProfile(o) {
		o.Log.Warn("couldn't restart; start k8s-buddy again to get its windows", "err", restart())
		return &inBrowser{headless: newHeadless(o)}
	}
	o.Log.Warn("k8s-buddy can't show its windows and runs in the browser", "why", why)
	if appArmorBlocks() {
		if cmd, err := profileCommand(o.DataDir); err != nil {
			o.Log.Warn("couldn't write the AppArmor profile", "err", err)
		} else {
			fmt.Fprintf(os.Stderr, "\nThis system only lets programs with an AppArmor profile start a sandbox. To get the buddy\nand the windows, add one for k8s-buddy, then start it again:\n\n  %s\n\n", cmd)
		}
	}
	return &inBrowser{headless: newHeadless(o)}
}

func isSandboxBlocked(err error) bool {
	var b sandboxBlocked
	return errors.As(err, &b)
}
