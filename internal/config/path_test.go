package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("BUDDY_DIR", filepath.Join(home, "kube"))
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"~", home},
		{"~/.kube/config", filepath.Join(home, ".kube", "config")},
		{" ~/.kube/config ", filepath.Join(home, ".kube", "config")},
		{"$HOME/.kube/config", filepath.Join(home, ".kube", "config")},
		{"${HOME}/.kube/config", filepath.Join(home, ".kube", "config")},
		{"$BUDDY_DIR/config", filepath.Join(home, "kube", "config")},
		{"~/a/../b/./config", filepath.Join(home, "b", "config")},
		{"/etc/buddy-demo/config", filepath.Clean("/etc/buddy-demo/config")},
		{"relative/config", filepath.Clean("relative/config")},
		{"~other/config", filepath.Clean("~other/config")}, // another user's home isn't looked up
		{"/x/$BUDDY_NOT_SET_ANYWHERE/config", filepath.Clean("/x/$BUDDY_NOT_SET_ANYWHERE/config")},
		{"/x/${BUDDY_NOT_SET_ANYWHERE}/config", filepath.Clean("/x/${BUDDY_NOT_SET_ANYWHERE}/config")},
		{"/x/${BUDDY_NOT_SET_ANYWHERE}suffix", filepath.Clean("/x/${BUDDY_NOT_SET_ANYWHERE}suffix")},
		{"/x/$Recycle.Bin/config", filepath.Clean("/x/$Recycle.Bin/config")}, // a folder named with $
		{"/x/$1/a$/config", filepath.Clean("/x/$1/a$/config")},
	}
	for _, c := range cases {
		if got := ExpandPath(c.in); got != c.want {
			t.Errorf("ExpandPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// Expanding a resolved path again changes nothing (settings are normalized on every load and save).
	for _, c := range cases {
		if once := ExpandPath(c.in); ExpandPath(once) != once {
			t.Errorf("ExpandPath not stable for %q: %q then %q", c.in, once, ExpandPath(once))
		}
	}
}

func TestNormalizeExpandsKubeconfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *Settings) { s.Kubeconfig = "~/.kube/buddy-demo" }); err != nil {
		t.Fatal(err)
	}
	if got, want := st.Get().Kubeconfig, filepath.Join(home, ".kube", "buddy-demo"); got != want {
		t.Fatalf("saved kubeconfig = %q, want %q", got, want)
	}
	// A settings file written by hand (or by an older version) is expanded when it's read.
	if err := os.WriteFile(st.path(), []byte(`{"kubeconfig": "$HOME/.kube/buddy-demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := reopened.Get().Kubeconfig, filepath.Join(home, ".kube", "buddy-demo"); got != want {
		t.Fatalf("reopened kubeconfig = %q, want %q", got, want)
	}
}
