package monitor

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// upgradeTracker remembers what a node upgrade did while k8s-buddy watched: nodes cordoned, gone and
// back, pods that left a draining node and where their replacements went, and how many pods each
// ingress controller and gateway had left at the worst moment. Kept in memory only: after a restart
// the current state is still worked out from the cluster, only this record starts over.
type upgradeTracker struct {
	dirty atomic.Bool // a pod or node changed since the ingress controllers were last looked at

	mu       sync.Mutex
	events   []UpgradeEvent
	moves    []*PodMove
	open     map[string][]*PodMove // workload → moves whose replacement isn't ready yet
	changed  map[string]time.Time  // node → when its kubelet, image or kernel changed in place
	since    map[string]time.Time  // node → when it was last cordoned, opened, lost or back
	joined   map[string]time.Time  // node → when it was seen to join
	gone     map[string]goneNode   // nodes that were removed
	redone   map[string]time.Time  // pool → when a node of it first changed version in place, in this run
	cpFrom   string
	cpTo     string
	cpAt     time.Time
	run      *UpgradeRun
	lastBusy time.Time
	entries  map[string]*entryStat
	moved    int                  // pods that left a node during this run
	emptied  map[string]bool      // nodes drained during this run
	served   map[string]time.Time // services with a way in from outside → since when no pod is ready, zero while one is
	pools    map[string]bool      // pools that got a new version during this run
	done     *doneMark            // set when someone marked the upgrade as completed
}

const (
	maxUpgradeEvents = 300
	maxPodMoves      = 600
	// runQuiet is how long nothing upgrade-like must happen before a run counts as over: nodes are
	// replaced one after the other, with pauses between them.
	runQuiet = 10 * time.Minute
	// surgeLead is how long before the first sign of an upgrade its extra node may have joined.
	surgeLead = 10 * time.Minute
	// awayWindow is how long a removed node is expected back.
	awayWindow    = 15 * time.Minute
	aksImageLabel = "kubernetes.azure.com/node-image-version"
)

type UpgradeEvent struct {
	At   time.Time `json:"at"`
	Node string    `json:"node,omitempty"`
	Text string    `json:"text"`
	Tone string    `json:"tone,omitempty"` // ok | warn | bad
}

// PodMove is a pod that left a node being drained or lost, and the pod that took its place.
type PodMove struct {
	Namespace string    `json:"namespace"`
	Kind      string    `json:"kind"`
	Workload  string    `json:"workload"`
	Pod       string    `json:"pod"`
	From      string    `json:"from"`
	LeftAt    time.Time `json:"leftAt"`
	NewPod    string    `json:"newPod,omitempty"`
	To        string    `json:"to,omitempty"`
	ReadyAt   time.Time `json:"readyAt,omitzero"`
	// Filled in for the report.
	ID      string        `json:"id"` // the two pods' UIDs
	NewID   string        `json:"newId,omitempty"`
	Volumes []DrainVolume `json:"volumes,omitempty"`
	State   string        `json:"state"` // ready | starting | pending | waiting | covered
	Why     string        `json:"why,omitempty"`

	uid, newUID types.UID
	claims      []string
}

// UpgradeRun is one upgrade as it was watched.
type UpgradeRun struct {
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
}

type entryStat struct {
	least     int
	most      int
	downSince time.Time
	down      time.Duration
	addresses []string
	was       []string // the addresses it had before they changed
}

func newUpgradeTracker() *upgradeTracker {
	return &upgradeTracker{open: map[string][]*PodMove{}, changed: map[string]time.Time{}, since: map[string]time.Time{}, entries: map[string]*entryStat{}, emptied: map[string]bool{}, pools: map[string]bool{}, served: map[string]time.Time{},
		joined: map[string]time.Time{}, gone: map[string]goneNode{}, redone: map[string]time.Time{}}
}

func (t *upgradeTracker) note(now time.Time, node, tone, f string, a ...any) {
	t.events = append(t.events, UpgradeEvent{At: now, Node: node, Tone: tone, Text: fmt.Sprintf(f, a...)})
	if n := len(t.events) - maxUpgradeEvents; n > 0 {
		t.events = slices.Delete(t.events, 0, n)
	}
}

func (t *upgradeTracker) controlPlane(from, to string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cpFrom, t.cpTo, t.cpAt = from, to, now
	t.note(now, "", "ok", "Control plane upgraded %s → %s", from, to)
}

func (t *upgradeTracker) nodeAdded(n *corev1.Node, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.since[n.Name] = now
	g, back := t.gone[n.Name]
	delete(t.gone, n.Name)
	if !back { // one that was only away isn't an extra one
		t.joined[n.Name] = now
	}
	// AKS upgrades a node by removing it and adding it again under the same name.
	if back && buildOf(g.node) != buildOf(n) && n.Status.NodeInfo.KubeletVersion != "" {
		t.renewed(n, now)
		t.note(now, n.Name, "ok", "Back as a new node: %s", buildChange(buildOf(g.node), buildOf(n)))
	} else {
		t.note(now, n.Name, "", "Joined pool %s with %s", poolOf(n), n.Status.NodeInfo.KubeletVersion)
	}
	t.dirty.Store(true)
}

// renewed records that a node of the pool now runs another version.
func (t *upgradeTracker) renewed(n *corev1.Node, now time.Time) {
	pool := poolOf(n)
	t.changed[n.Name] = now
	t.pools[pool] = true
	if t.redone[pool].IsZero() {
		t.redone[pool] = now
	}
}

func buildChange(a, b nodeBuild) string {
	var parts []string
	for _, p := range [][3]string{{"kubelet", a.kubelet, b.kubelet}, {"OS", a.os, b.os}, {"kernel", a.kernel, b.kernel}, {"image", a.image, b.image}} {
		if p[1] != p[2] {
			parts = append(parts, fmt.Sprintf("%s %s → %s", p[0], firstNonEmpty(p[1], "?"), firstNonEmpty(p[2], "?")))
		}
	}
	return strings.Join(parts, ", ")
}

func (t *upgradeTracker) nodeGone(n *corev1.Node, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.since, n.Name)
	delete(t.changed, n.Name)
	maps.DeleteFunc(t.gone, func(_ string, g goneNode) bool { return now.Sub(g.at) > 24*time.Hour })
	_, extra := t.joined[n.Name]
	t.gone[n.Name] = goneNode{node: n, at: now, extra: extra}
	delete(t.joined, n.Name)
	t.note(now, n.Name, "", "Removed from pool %s", poolOf(n))
	t.dirty.Store(true)
}

func (t *upgradeTracker) nodeUpdated(old, cur *corev1.Node, now time.Time) {
	wasDraining, draining := nodeDraining(old), nodeDraining(cur)
	wasReady, ready := nodeReady(old), nodeReady(cur)
	a, b := buildOf(old), buildOf(cur)
	if wasDraining == draining && wasReady == ready && a == b {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dirty.Store(true)
	if a != b && a.kubelet != "" { // a node reports nothing until its kubelet first does
		t.renewed(cur, now)
		t.note(now, cur.Name, "ok", "Now runs %s", buildChange(a, b))
	}
	if wasDraining != draining {
		t.since[cur.Name] = now
		if draining {
			t.emptied[cur.Name] = true
			t.note(now, cur.Name, "warn", "Closed to new pods (cordoned)")
		} else {
			t.note(now, cur.Name, "ok", "Open to pods again")
		}
	}
	if wasReady != ready {
		t.since[cur.Name] = now
		if ready {
			t.note(now, cur.Name, "ok", "Ready")
		} else {
			t.note(now, cur.Name, "warn", "Not ready")
		}
	}
}

// podLeft records a pod that is being deleted from a node that is draining, not ready or gone.
func (t *upgradeTracker) podLeft(p *corev1.Pod, now time.Time) {
	t.dirty.Store(true)
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed || p.Spec.NodeName == "" || staysOnDrain(p) {
		return
	}
	kind, wl := workloadOf(p)
	if kind == "Job" || kind == "CronJob" {
		return // finishing is what they do
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if slices.ContainsFunc(t.moves, func(m *PodMove) bool { return m.uid == p.UID }) {
		return // seen when its deletion started
	}
	for _, m := range t.open[workloadKey(p)] {
		if m.newUID == p.UID { // it left again before it was ready: still the same place to fill
			m.Pod, m.From, m.uid, m.newUID, m.NewPod, m.To = p.Name, p.Spec.NodeName, p.UID, "", "", ""
			t.moved++
			t.emptied[m.From] = true
			return
		}
	}
	m := &PodMove{Namespace: p.Namespace, Kind: kind, Workload: wl, Pod: p.Name, From: p.Spec.NodeName, LeftAt: now, uid: p.UID, claims: podClaims(p)}
	t.moves = append(t.moves, m)
	t.moved++
	t.emptied[m.From] = true
	key := workloadKey(p)
	t.open[key] = append(t.open[key], m)
	if n := len(t.moves) - maxPodMoves; n > 0 {
		for _, old := range t.moves[:n] {
			t.settle(old)
		}
		t.moves = slices.Delete(t.moves, 0, n)
	}
}

// settle takes a move off the open list.
func (t *upgradeTracker) settle(m *PodMove) {
	key := m.Namespace + "/" + m.Kind + "/" + m.Workload
	t.open[key] = slices.DeleteFunc(t.open[key], func(x *PodMove) bool { return x == m })
	if len(t.open[key]) == 0 {
		delete(t.open, key)
	}
}

// podSeen matches a new pod to the oldest move of its workload still without a replacement, and
// follows it until it is ready.
func (t *upgradeTracker) podSeen(p *corev1.Pod, now time.Time) {
	if p.DeletionTimestamp != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.open) == 0 {
		return
	}
	open := t.open[workloadKey(p)]
	var mine *PodMove
	for _, m := range open {
		if m.uid == p.UID {
			return
		}
		if m.newUID == p.UID {
			mine = m
		}
	}
	if mine == nil {
		if slices.ContainsFunc(t.moves, func(m *PodMove) bool { return m.newUID == p.UID }) {
			return // it already took another pod's place
		}
		// A StatefulSet's replacement has the same name; others are taken in order. Creation times
		// have whole seconds, and the clocks may differ a little.
		for _, m := range open {
			if m.newUID == "" && (m.Kind != "StatefulSet" || m.Pod == p.Name) && p.CreationTimestamp.Time.After(m.LeftAt.Add(-5*time.Second)) {
				mine = m
				m.newUID = p.UID
				break
			}
		}
	}
	if mine == nil {
		return
	}
	mine.NewPod, mine.To = p.Name, p.Spec.NodeName
	if podIsReady(p) {
		mine.ReadyAt = now
		t.settle(mine)
	}
}

// podDeleted forgets a replacement that went away before it was ready: the next one takes over.
func (t *upgradeTracker) podDeleted(p *corev1.Pod) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range t.open[workloadKey(p)] {
		if m.newUID == p.UID {
			m.newUID, m.NewPod, m.To = "", "", ""
		}
	}
}

// upgrading remembers the pools seen with two versions during a run. Once all their nodes have the new
// one, nothing on the nodes themselves tells that they were just upgraded.
func (t *upgradeTracker) upgrading(pools []UpgradePool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.run == nil || !t.run.Ended.IsZero() {
		return
	}
	for _, p := range pools {
		if p.Mixed {
			t.pools[p.Name] = true
		}
	}
}

// observe keeps the run's start and end, and each ingress controller's worst moment during it.
type goneNode struct {
	node  *corev1.Node // as it was last
	at    time.Time
	extra bool // it had joined while k8s-buddy watched
}

// away are the nodes that are removed only to come back new, as they were last. AKS does that with each
// node, and without it here the upgrade would look smaller, or over, until it is back. One counts when
// it was drained first and another node of its pool already has something newer: the extra node of the
// upgrade, itself on the new version, doesn't come back.
func (t *upgradeTracker) away(nodes []*corev1.Node, now time.Time) []*corev1.Node {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*corev1.Node
	for name, g := range t.gone {
		if now.Sub(g.at) > awayWindow || g.node.Labels[aksImageLabel] == "" || !nodeDraining(g.node) ||
			slices.ContainsFunc(nodes, func(n *corev1.Node) bool { return n.Name == name }) ||
			!slices.ContainsFunc(nodes, func(n *corev1.Node) bool { return poolOf(n) == poolOf(g.node) && laterNode(n, g.node) > 0 }) {
			continue
		}
		n := g.node.DeepCopy()
		n.Spec.Unschedulable = true
		for i := range n.Status.Conditions {
			if n.Status.Conditions[i].Type == corev1.NodeReady {
				n.Status.Conditions[i].Status = corev1.ConditionUnknown
			}
		}
		out = append(out, n)
	}
	return out
}

// laterNode compares what two nodes run: above 0 when a's version or node image is the newer one.
func laterNode(a, b *corev1.Node) int {
	if d := compareVersions(a.Status.NodeInfo.KubeletVersion, b.Status.NodeInfo.KubeletVersion); d != 0 {
		return d
	}
	return newerBuild(buildOf(a), buildOf(b))
}

// surge finds the extra nodes of an upgrade: added before the first node of their pool is upgraded, to
// hold its pods meanwhile, and removed at the end. Only pools whose nodes keep their name and are
// upgraded in place have them, as on AKS. Elsewhere a new node takes the place of an old one and stays.
// See surgeByOrder for one that was there before k8s-buddy looked.
func (t *upgradeTracker) surge(nodes []*corev1.Node) map[string]bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.run == nil || !t.run.Ended.IsZero() {
		return nil
	}
	extra, byPool := map[string][]string{}, map[string][]*corev1.Node{}
	for _, n := range nodes {
		pool := poolOf(n)
		byPool[pool] = append(byPool[pool], n)
		at, seen := t.joined[n.Name]
		first := t.redone[pool]
		if seen && at.After(t.run.Started.Add(-surgeLead)) && (first.IsZero() && n.Labels[aksImageLabel] != "" || at.Before(first)) {
			extra[pool] = append(extra[pool], n.Name)
		}
	}
	out := map[string]bool{}
	for pool, names := range extra {
		replaced := 0 // older nodes gone for good: these took their place
		for _, g := range t.gone {
			if !g.extra && poolOf(g.node) == pool && g.at.After(t.run.Started) && t.lastBusy.Sub(g.at) > awayWindow {
				replaced++
			}
		}
		if len(names) > replaced {
			for _, n := range names {
				out[n] = true
			}
		}
	}
	for _, list := range byPool {
		for _, n := range t.surgeByOrder(list) {
			out[n] = true
		}
	}
	return out
}

// surgeByOrder finds the extra nodes of an AKS pool that is partly upgraded from two traces they leave:
// they were the first on the new version, and their names have the highest numbers.
func (t *upgradeTracker) surgeByOrder(pool []*corev1.Node) []string {
	newest := slices.MaxFunc(pool, laterNode)
	var up []*corev1.Node
	for _, n := range pool {
		if n.Labels[aksImageLabel] == "" {
			return nil
		}
		if laterNode(n, newest) == 0 {
			up = append(up, n)
		}
	}
	if len(up) == len(pool) {
		return nil // nothing left to tell them apart from
	}
	since := func(n *corev1.Node) time.Time {
		if at := t.changed[n.Name]; at.After(n.CreationTimestamp.Time) {
			return at
		}
		return n.CreationTimestamp.Time
	}
	slices.SortFunc(up, func(a, b *corev1.Node) int { return since(a).Compare(since(b)) })
	for k := len(up); k > 0; k-- {
		first := map[string]bool{}
		lowest := up[0].Name
		for _, n := range up[:k] {
			first[n.Name] = true
			lowest = min(lowest, n.Name)
		}
		if !slices.ContainsFunc(pool, func(n *corev1.Node) bool { return !first[n.Name] && n.Name > lowest }) {
			return slices.Collect(maps.Keys(first))
		}
	}
	return nil
}

func (t *upgradeTracker) observe(busy bool, entries []ExposureEntry, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if busy {
		t.lastBusy = now
		if t.run == nil || !t.run.Ended.IsZero() {
			t.run = &UpgradeRun{Started: now}
			t.pools = map[string]bool{}
			t.entries = map[string]*entryStat{}
			t.served = map[string]time.Time{}
		}
	} else if t.run != nil && t.run.Ended.IsZero() && now.Sub(t.lastBusy) >= runQuiet {
		t.run.Ended = t.lastBusy
		t.moved, t.emptied, t.pools, t.redone = 0, map[string]bool{}, map[string]bool{}, map[string]time.Time{}
	}
	if t.run == nil || !t.run.Ended.IsZero() {
		return
	}
	t.services(entries, now)
	for _, e := range entries {
		ready, total := entryPods(e)
		k := e.Kind + "/" + e.Namespace + "/" + e.Name
		s := t.entries[k]
		if s == nil {
			if total == 0 && len(e.Addresses) == 0 {
				continue
			}
			s = &entryStat{least: ready, most: total, addresses: e.Addresses}
			t.entries[k] = s
		}
		s.least, s.most = min(s.least, ready), max(s.most, total)
		if len(e.Addresses) > 0 && !slices.Equal(s.addresses, e.Addresses) {
			if len(s.addresses) > 0 {
				s.was = s.addresses
				t.note(now, "", "bad", "%s changed address: %s → %s", e.Name, strings.Join(s.addresses, ", "), strings.Join(e.Addresses, ", "))
			}
			s.addresses = e.Addresses
		}
		switch down := s.most > 0 && ready == 0; {
		case down && s.downSince.IsZero():
			s.downSince = now
			t.note(now, "", "bad", "%s has no ready pod", e.Name)
		case !down && !s.downSince.IsZero():
			d := now.Sub(s.downSince)
			s.down += d
			s.downSince = time.Time{}
			t.note(now, "", "ok", "%s has ready pods again after %s", e.Name, d.Round(time.Second))
		}
	}
}

// services notes when a service behind an ingress controller or gateway has no ready pod left, and
// when it does again. One that had none from the start isn't the upgrade's doing.
func (t *upgradeTracker) services(entries []ExposureEntry, now time.Time) {
	seen := map[string]bool{}
	for _, e := range entries {
		for _, ing := range e.Ingresses {
			for _, s := range ing.Services {
				k := s.Namespace + "/" + s.Name
				if seen[k] {
					continue
				}
				seen[k] = true
				ready, total := 0, 0
				for _, w := range s.Workloads {
					ready, total = ready+w.Ready, total+w.Total
				}
				since, known := t.served[k]
				switch {
				case ready > 0:
					if known && !since.IsZero() {
						t.note(now, "", "ok", "Traffic to %s can get through again after %s", k, now.Sub(since).Round(time.Second))
					}
					t.served[k] = time.Time{}
				case known && since.IsZero() && total > 0:
					t.served[k] = now
					t.note(now, "", "bad", "Traffic to %s can't get through: none of its pods is ready", k)
				}
			}
		}
	}
}

func entryPods(e ExposureEntry) (ready, total int) {
	for _, w := range e.Workloads {
		ready, total = ready+w.Ready, total+w.Total
	}
	return ready, total
}
