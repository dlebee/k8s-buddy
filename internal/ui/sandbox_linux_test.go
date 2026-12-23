//go:build linux && purego

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppArmorProfileNamesTheProgram(t *testing.T) {
	for exe, want := range map[string]string{
		"/opt/k8s-buddy/k8s-buddy":  `profile k8s-buddy "/opt/k8s-buddy/k8s-buddy" flags=(unconfined) {`,
		"/home/a/my apps/k8s-buddy": `profile k8s-buddy "/home/a/my apps/k8s-buddy" flags=(unconfined) {`,
		`/home/a/{x}*"/k8s-buddy`:   `profile k8s-buddy "/home/a/\{x\}\*\"/k8s-buddy" flags=(unconfined) {`, // only this path, no pattern
	} {
		if got := appArmorProfile(exe); !strings.Contains(got, want) || !strings.Contains(got, "\n  userns,\n") {
			t.Errorf("profile for %s:\n%s", exe, got)
		}
	}
}

func TestProfileCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's here")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd, err := profileCommand(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, `it'\''s here/apparmor-profile' /etc/apparmor.d/k8s-buddy && sudo apparmor_parser -r`) {
		t.Errorf("command: %s", cmd)
	}
	exe, _ := os.Executable()
	if b, err := os.ReadFile(filepath.Join(dir, "apparmor-profile")); err != nil || string(b) != appArmorProfile(exe) {
		t.Errorf("profile file: %v\n%s", err, b)
	}
}

func TestCheckSandboxReportsWhatBubblewrapSays(t *testing.T) {
	for _, f := range []string{"/.flatpak-info", "/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			t.Skip("in a container")
		}
	}
	t.Setenv("SNAP", "")
	t.Setenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS", "")
	dir := t.TempDir()
	fake := func(script string) {
		if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if err := checkSandbox(); err != nil {
		t.Errorf("without bubblewrap: %v", err)
	}
	fake("echo 'bwrap: setting up uid map: Permission denied' >&2; exit 1")
	if err := checkSandbox(); !isSandboxBlocked(err) || !strings.Contains(err.Error(), "uid map: Permission denied") {
		t.Errorf("blocked: %v", err)
	}
	t.Setenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS", "1")
	if err := checkSandbox(); err != nil {
		t.Errorf("sandbox turned off by the user: %v", err)
	}
	t.Setenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS", "")
	fake("exit 0")
	if err := checkSandbox(); err != nil {
		t.Errorf("working: %v", err)
	}
}
