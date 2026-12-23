package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFindPlace(t *testing.T) {
	for _, tc := range []struct{ goos, exe, kind, target string }{
		{"darwin", "/Applications/k8s-buddy.app/Contents/MacOS/k8s-buddy", "app", "/Applications/k8s-buddy.app"},
		{"darwin", "/Volumes/k8s-buddy/k8s-buddy.app/Contents/MacOS/k8s-buddy", "", ""}, // still on the disk image
		{"darwin", "/private/var/folders/x/AppTranslocation/1/d/k8s-buddy.app/Contents/MacOS/k8s-buddy", "", ""},
		{"darwin", "/Users/sam/src/k8s-buddy/bin/k8s-buddy", "", ""},
		{"linux", "/home/sam/bin/k8s-buddy", "exe", "/home/sam/bin/k8s-buddy"},
		{"plan9", "/bin/k8s-buddy", "", ""},
	} {
		p, err := findPlace(tc.goos, tc.exe, "")
		if p.kind != tc.kind || p.target != tc.target || (err != nil) != (tc.kind == "") {
			t.Errorf("%s %s: %+v, %v", tc.goos, tc.exe, p, err)
		}
	}
}

func TestPlaceFile(t *testing.T) {
	for _, tc := range []struct{ kind, goos, goarch, want string }{
		{"msi", "windows", "amd64", "k8s-buddy-1.2.3-windows-x64.msi"},
		{"msi", "windows", "arm64", "k8s-buddy-1.2.3-windows-arm64.msi"},
		{"exe", "windows", "amd64", "k8s-buddy-1.2.3-windows-amd64.zip"},
		{"app", "darwin", "arm64", "k8s-buddy-1.2.3-macos-universal.zip"},
		{"exe", "linux", "arm64", "k8s-buddy-1.2.3-linux-arm64.tar.gz"},
		{"", "linux", "amd64", ""},
	} {
		if got := (place{kind: tc.kind}).file("1.2.3", tc.goos, tc.goarch); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}

func TestRestartArgs(t *testing.T) {
	got := restartArgs([]string{"-open", "--headless", "--data-dir", "/tmp/a b", "--open=true"})
	if want := []string{"--open", "--headless", "--data-dir", "/tmp/a b"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func tarball(t *testing.T, script string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, f := range []struct{ name, body string }{{"k8s-buddy-0.1.17-linux-amd64/README.md", "hi"}, {"k8s-buddy-0.1.17-linux-amd64/k8s-buddy", script}} {
		if err := w.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

// github is a release with one Linux file.
func github(t *testing.T, file []byte, digest string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".tar.gz") {
			_, _ = w.Write(file)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v0.1.17", "assets": []map[string]any{{
			"name": "k8s-buddy-0.1.17-linux-amd64.tar.gz", "size": len(file), "digest": digest,
			"browser_download_url": srv.URL + "/k8s-buddy-0.1.17-linux-amd64.tar.gz"}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sum(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }

// installer is a k8s-buddy 0.1.16 unpacked in a folder of its own that has seen 0.1.17.
func installer(t *testing.T, srv *httptest.Server) (*Checker, string, chan struct{}) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "k8s-buddy")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	quit := make(chan struct{}, 1)
	c := checker(srv.URL, "0.1.16", "linux", "amd64")
	c.assets = srv.URL + "/"
	c.files = srv.Client()
	c.dataDir, c.log = t.TempDir(), slog.New(slog.DiscardHandler)
	c.quit = func() { quit <- struct{}{} }
	c.place = place{kind: "exe", exe: exe, target: exe}
	c.check(context.Background())
	return c, exe, quit
}

func waitFailed(t *testing.T, c *Checker) string {
	t.Helper()
	for range 400 {
		if st := c.Status(); st.Install.State == "" {
			return st.Install.Error
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("still busy: %+v", c.Status().Install)
	return ""
}

func TestInstallRefusesABadDownload(t *testing.T) {
	good := tarball(t, "#!/bin/sh\necho k8s-buddy 0.1.17\n")
	c, exe, quit := installer(t, github(t, good, sum([]byte("something else"))))
	if !c.Status().CanInstall {
		t.Fatalf("%+v", c.Status())
	}
	if err := c.Install(); err != nil {
		t.Fatal(err)
	}
	if why := waitFailed(t, c); !strings.Contains(why, "checksum") {
		t.Fatalf("error = %q", why)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("the program was changed: %q", b)
	}
	if _, err := os.Stat(c.workDir()); !os.IsNotExist(err) {
		t.Fatal("the download was left behind")
	}
	if len(quit) != 0 {
		t.Fatal("it quit")
	}
}

func TestInstallIsOnlyOfferedWhenItCanWork(t *testing.T) {
	good := tarball(t, "x")
	c, _, _ := installer(t, github(t, good, "")) // no checksum
	if st := c.Status(); st.CanInstall || st.WhyNot == "" || st.Download == "" {
		t.Fatalf("%+v", st)
	}
	if c.Install() == nil {
		t.Fatal("installed a file without a checksum")
	}
	srv := github(t, good, sum(good))
	c, _, _ = installer(t, srv)
	c.assets = "https://github.com/dlebee/k8s-buddy/releases/download/" // the link leads elsewhere
	c.etag = ""
	c.check(context.Background())
	if st := c.Status(); st.CanInstall || st.Download != "" {
		t.Fatalf("%+v", st)
	}
	c, _, _ = installer(t, srv)
	c.enabled = func() bool { return false }
	if c.Install() == nil {
		t.Fatal("installed with checks turned off")
	}
	c, _, _ = installer(t, srv)
	c.current = "0.1.17"
	c.etag = ""
	c.check(context.Background())
	if c.Install() == nil {
		t.Fatal("installed the version it already is")
	}
	c, _, _ = installer(t, srv)
	c.st.Install.State = downloading
	if c.Install() == nil {
		t.Fatal("started a second update during the first")
	}
}

func TestUnpackProgramFromZip(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "a.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, n := range []string{"../k8s-buddy.exe", "README.md", "k8s-buddy.exe"} {
		w, _ := z.Create(n)
		_, _ = w.Write([]byte(n))
	}
	z.Close()
	f.Close()
	out, err := unpackProgram(archive, dir, "windows")
	if err != nil || out != filepath.Join(dir, "k8s-buddy.exe") {
		t.Fatalf("%q, %v", out, err)
	}
	if b, _ := os.ReadFile(out); string(b) != "k8s-buddy.exe" {
		t.Fatalf("%q", b)
	}
}

func TestReplaceProgramAndUndo(t *testing.T) {
	dir := t.TempDir()
	target, fresh := filepath.Join(dir, "k8s-buddy"), filepath.Join(t.TempDir(), "new")
	for p, body := range map[string]string{target: "old", fresh: "new", target + ".old": "older"} {
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	undo, err := replaceProgram(fresh, target, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("%q", b)
	}
	undo()
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Fatalf("after undo: %q", b)
	}
}

func TestSwapAppAndUndo(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(p, "Contents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "Contents", "v"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	app, fresh, old := mk("k8s-buddy.app"), mk("fresh.app"), filepath.Join(dir, "old.app")
	is := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(app, "Contents", "v")); string(b) != want {
			t.Fatalf("app is %q, want %q", b, want)
		}
	}
	undo, err := swapApp(fresh, app, old)
	if err != nil {
		t.Fatal(err)
	}
	is("fresh.app")
	undo()
	is("k8s-buddy.app")
	if _, err := swapApp(filepath.Join(dir, "missing.app"), app, old); err == nil {
		t.Fatal("swapped in nothing")
	}
	is("k8s-buddy.app")
}

func TestFinished(t *testing.T) {
	for _, tc := range []struct {
		r           result
		from, error string
	}{
		{result{From: "0.1.15", To: "0.1.16"}, "0.1.15", ""},
		{result{From: "0.1.16", To: "0.1.17", Error: "the installation was cancelled"}, "", "the installation was cancelled"},
		{result{From: "0.1.16", To: "0.1.17"}, "", "0.1.17 was installed, but this is still 0.1.16"},
	} {
		dir := t.TempDir()
		tc.r.At = time.Now()
		if err := writeResult(dir, tc.r); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "update"), 0o700); err != nil {
			t.Fatal(err)
		}
		for start := range 2 { // only the first start after the update says so
			c := New("0.1.16", func() bool { return true }, nil)
			c.AllowInstall(dir, func() {}, slog.New(slog.DiscardHandler))
			st := c.Status()
			if start == 1 {
				tc.from, tc.error = "", ""
			}
			if st.UpdatedFrom != tc.from || st.Install.Error != tc.error {
				t.Errorf("start %d after %+v: %+v", start, tc.r, st)
			}
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

func TestDownloadsStayOnHTTPS(t *testing.T) {
	plain, _ := http.NewRequest(http.MethodGet, "http://example.com/a", nil)
	safe, _ := http.NewRequest(http.MethodGet, "https://example.com/a", nil)
	if httpsOnly(plain, nil) == nil || httpsOnly(safe, nil) != nil {
		t.Fatal("wrong redirect rule")
	}
}
