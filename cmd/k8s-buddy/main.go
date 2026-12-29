package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/dlebee/k8s-buddy/internal/history"
	"github.com/dlebee/k8s-buddy/internal/logstore"
	"github.com/dlebee/k8s-buddy/internal/proc"
	stdlog "log"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/klog/v2"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/monitor"
	"github.com/dlebee/k8s-buddy/internal/server"
	"github.com/dlebee/k8s-buddy/internal/ui"
	"github.com/dlebee/k8s-buddy/internal/update"
)

// version is set at build time with -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	headless := flag.Bool("headless", false, "no native UI; print the overview URL instead (on Windows: add --open to open it in the browser)")
	kubeconfig := flag.String("kubeconfig", "", "kubeconfig path (overrides settings, $KUBECONFIG and ~/.kube/config)")
	dataDir := flag.String("data-dir", "", "settings/history directory (default: OS config dir)/k8s-buddy")
	verbose := flag.Bool("v", false, "debug logging")
	openOverview := flag.Bool("open", false, "open the overview once running (or in the already running instance)")
	if update.FinishUpdate(os.Args[1:]) { // the helper that installs an update, not the app
		return
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("k8s-buddy", version)
		return
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	out := logOutput(*dataDir)
	log := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level}))
	stdlog.SetOutput(out) // libraries that use the standard logger (WebView2's) land there too
	// client-go is chatty about watch errors; we surface those per cluster in the UI instead.
	klog.SetLogger(logr.Discard())
	// Windows: kubeconfig exec plugins (kubelogin, which may run az) are started by client-go,
	// not by us. Without a console of our own each of them would open a visible window.
	if how, err := proc.ShareHiddenConsole(); err != nil {
		log.Warn("hidden console for helper programs", "err", err)
	} else {
		log.Debug("hidden console for helper programs", "how", how)
		hiddenConsole = how != "existing console" && how != "not needed"
	}

	if err := run(log, *headless, *openOverview, *kubeconfig, *dataDir); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// hiddenConsole is true when this process made itself a console without a window (the Windows
// app) for its helper programs to share.
var hiddenConsole bool

// quitsOn reports whether signal s ends the app. On a hidden console nobody can press Ctrl+C:
// an interrupt there comes from a helper program (az, kubelogin, kubectl) that sent Ctrl+C to
// everything on its console, which now includes k8s-buddy, and must not quit it. Windows closing
// the session still does (SIGTERM).
func quitsOn(s os.Signal, hiddenConsole bool) bool {
	return !(hiddenConsole && s == os.Interrupt)
}

func run(log *slog.Logger, headless, openOverview bool, kubeconfig, dataDir string) error {
	privateFiles()
	inheritLoginShellPath(log)

	if dataDir == "" {
		d, err := config.Dir()
		if err != nil {
			return err
		}
		dataDir = d
	}
	if url, ok := runningInstance(dataDir); ok {
		log.Info("k8s-buddy is already running")
		if openOverview {
			// The running instance opens its own window (or a one-time browser link): the URL in
			// instance.json carries the token and must not end up in browser history.
			return askToShowOverview(url)
		}
		return nil
	}
	settings, err := config.Open(dataDir)
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	monitor.SetDataDir(dataDir)
	if kubeconfig != "" {
		if err := settings.Update(func(s *config.Settings) { s.Kubeconfig = kubeconfig }); err != nil {
			return err
		}
	}

	historyPath := filepath.Join(dataDir, "history.json")
	store := alert.NewStore()
	if err := store.Load(historyPath); err != nil {
		log.Warn("could not load alert history, starting fresh", "err", err)
	}
	var applying sync.Mutex
	// Always the settings as they are now: when two changes overlap, the older one can get here last.
	applySettings := func() {
		applying.Lock()
		defer applying.Unlock()
		s := settings.Get()
		store.Configure(
			[]alert.Filter{
				alert.ExcludeClusters(s.ExcludedContexts),
				alert.IgnoreNamespaces(s.IgnoredNamespaces),
				alert.Mute(s.MutedKeys),
			},
			s.HistorySize, time.Duration(s.SnoozeHours)*time.Hour, alert.Severity(s.NudgeLevel),
		)
		store.PurgeClusters(s.ExcludedContexts)
	}
	applySettings()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := monitor.NewManager(settings, store, log)
	srv := server.New(store, settings, mgr)
	// Asks GitHub for the latest release once an hour (release builds only, unless turned off).
	updates := update.New(version, func() bool { return settings.Get().UpdateCheck != "off" }, store.Touch)
	srv.SetUpdates(updates)
	ln, err := srv.Listen()
	if err != nil {
		return err
	}
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = httpSrv.Serve(ln) }()
	srv.StartMCP() // only listens when turned on in Settings
	releaseInstance := claimInstance(dataDir, srv.URL("overview"))

	// hist is the usage history once opened. Quitting writes out its buffered readings here: on
	// macOS the app process ends inside the quit callback, so deferred cleanup would never run.
	var hist atomic.Pointer[history.Store]
	var logs atomic.Pointer[logstore.Store]
	quit := func() {
		releaseInstance()
		srv.StopForwards()
		srv.StopMCP()
		cancel()
		if h := hist.Swap(nil); h != nil {
			if err := h.Close(); err != nil {
				log.Warn("usage history close", "err", err)
			}
		}
		if l := logs.Swap(nil); l != nil {
			_ = l.Close()
		}
		if err := store.Save(historyPath); err != nil {
			log.Warn("save history", "err", err)
		}
	}
	initial := settings.Get()
	driver := ui.New(ui.Options{
		CharacterURL:       srv.URL("character"),
		PanelURL:           srv.URL("panel"),
		OverviewURL:        srv.URL("overview"),
		BrowserOverviewURL: func() string { return srv.BrowserURL("overview") },
		ShowCharacter:      initial.ShowCharacter,
		CharacterScale:     config.BuddyScales[initial.BuddySize],
		Inspectable:        version == "dev",
		OnQuit:             quit,
		OnCharacterVisible: func(v bool) {
			_ = settings.Update(func(s *config.Settings) { s.ShowCharacter = v })
		},
		DataDir: dataDir,
		Log:     log,
	}, headless)
	updates.AllowInstall(dataDir, driver.Quit, log)
	srv.SetActions(driver)
	driver.SetAppSwitcher(initial.AppSwitcher)
	driver.SetCharacterSize(config.BuddyScales[initial.BuddySize])
	driver.SetDisplaySize(initial.DisplaySize)

	var lastShow, lastUpdateCheck atomic.Bool
	lastShow.Store(initial.ShowCharacter)
	lastUpdateCheck.Store(initial.UpdateCheck != "off")
	settings.OnChange(func(s config.Settings) {
		applySettings()
		if on := s.UpdateCheck != "off"; lastUpdateCheck.Swap(on) != on && on {
			updates.CheckNow()
		}
		if lastShow.Swap(s.ShowCharacter) != s.ShowCharacter {
			driver.SetCharacterVisible(s.ShowCharacter)
		}
		driver.SetAppSwitcher(s.AppSwitcher)
		driver.SetCharacterSize(config.BuddyScales[s.BuddySize])
		driver.SetDisplaySize(s.DisplaySize)
	})

	go mgr.Run(ctx)
	go updates.Run(ctx)
	// Usage history lives in a local SQLite file next to the settings; it never leaves the machine.
	// usage.db held the first (5-minute, uncompressed) format: replaced, not migrated.
	for _, old := range []string{"usage.db", "usage.db-wal", "usage.db-shm"} {
		_ = os.Remove(filepath.Join(dataDir, old))
	}
	if h, err := history.Open(filepath.Join(dataDir, "usage-v2.db")); err != nil {
		log.Warn("usage history unavailable", "err", err)
	} else {
		_ = os.Chmod(filepath.Join(dataDir, "usage-v2.db"), 0o600)
		hist.Store(h)
		go mgr.RunRecorder(ctx, h)
		defer func() {
			if h := hist.Swap(nil); h != nil {
				_ = h.Close()
			}
		}()
	}
	// Collected logs (Settings → Log collection, off unless turned on) stay in a local file too.
	if l, err := logstore.Open(filepath.Join(dataDir, "logs.db")); err != nil {
		log.Warn("log collection unavailable", "err", err)
	} else {
		logs.Store(l)
		go mgr.RunLogCollector(ctx, l)
		defer func() {
			if l := logs.Swap(nil); l != nil {
				_ = l.Close()
			}
		}()
	}
	go store.Maintain(ctx, historyPath, func(err error) { log.Warn("save history", "err", err) })
	go updateTray(ctx, store, mgr, driver, srv.PairPending)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		for s := range sig {
			if !quitsOn(s, hiddenConsole) {
				log.Info("ignored a Ctrl+C sent by a helper program on the hidden console")
				continue
			}
			log.Info("quitting", "signal", s.String())
			driver.Quit()
			return
		}
	}()

	if openOverview {
		go func() {
			time.Sleep(300 * time.Millisecond)
			driver.ShowOverview("")
		}()
	}
	// The overview URL carries the API token, so it is only printed where it's needed (headless).
	log.Info("k8s-buddy started", "version", version, "data", dataDir)
	driver.Run()
	return nil
}

// updateTray keeps the menu bar count current. An app waiting to pair (pairPending) counts like an
// open alert, so the request is noticed from the menu bar too.
func updateTray(ctx context.Context, store *alert.Store, mgr *monitor.Manager, d ui.Driver, pairPending func() bool) {
	ch, unsub := store.Subscribe()
	defer unsub()
	last := ""
	refresh := func() {
		s := store.Summary()
		if pairPending() {
			s.Nudgeable++
			s.Pending++
		}
		title := "⎈"
		if s.Nudgeable > 0 {
			title = fmt.Sprintf("⎈ %d", s.Nudgeable)
		}
		tip := fmt.Sprintf("k8s-buddy · %d open alert(s) on %d cluster(s)", s.Pending, s.Clusters)
		if az := mgr.AzureStatus(); az.Needed {
			title = "⎈ sign in"
			tip = fmt.Sprintf("k8s-buddy · Azure sign-in expired, %d cluster(s) waiting", len(az.Clusters))
		}
		if title+tip != last {
			last = title + tip
			d.SetTray(title, tip)
		}
	}
	refresh()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			refresh()
		case <-t.C:
			refresh()
		}
	}
}

// GUI apps launched from Finder get a minimal PATH, which breaks kubeconfig exec plugins
// (aws, gke-gcloud-auth-plugin, kubelogin, ...). Borrow the user's login shell PATH.
func inheritLoginShellPath(log *slog.Logger) {
	if runtime.GOOS == "windows" {
		return
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, shell, "-l", "-c", `printf %s "$PATH"`).Output()
	extra := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if err == nil {
		extra = append(strings.Split(strings.TrimSpace(string(out)), ":"), extra...)
	} else {
		log.Debug("login shell PATH", "err", err)
	}
	seen := map[string]bool{}
	var merged []string
	for _, p := range append(filepath.SplitList(os.Getenv("PATH")), extra...) {
		if p != "" && !seen[p] {
			seen[p] = true
			merged = append(merged, p)
		}
	}
	_ = os.Setenv("PATH", strings.Join(merged, string(os.PathListSeparator)))
}
