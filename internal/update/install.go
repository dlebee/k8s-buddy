package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dlebee/k8s-buddy/internal/proc"
)

// Installing happens only when the user presses "Update now". The file for this computer is
// downloaded from the GitHub release, checked (its SHA-256, and on macOS and Windows who signed it),
// put in place of the running one, and k8s-buddy starts again. Anything that can't be done safely
// leaves the running version alone, and the Download button is still there.

// Install says how far an update the user asked for is.
type Install struct {
	State string `json:"state,omitempty"` // "", or one of the states below
	Done  int64  `json:"done,omitempty"`  // bytes downloaded
	Size  int64  `json:"size,omitempty"`
	Error string `json:"error,omitempty"` // why the last try ended
}

const (
	downloading = "downloading"
	checking    = "checking"
	installing  = "installing"
	restarting  = "restarting"
)

const (
	maxDownload = 500 << 20
	maxTime     = 30 * time.Minute
	restartWait = 700 * time.Millisecond // lets the page show that it restarts
)

// place is what an update replaces.
type place struct {
	kind   string // "msi", "exe" (a program unpacked from the zip or tarball) or "app" (a macOS bundle)
	exe    string // the program to start again
	target string // the file or bundle that is replaced
}

// findPlace works out how this k8s-buddy was installed. programFiles is Windows' folder for programs.
func findPlace(goos, exe, programFiles string) (place, error) {
	switch goos {
	case "windows":
		// The installer always uses this folder, for every user of the computer.
		if programFiles != "" && strings.EqualFold(filepath.Dir(exe), filepath.Join(programFiles, "k8s-buddy")) {
			return place{kind: "msi", exe: exe, target: exe}, nil
		}
		return place{kind: "exe", exe: exe, target: exe}, nil
	case "darwin":
		i := strings.LastIndex(exe, ".app/Contents/MacOS/")
		if i < 0 {
			return place{}, errors.New("this k8s-buddy doesn't run from its app")
		}
		app := exe[:i+len(".app")]
		if strings.HasPrefix(app, "/Volumes/") || strings.Contains(app, "/AppTranslocation/") {
			return place{}, errors.New("move k8s-buddy to Applications first, so it can replace itself")
		}
		return place{kind: "app", exe: exe, target: app}, nil
	case "linux":
		return place{kind: "exe", exe: exe, target: exe}, nil
	}
	return place{}, errors.New("k8s-buddy can't replace itself on this system")
}

// file is the release file that updates this place.
func (p place) file(version, goos, goarch string) string {
	name := "k8s-buddy-" + version
	switch {
	case p.kind == "msi" && goarch == "arm64":
		return name + "-windows-arm64.msi"
	case p.kind == "msi":
		return name + "-windows-x64.msi"
	case p.kind == "app":
		return name + "-macos-universal.zip"
	case p.kind == "exe" && goos == "windows":
		return name + "-windows-" + goarch + ".zip"
	case p.kind == "exe":
		return name + "-linux-" + goarch + ".tar.gz"
	}
	return ""
}

// canWrite tries to make a file next to what is replaced. The Windows installer asks for
// permission itself.
func (p place) canWrite() error {
	if p.kind == "msi" {
		return nil
	}
	dir := filepath.Dir(p.target)
	f, err := os.CreateTemp(dir, ".k8s-buddy-*")
	if err != nil {
		return fmt.Errorf("k8s-buddy may not change %s", dir)
	}
	f.Close()
	return os.Remove(f.Name())
}

// result is what an update leaves for the k8s-buddy that starts after it.
type result struct {
	From  string    `json:"from"`
	To    string    `json:"to"`
	At    time.Time `json:"at"`
	Error string    `json:"error,omitempty"`
}

const resultName = "update-result.json"

func writeResult(dataDir string, r result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dataDir, resultName), b, 0o600)
}

// AllowInstall lets the user update from the app. quit ends k8s-buddy, which then starts again as
// the new version. Call it once, before Run.
func (c *Checker) AllowInstall(dataDir string, quit func(), log *slog.Logger) {
	c.dataDir, c.quit, c.log = dataDir, quit, log
	if !IsRelease(c.current) {
		return // never offered an update either
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err == nil {
		programFiles := os.Getenv("ProgramW6432")
		if programFiles == "" {
			programFiles = os.Getenv("ProgramFiles")
		}
		c.place, err = findPlace(c.goos, exe, programFiles)
	}
	if err == nil {
		err = c.place.canWrite()
	}
	c.placeErr = err
	c.finished()
}

func (c *Checker) workDir() string { return filepath.Join(c.dataDir, "update") }

// finished reads how the last update went and removes what it left.
func (c *Checker) finished() {
	_ = os.RemoveAll(c.workDir())
	path := filepath.Join(c.dataDir, resultName)
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var r result
	if json.Unmarshal(b, &r) != nil {
		return
	}
	if r.Error == "" && r.To != c.current {
		r.Error = fmt.Sprintf("%s was installed, but this is still %s", r.To, c.current)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.st.FinishedAt = r.At
	if r.Error != "" {
		c.st.Install.Error = r.Error
		c.log.Warn("the update was not installed", "version", r.To, "why", r.Error)
		return
	}
	c.st.UpdatedFrom = r.From
	c.log.Info("updated", "from", r.From, "to", r.To)
}

// Install downloads and installs the release the last check found. It returns at once; Status says
// how it goes.
func (c *Checker) Install() error {
	st := c.Status()
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.st.Install.State != "":
		return errors.New("an update is already being installed")
	case !st.Available:
		return errors.New("there is no newer version to install")
	case !st.CanInstall:
		return errors.New(st.WhyNot)
	}
	c.st.Install = Install{State: downloading, Size: c.pick.Size}
	version, a := c.st.Latest, c.pick
	go func() {
		c.notify()
		if err := c.install(version, a); err != nil {
			c.log.Warn("the update was not installed", "version", version, "why", err)
			_ = os.RemoveAll(c.workDir())
			_ = os.Remove(filepath.Join(c.dataDir, resultName))
			c.set(func(s *Status) { s.Install = Install{Error: err.Error()} })
		}
	}()
	return nil
}

func (c *Checker) state(s string) { c.set(func(st *Status) { st.Install.State = s }) }

func (c *Checker) install(version string, a asset) error {
	ctx, cancel := context.WithTimeout(context.Background(), maxTime)
	defer cancel()
	work := c.workDir()
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	c.log.Info("downloading an update", "file", a.Name)
	file := filepath.Join(work, a.Name)
	if err := c.download(ctx, a, file); err != nil {
		return err
	}
	c.state(checking)
	up := upgrade{From: c.current, To: version, DataDir: c.dataDir, File: file, SHA256: a.sha256(), place: c.place,
		Args: restartArgs(os.Args[1:])}
	up.Dir, _ = os.Getwd()

	var replace func() (undo func(), err error)
	switch c.place.kind {
	case "msi":
		if err := verifySigner(ctx, file); err != nil {
			return err
		}
		// The installer runs after k8s-buddy has quit: it can't replace a running program.
		replace = func() (func(), error) { return func() {}, nil }
	case "exe":
		fresh, err := unpackProgram(file, work, c.goos)
		if err != nil {
			return err
		}
		if c.goos == "windows" {
			if err := verifySigner(ctx, fresh); err != nil {
				return err
			}
		}
		if err := saysVersion(ctx, fresh, version); err != nil {
			return err
		}
		replace = func() (func(), error) { return replaceProgram(fresh, c.place.target, c.goos) }
	case "app":
		// Next to the app, so that swapping them is only a rename.
		near, err := os.MkdirTemp(filepath.Dir(c.place.target), ".k8s-buddy-update-")
		if err != nil {
			return fmt.Errorf("k8s-buddy may not change %s", filepath.Dir(c.place.target))
		}
		up.Leftover = near
		done := false
		defer func() {
			if !done {
				_ = os.RemoveAll(near)
			}
		}()
		fresh, err := unpackApp(ctx, file, near)
		if err != nil {
			return err
		}
		if err := verifySigner(ctx, fresh); err != nil {
			return err
		}
		if err := saysVersion(ctx, filepath.Join(fresh, "Contents", "MacOS", "k8s-buddy"), version); err != nil {
			return err
		}
		replace = func() (func(), error) {
			undo, err := swapApp(fresh, c.place.target, filepath.Join(near, "old.app"))
			done = err == nil
			return func() { undo(); done = false }, err
		}
	}

	c.state(installing)
	undo, err := replace()
	if err != nil {
		return err
	}
	if up.kind != "msi" { // the helper that runs the installer writes this itself
		if err := writeResult(c.dataDir, result{From: up.From, To: up.To, At: time.Now()}); err != nil {
			undo()
			return err
		}
	}
	// Waits for this process to end, then starts the new version.
	if err := up.startHelper(); err != nil {
		undo()
		return fmt.Errorf("couldn't prepare the restart: %w", err)
	}
	c.log.Info("restarting to update", "to", version)
	c.state(restarting)
	time.Sleep(restartWait)
	c.quit()
	return nil
}

// upgrade is everything the helper needs once k8s-buddy has quit.
type upgrade struct {
	place
	From, To string
	DataDir  string
	File     string // the download
	SHA256   string
	Args     []string // what k8s-buddy was started with
	Dir      string
	Leftover string // removed when k8s-buddy has quit
}

// restartArgs starts the new version like this one, and opens the overview: the user was looking
// at a window when they pressed the button.
func restartArgs(args []string) []string {
	out := []string{"--open"}
	for _, a := range args {
		if n := strings.TrimLeft(a, "-"); n != a && (n == "open" || strings.HasPrefix(n, "open=")) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func (c *Checker) download(ctx context.Context, a asset, to string) error {
	want := a.sha256()
	if want == "" {
		return errors.New("GitHub has no checksum for this file")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "k8s-buddy/"+c.current)
	resp, err := c.files.Do(req)
	if err != nil {
		return errors.New("couldn't download it from GitHub")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub answered %s for the download", resp.Status)
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum, progress{c}), io.LimitReader(resp.Body, maxDownload+1))
	if cerr := f.Close(); err == nil && cerr != nil {
		return cerr
	}
	switch {
	case err != nil:
		return errors.New("the download was interrupted")
	case n > maxDownload:
		return errors.New("the download is larger than it should be")
	case hex.EncodeToString(sum.Sum(nil)) != want:
		return errors.New("the download is damaged: its checksum doesn't match the one on GitHub")
	}
	return nil
}

// progress counts downloaded bytes. Pages ask for it, so it isn't announced to every one of them.
type progress struct{ c *Checker }

func (p progress) Write(b []byte) (int, error) {
	p.c.mu.Lock()
	p.c.st.Install.Done += int64(len(b))
	p.c.mu.Unlock()
	return len(b), nil
}

// unpackProgram takes only the program out of the release's zip or tarball.
func unpackProgram(archive, dir, goos string) (string, error) {
	name := "k8s-buddy"
	if goos == "windows" {
		name += ".exe"
		z, err := zip.OpenReader(archive)
		if err != nil {
			return "", err
		}
		defer z.Close()
		for _, f := range z.File {
			if f.Name != name {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return "", err
			}
			defer r.Close()
			return saveProgram(r, filepath.Join(dir, name))
		}
		return "", errors.New("the download has no k8s-buddy in it")
	}
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	for t := tar.NewReader(gz); ; {
		h, err := t.Next()
		if err == io.EOF {
			return "", errors.New("the download has no k8s-buddy in it")
		}
		if err != nil {
			return "", err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == name {
			return saveProgram(t, filepath.Join(dir, name))
		}
	}
}

func saveProgram(r io.Reader, to string) (string, error) {
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxDownload+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxDownload {
		err = errors.New("the program in the download is larger than it should be")
	}
	return to, err
}

// saysVersion runs the new program once. One that can't start here (a missing library, say) must
// not replace the one that does.
func saysVersion(ctx context.Context, exe, version string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute) // a virus scanner may look at it first
	defer cancel()
	out, err := proc.Background(exec.CommandContext(ctx, exe, "-version")).Output()
	if err != nil {
		return fmt.Errorf("the new version doesn't start on this computer: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != "k8s-buddy "+version {
		return fmt.Errorf("the download says it is %q, not %s", got, version)
	}
	return nil
}

// replaceProgram puts fresh in place of target. undo brings the old one back.
func replaceProgram(fresh, target, goos string) (undo func(), err error) {
	mode := os.FileMode(0o755)
	if st, err := os.Stat(target); err == nil {
		mode = st.Mode().Perm()
	}
	// Copied next to it first: the data folder may be on another disk.
	next, old := target+".new", target+".old"
	defer os.Remove(next)
	src, err := os.Open(fresh)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	dst, err := os.OpenFile(next, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(next, mode) // whatever the umask is
	}
	if err != nil {
		return nil, err
	}
	// Windows lets a running program be renamed, but not overwritten.
	_ = os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		return nil, err
	}
	undo = func() { _ = os.Remove(target); _ = os.Rename(old, target) }
	if err := os.Rename(next, target); err != nil {
		undo()
		return nil, err
	}
	return undo, nil
}

// swapApp puts the fresh bundle in place of target and keeps the old one at old.
func swapApp(fresh, target, old string) (undo func(), err error) {
	if err := os.Rename(target, old); err != nil {
		return func() {}, fmt.Errorf("couldn't replace %s: %w", target, err)
	}
	undo = func() { _ = os.RemoveAll(target); _ = os.Rename(old, target) }
	if err := os.Rename(fresh, target); err != nil {
		undo()
		return func() {}, fmt.Errorf("couldn't replace %s: %w", target, err)
	}
	return undo, nil
}
