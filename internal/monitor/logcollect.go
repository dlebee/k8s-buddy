package monitor

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"k8s.io/client-go/kubernetes"

	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/logstore"
)

// Local log collection: when turned on in Settings, k8s-buddy follows the logs of every container
// in the chosen namespaces, one follow stream per container, and keeps the lines in a local file
// (see internal/logstore). Streams resume where the stored lines end, so a reconnect or a restart
// of k8s-buddy doesn't store a line twice.

const (
	collectEvery      = 20 * time.Second // how often the wanted streams are worked out again
	maxCollectStreams = 300              // follow streams at once, across clusters
	collectBatch      = 1000             // lines per write, at most
	collectBatchBytes = 4 << 20          // bytes per write, at most
	collectFlush      = time.Second      // lines wait at most this long before they're written
	collectMinBackoff = 5 * time.Second
	collectMaxBackoff = 2 * time.Minute
	collectPruneEvery = time.Hour
)

// collectKey is one container of one pod. The UID tells a recreated pod (same name) apart.
type collectKey struct {
	cluster, ns, pod, container string
	uid                         types.UID
}

type collectTarget struct {
	c        *cluster
	start    time.Time // when the pod started: nothing older is asked for
	restarts int32
}

// collectSlot is a running follower. It keeps its container's place until it has returned, so
// a container never has two.
type collectSlot struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// RunLogCollector collects logs until ctx ends. Settings changes apply right away; new and
// deleted pods are picked up within collectEvery.
func (m *Manager) RunLogCollector(ctx context.Context, st *logstore.Store) {
	m.mu.Lock()
	m.logs = st
	m.mu.Unlock()
	kick := make(chan struct{}, 1)
	m.settings.OnChange(func(config.Settings) {
		select {
		case kick <- struct{}{}:
		default:
		}
	})
	lines := make(chan logstore.Line, collectBatch)
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); m.writeLogs(ctx, st, lines) }()

	active := map[collectKey]*collectSlot{}
	// finished holds containers read to their end that won't log again (a completed init
	// container, a finished pod), with their restart count then: they aren't followed again
	// unless that changes.
	var finMu sync.Mutex
	finished := map[collectKey]int32{}
	var lastPrune time.Time
	t := time.NewTicker(collectEvery)
	defer t.Stop()
	for {
		s := m.settings.Get()
		want := m.collectTargets(s)
		for k, sl := range active {
			select {
			case <-sl.done:
				delete(active, k)
				continue
			default:
			}
			if _, ok := want[k]; !ok {
				sl.cancel()
			}
		}
		finMu.Lock()
		for k, r := range finished {
			if tg, ok := want[k]; !ok || tg.restarts != r {
				delete(finished, k)
			}
		}
		skipped := 0
		for k, tg := range want {
			if _, ok := active[k]; ok {
				continue
			}
			if _, ok := finished[k]; ok {
				continue
			}
			if len(active) >= maxCollectStreams {
				skipped++
				continue
			}
			sctx, cancel := context.WithCancel(ctx)
			sl := &collectSlot{cancel: cancel, done: make(chan struct{})}
			active[k] = sl
			go func() {
				defer close(sl.done)
				defer cancel()
				if fin, r := m.followLogs(sctx, tg, k, st, lines, s.LogCollection.RetentionDays); fin {
					finMu.Lock()
					finished[k] = r
					finMu.Unlock()
				}
			}()
		}
		finMu.Unlock()
		if skipped > 0 {
			m.log.Warn("log collection: too many containers, some are left out", "max", maxCollectStreams, "skipped", skipped)
		}
		if time.Since(lastPrune) >= collectPruneEvery {
			if err := st.Prune(time.Now(), time.Duration(s.LogCollection.RetentionDays)*24*time.Hour); err != nil {
				m.log.Warn("log collection prune", "err", err)
			}
			lastPrune = time.Now()
		}
		select {
		case <-ctx.Done():
			for _, sl := range active {
				sl.cancel()
			}
			<-writerDone
			return
		case <-t.C:
		case <-kick:
		}
	}
}

// collectTargets is every container to follow now: started containers of pods in the chosen
// namespaces of connected clusters.
func (m *Manager) collectTargets(s config.Settings) map[collectKey]collectTarget {
	out := map[collectKey]collectTarget{}
	if !s.LogCollection.Enabled {
		return out
	}
	for _, c := range m.connected() {
		nss := s.CollectFrom(c.name)
		if len(nss) == 0 || !c.synced("pods") {
			continue
		}
		c.mu.Lock()
		up := c.status == StatusConnected
		c.mu.Unlock()
		if !up {
			continue
		}
		for _, ns := range nss {
			pods, err := c.pods.Pods(ns).List(labels.Everything())
			if err != nil {
				continue
			}
			for _, p := range pods {
				start := p.CreationTimestamp.Time
				if p.Status.StartTime != nil {
					start = p.Status.StartTime.Time
				}
				for _, cs := range startedContainers(p) {
					out[collectKey{c.name, ns, p.Name, cs.Name, p.UID}] = collectTarget{c: c, start: start, restarts: cs.RestartCount}
				}
			}
		}
	}
	return out
}

// startedContainers are the pod's init and app containers that have run at least once, so they
// have a log to read.
func startedContainers(p *corev1.Pod) []corev1.ContainerStatus {
	var out []corev1.ContainerStatus
	for _, list := range [][]corev1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, cs := range list {
			if cs.State.Running != nil || cs.State.Terminated != nil || cs.LastTerminationState.Terminated != nil {
				out = append(out, cs)
			}
		}
	}
	return out
}

// followLogs keeps one container's log stream open until ctx ends. When a stream ends while the
// container runs (a dropped connection, a rotated log file), it reconnects with backoff; when the
// container has stopped, it waits for it to start again, without asking the cluster meanwhile.
// It reports whether the container won't log again, and its restart count.
func (m *Manager) followLogs(ctx context.Context, tg collectTarget, k collectKey, st *logstore.Store, out chan<- logstore.Line, retentionDays int) (bool, int32) {
	cs, err := tg.c.collectClient()
	if err != nil {
		m.log.Warn("log collection", "cluster", k.cluster, "err", err)
		return false, 0 // tried again at the next reconcile
	}
	backoff := collectMinBackoff
	var seen time.Time // newest line read so far, stored or not yet
	for {
		_, restarts, _, _ := containerState(tg.c, k)
		stored, err := st.Last(k.cluster, k.ns, k.pod, k.container)
		if err != nil {
			m.log.Warn("log collection", "err", err)
		}
		// Ask from the newest line we have on (the API counts in whole seconds, so lines up to
		// it come again and are skipped), or from the pod's start. Never from before the
		// retention, nor from before the last "delete all".
		last := latest(stored, seen, st.ClearedAt())
		since := latest(tg.start, last, time.Now().Add(-time.Duration(retentionDays)*24*time.Hour))
		began, got := time.Now(), 0
		emit := func(l LogLine) {
			// Every line of a container carries the kubelet's timestamp; one without is the
			// kubelet's own message ("unable to retrieve container logs…"), not the container's.
			ts, perr := time.Parse(time.RFC3339Nano, l.Time)
			if perr != nil || (!last.IsZero() && !ts.After(last)) {
				return
			}
			got++
			seen = ts
			select {
			case out <- logstore.Line{Cluster: k.cluster, Namespace: k.ns, Pod: k.pod, Container: k.container, Time: ts, Text: l.Text}:
			case <-ctx.Done():
			}
		}
		stream := LogStream{Pod: k.pod, Container: k.container}
		if restarts > 0 {
			// The run before this one, in case it ended while no stream was open (k8s-buddy wasn't
			// running, or the container was waiting to restart): only "previous" serves it.
			_ = streamLogs(ctx, cs, k.ns, stream, LogOptions{Previous: true, Since: since}, emit)
			last = latest(last, seen)
		}
		err = streamLogs(ctx, cs, k.ns, stream, LogOptions{Follow: true, Since: since}, emit)
		if ctx.Err() != nil {
			return false, 0
		}
		if err != nil {
			m.log.Debug("log collection stream ended", "pod", k.pod, "container", k.container, "err", err)
		}
		if got > 0 || time.Since(began) > time.Minute {
			backoff = collectMinBackoff
		}
		// Wait for the container to run again (a restart, or still running after a dropped
		// stream), then at least the backoff.
		wait := time.NewTimer(backoff)
		ready := false
		for !ready || wait.C != nil {
			select {
			case <-ctx.Done():
				wait.Stop()
				return false, 0
			case <-wait.C:
				wait.C = nil
			case <-time.After(collectMinBackoff):
			}
			running, r, done, gone := containerState(tg.c, k)
			if gone {
				wait.Stop()
				return false, 0 // dropped at the next reconcile
			}
			if done && r == restarts {
				if err == nil {
					wait.Stop()
					return true, r // read to its end
				}
				ready = true // the last read failed: once more after the backoff
			}
			ready = ready || running || r != restarts
		}
		backoff = min(backoff*2, collectMaxBackoff)
	}
}

// containerState reads a container's state from the pod cache: whether it runs, how often it
// restarted, whether it won't run again (its pod finished, or it's an init container that
// completed), and whether its pod is gone (or replaced by another with the same name).
func containerState(c *cluster, k collectKey) (running bool, restarts int32, done, gone bool) {
	p, err := c.pods.Pods(k.ns).Get(k.pod)
	if err != nil || p.UID != k.uid {
		return false, 0, false, true
	}
	podDone := p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
	for i, list := range [][]corev1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, cs := range list {
			if cs.Name == k.container {
				t := cs.State.Terminated
				return cs.State.Running != nil, cs.RestartCount, t != nil && (podDone || (i == 0 && t.ExitCode == 0)), false
			}
		}
	}
	return false, 0, podDone, false
}

// collectClient is the client log collection streams with. It has its own request rate limit,
// so many streams (re)connecting at once don't hold up the cluster's watches.
func (c *cluster) collectClient() (kubernetes.Interface, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logCS == nil {
		cs, err := kubernetes.NewForConfig(c.cfg)
		if err != nil {
			return nil, err
		}
		c.logCS = cs
	}
	return c.logCS, nil
}

// writeLogs stores lines in batches until ctx ends, then writes what's already queued. Lines that
// were still on their way are read again next time: streams resume after the last stored line.
func (m *Manager) writeLogs(ctx context.Context, st *logstore.Store, in <-chan logstore.Line) {
	batch, size := make([]logstore.Line, 0, collectBatch), 0
	t := time.NewTicker(collectFlush)
	defer t.Stop()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := st.Add(batch); err != nil {
			m.log.Warn("log collection write", "err", err)
		}
		batch, size = batch[:0], 0
	}
	add := func(l logstore.Line) {
		batch = append(batch, l)
		if size += len(l.Text); len(batch) >= collectBatch || size >= collectBatchBytes {
			flush()
		}
	}
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case l := <-in:
					add(l)
				default:
					flush()
					return
				}
			}
		case l := <-in:
			add(l)
		case <-t.C:
			flush()
		}
	}
}

// LogStore is the collected logs, or nil when the store couldn't be opened.
func (m *Manager) LogStore() *logstore.Store {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.logs
}

func latest(ts ...time.Time) time.Time {
	var out time.Time
	for _, t := range ts {
		if t.After(out) {
			out = t
		}
	}
	return out
}

// PodNamespace is a namespace that has pods, for picking what to collect.
type PodNamespace struct {
	Name   string `json:"name"`
	Pods   int    `json:"pods"`
	System bool   `json:"system"` // kube-system, add-ons and the like
}

// PodNamespaces lists the namespaces with pods in a connected cluster, from the pod cache.
func (m *Manager) PodNamespaces(clusterName string) ([]PodNamespace, error) {
	c, err := m.cluster(clusterName)
	if err != nil {
		return nil, err
	}
	pods, err := c.pods.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	count := map[string]int{}
	for _, p := range pods {
		count[p.Namespace]++
	}
	out := make([]PodNamespace, 0, len(count))
	for ns, n := range count {
		out = append(out, PodNamespace{Name: ns, Pods: n, System: systemNamespace(ns)})
	}
	slices.SortFunc(out, func(a, b PodNamespace) int {
		if a.System != b.System {
			if a.System {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

// LivePod is what the cluster says now about a pod with collected logs.
type LivePod struct {
	Restarts map[string]int32 // per container
}

// LivePods returns the pods of a namespace as the pod cache has them now, and false when the
// cluster isn't connected (so nothing can be said about which pods are gone).
func (m *Manager) LivePods(clusterName, ns string) (map[string]LivePod, bool) {
	c, err := m.cluster(clusterName)
	if err != nil {
		return nil, false
	}
	pods, err := c.pods.Pods(ns).List(labels.Everything())
	if err != nil {
		return nil, false
	}
	out := make(map[string]LivePod, len(pods))
	for _, p := range pods {
		lp := LivePod{Restarts: map[string]int32{}}
		for _, cs := range append(slices.Clone(p.Status.InitContainerStatuses), p.Status.ContainerStatuses...) {
			lp.Restarts[cs.Name] = cs.RestartCount
		}
		out[p.Name] = lp
	}
	return out, true
}
