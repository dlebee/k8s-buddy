//go:build !windows

package proc

import "os/exec"

func background(*exec.Cmd) {}

func shareHiddenConsole() (string, error) { return "not needed", nil }
