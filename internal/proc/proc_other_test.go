//go:build !windows

package proc

import (
	"os/exec"
	"testing"
)

func TestBackgroundLeavesCommandAlone(t *testing.T) {
	cmd := Background(exec.Command("true"))
	if cmd.SysProcAttr != nil {
		t.Fatalf("SysProcAttr = %+v, want nil outside Windows", cmd.SysProcAttr)
	}
	if _, err := ShareHiddenConsole(); err != nil {
		t.Fatal(err)
	}
}
