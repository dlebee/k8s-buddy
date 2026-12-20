package monitor

import (
	"context"
	"github.com/dlebee/k8s-buddy/internal/history"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/kube"
	"github.com/dlebee/k8s-buddy/internal/logstore"
)

const reloadEvery = 30 * time.Second

type running struct {
	c           *cluster
	cancel      context.CancelFunc
	fingerprint string
}

// Manager keeps one cluster monitor per non-excluded kubeconfig context.
type Manager struct {
	settings *config.Store
	store    *alert.Store
	log      *slog.Logger

	mu       sync.Mutex
	ctx      context.Context
	contexts []kube.Context
	loadErr  string
	running  map[string]*running
	kick     chan struct{}
	waiters  []chan struct{} // ReloadNow callers waiting for the next reconcile to finish
	doc      doctor
	az       azureState
	hist     *history.Store
	logs     *logstore.Store
	started  time.Time
}

func NewManager(settings *config.Store, store *alert.Store, log *slog.Logger) *Manager {
	m := &Manager{settings: settings, store: store, log: log, running: map[string]*running{}, kick: make(chan struct{}, 1), started: time.Now()}
	settings.OnChange(func(config.Settings) { m.Reload() })
	if dataDir != "" {
		m.doc.file = filepath.Join(dataDir, "doctor.json")
		m.loadDoctor()
	}
	return m
}

func (m *Manager) Reload() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// ReloadResult is what an immediate kubeconfig reload found.
type ReloadResult struct {
	Contexts int      `json:"contexts"`
	Added    []string `json:"added"`   // contexts that weren't loaded before
	Removed  []string `json:"removed"` // contexts that are gone
	Error    string   `json:"error,omitempty"`
}

// ReloadNow re-reads the kubeconfig right away (instead of at the next 30-second check) and waits
// for it to be applied.
func (m *Manager) ReloadNow(ctx context.Context) (ReloadResult, error) {
	names := func() map[string]bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		out := make(map[string]bool, len(m.contexts))
		for _, c := range m.contexts {
			out[c.Name] = true
		}
		return out
	}
	before := names()
	w := make(chan struct{})
	m.mu.Lock()
	m.waiters = append(m.waiters, w)
	m.mu.Unlock()
	m.Reload()
	select {
	case <-w:
	case <-ctx.Done():
		return ReloadResult{}, ctx.Err()
	}
	after := names()
	res := ReloadResult{Contexts: len(after), Added: []string{}, Removed: []string{}}
	for n := range after {
		if !before[n] {
			res.Added = append(res.Added, n)
		}
	}
	for n := range before {
		if !after[n] {
			res.Removed = append(res.Removed, n)
		}
	}
	slices.Sort(res.Added)
	slices.Sort(res.Removed)
	m.mu.Lock()
	res.Error = m.loadErr
	m.mu.Unlock()
	return res, nil
}

func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	go m.doctorLoop(ctx)
	t := time.NewTicker(reloadEvery)
	defer t.Stop()
	for {
		// Only callers already waiting when this reconcile starts are answered by it: one that
		// started earlier may have read the kubeconfig before their change.
		m.mu.Lock()
		waiting := m.waiters
		m.waiters = nil
		m.mu.Unlock()
		m.reconcile()
		for _, w := range waiting {
			close(w)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.kick:
		}
	}
}

func (m *Manager) reconcile() {
	s := m.settings.Get()
	kc, contexts, err := kube.Load(s.Kubeconfig)
	if err == nil {
		m.rememberContexts(contexts)
		s = m.settings.Get()
		m.retainAlerts(s, contexts)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.loadErr = err.Error()
		m.log.Warn("load kubeconfig", "err", err)
		return
	}
	m.loadErr = ""
	m.contexts = contexts

	now := time.Now()
	present := map[string]kube.Context{}
	want := map[string]kube.Context{}
	for _, c := range contexts {
		present[c.Name] = c
		if !s.IsExcluded(c.Name) {
			want[c.Name] = c
		}
	}
	stop := func(name string, r *running, resolve bool, why string) {
		r.cancel()
		delete(m.running, name)
		if resolve {
			m.store.ResolveCluster(name)
		}
		m.az.mu.Lock()
		delete(m.az.waiting, name)
		m.az.mu.Unlock()
		m.log.Info("stopped monitoring", "context", name, "why", why)
	}
	for name, r := range m.running {
		w, inKubeconfig := present[name]
		_, wanted := want[name]
		switch {
		case inKubeconfig && !wanted:
			stop(name, r, true, "excluded")
		case !inKubeconfig:
			// Missing from the kubeconfig: keep watching with the details it was started with,
			// alerts and all, in case it comes back (a rewritten kubeconfig, a quick switch to
			// another file and back).
			since := r.c.setGone(true, now)
			switch {
			case s.Contexts[name].MovedTo != "":
				stop(name, r, false, "the cluster is back under another context name") // its alerts moved with it
			case now.Sub(since) >= missingGrace:
				stop(name, r, true, "missing from the kubeconfig")
			}
		case w.Fingerprint != r.fingerprint:
			// Same name, new server address or credentials: start again with them. Its alerts
			// stay; the new connection resolves the ones that are gone once it has synced. Only
			// when the new details are known to lead to another cluster do they go now.
			old, next := r.c.clusterUID(), s.Contexts[name].UIDFor(w.Fingerprint)
			stop(name, r, old != "" && next != "" && old != next, "kubeconfig entry changed")
		default:
			r.c.setGone(false, now)
		}
	}
	for name, kctx := range want {
		if _, ok := m.running[name]; ok {
			continue
		}
		cfg, err := kc.RESTConfig(name)
		cl := newCluster(name, kctx.Server, cfg, m.store)
		cl.azureCLI, cl.onAzureFailure = kctx.AzureCLI, m.onAzureCredentialFailure
		cl.fingerprint, cl.onUID = kctx.Fingerprint, m.onClusterUID
		cctx, cancel := context.WithCancel(m.ctx)
		m.running[name] = &running{c: cl, cancel: cancel, fingerprint: kctx.Fingerprint}
		if err != nil {
			cl.onFailure(err)
			continue
		}
		go cl.run(cctx)
		m.log.Info("monitoring", "context", name, "server", kctx.Server)
	}
}

// retainAlerts drops the alerts, history included, of clusters k8s-buddy no longer remembers:
// contexts gone from the kubeconfig for config.ContextKeep, or whose alerts moved to another name.
func (m *Manager) retainAlerts(s config.Settings, contexts []kube.Context) {
	keep := []string{AzureCluster}
	for _, c := range contexts {
		keep = append(keep, c.Name)
	}
	for name, r := range s.Contexts {
		if r.MovedTo == "" {
			keep = append(keep, name)
		}
	}
	m.mu.Lock()
	for name := range m.running {
		if s.Contexts[name].MovedTo == "" {
			keep = append(keep, name)
		}
	}
	m.mu.Unlock()
	m.store.RetainClusters(keep)
}

type Overview struct {
	KubeconfigError string        `json:"kubeconfigError,omitempty"`
	Clusters        []ClusterInfo `json:"clusters"`
}

func (m *Manager) Overview() Overview {
	s := m.settings.Get()
	m.mu.Lock()
	contexts := slices.Clone(m.contexts) // appended to below
	ov := Overview{KubeconfigError: m.loadErr}
	clusters := make([]*cluster, len(contexts))
	inKubeconfig := make(map[string]bool, len(contexts))
	for i, c := range contexts {
		inKubeconfig[c.Name] = true
		if r, ok := m.running[c.Name]; ok {
			clusters[i] = r.c
		}
	}
	// Contexts missing from the kubeconfig that are still watched for a while (missingGrace),
	// after the ones in it.
	var gone []*cluster
	for name, r := range m.running {
		if !inKubeconfig[name] {
			gone = append(gone, r.c)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(gone, func(a, b *cluster) int { return strings.Compare(a.name, b.name) })
	for _, c := range gone {
		contexts = append(contexts, kube.Context{Name: c.name, Server: c.server})
		clusters = append(clusters, c)
	}

	counts := m.store.ActiveByCluster()
	ov.Clusters = make([]ClusterInfo, len(contexts))
	var wg sync.WaitGroup
	for i, c := range contexts {
		if s.IsExcluded(c.Name) || clusters[i] == nil {
			ov.Clusters[i] = ClusterInfo{Name: c.Name, Server: c.Server, Status: StatusExcluded, Tags: s.ClusterTags[c.Name]}
			continue
		}
		wg.Go(func() {
			ci := clusters[i].info()
			ci.Alerts = counts[c.Name]
			ci.Tags = s.ClusterTags[c.Name]
			ov.Clusters[i] = ci
		})
	}
	wg.Wait()
	return ov
}
