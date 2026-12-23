//go:build !windows

package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The whole way: download, check, replace, quit, and the helper that starts the new version with
// the same arguments once this process is gone.
func TestInstallReplacesAndRestarts(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started with")
	t.Setenv("STARTED", started)
	file := tarball(t, "#!/bin/sh\n[ \"$1\" = -version ] && { echo k8s-buddy 0.1.17; exit; }\necho \"$1\" > \"$STARTED\"\n")
	c, exe, quit := installer(t, github(t, file, sum(file)))
	if err := c.Install(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-quit:
	case <-time.After(20 * time.Second):
		t.Fatalf("it didn't quit: %+v", c.Status().Install)
	}
	if st := c.Status(); st.Install.State != restarting || st.Install.Done != int64(len(file)) {
		t.Fatalf("%+v", st.Install)
	}
	b, _ := os.ReadFile(exe)
	if info, _ := os.Stat(exe); !strings.Contains(string(b), "0.1.17") || info.Mode().Perm() != 0o755 {
		t.Fatalf("not replaced: %q", b)
	}
	if _, err := os.Stat(started); err == nil {
		t.Fatal("the new version started before this one ended")
	}
	helperPipe.Close() // what the end of the process does
	for range 200 {
		if b, err := os.ReadFile(started); err == nil && len(b) > 0 {
			if string(b) != "--open\n" {
				t.Fatalf("started with %q", b)
			}
			if _, err := os.Stat(exe + ".old"); err == nil {
				t.Fatal("the old version was left behind")
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the new version didn't start")
}

func TestInstallRefusesAProgramThatDoesntRun(t *testing.T) {
	for script, want := range map[string]string{
		"#!/bin/sh\nexit 3\n":                "doesn't start",
		"#!/bin/sh\necho k8s-buddy 0.1.15\n": "0.1.15",
	} {
		file := tarball(t, script)
		c, exe, quit := installer(t, github(t, file, sum(file)))
		if err := c.Install(); err != nil {
			t.Fatal(err)
		}
		if why := waitFailed(t, c); !strings.Contains(why, want) {
			t.Errorf("error = %q, want %q", why, want)
		}
		if b, _ := os.ReadFile(exe); string(b) != "old" || len(quit) != 0 {
			t.Errorf("replaced by one that doesn't work")
		}
	}
}
