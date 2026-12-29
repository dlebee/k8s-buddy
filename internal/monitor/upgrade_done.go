package monitor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// doneMark is what a cluster looked like when someone marked its upgrade as completed. It stays out of
// the view until something new happens: a node joins, comes back or changes version, one is closed to
// pods, or the control plane changes. Nothing is changed in the cluster.
type doneMark struct {
	at      time.Time
	version string
	nodes   map[string]bool // UID and build
	closed  map[string]bool // UIDs of the nodes closed to pods, for as long as they stay closed
}

func nodeMark(n *corev1.Node) string { return fmt.Sprintf("%s %+v", n.UID, buildOf(n)) }

func newDoneMark(nodes []*corev1.Node, version string, now time.Time) *doneMark {
	m := &doneMark{at: now, version: version, nodes: map[string]bool{}, closed: map[string]bool{}}
	for _, n := range nodes {
		m.nodes[nodeMark(n)] = true
		if n.Spec.Unschedulable {
			m.closed[string(n.UID)] = true
		}
	}
	return m
}

// holds says whether nothing new happened since.
func (m *doneMark) holds(nodes []*corev1.Node, version string) bool {
	if version != m.version {
		return false
	}
	for _, n := range nodes {
		if !m.nodes[nodeMark(n)] || n.Spec.Unschedulable && !m.closed[string(n.UID)] {
			return false
		}
		if !n.Spec.Unschedulable {
			delete(m.closed, string(n.UID)) // closing it again is something new
		}
	}
	return true
}

// marked is when the upgrade was marked as completed, or nil.
func (t *upgradeTracker) marked(nodes []*corev1.Node, version string) *time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done == nil {
		return nil
	}
	if !t.done.holds(nodes, version) {
		t.done = nil
		return nil
	}
	at := t.done.at
	return &at
}

// MarkUpgrade takes a cluster's upgrade out of the view, or puts it back.
func (m *Manager) MarkUpgrade(clusterName string, done bool) error {
	c, err := m.cluster(clusterName)
	if err != nil {
		return err
	}
	now := time.Now()
	s, nodes, _ := c.upgradeSummary(now)
	if s.Status != "ok" {
		return fmt.Errorf("%s isn't loaded yet", clusterName)
	}
	c.up.mu.Lock()
	defer c.up.mu.Unlock()
	c.up.done = nil
	if done {
		c.up.done = newDoneMark(nodes, s.Version, now)
	}
	return nil
}

// UnmetWorkload is a workload that doesn't have what it asks for.
type UnmetWorkload struct {
	Kind      string `json:"kind"` // deployments | statefulsets | daemonsets
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Ready     int32  `json:"ready"`
	Desired   int32  `json:"desired"`
	Old       int32  `json:"old,omitempty"` // pods still to be replaced by a rollout
}

func unmetWorkloads(deploys []*appsv1.Deployment, sets []*appsv1.StatefulSet, daemons []*appsv1.DaemonSet) []UnmetWorkload {
	out := []UnmetWorkload{}
	add := func(kind, ns, name string, ready, desired, updated int32, rolls bool) {
		w := UnmetWorkload{Kind: kind, Namespace: ns, Name: name, Ready: min(ready, desired), Desired: desired}
		if rolls {
			w.Old = max(0, desired-updated)
		}
		if desired > 0 && (w.Ready < desired || w.Old > 0) {
			out = append(out, w)
		}
	}
	for _, d := range deploys {
		add("deployments", d.Namespace, d.Name, d.Status.ReadyReplicas, ptrOr(d.Spec.Replicas, 1), d.Status.UpdatedReplicas, !d.Spec.Paused)
	}
	for _, s := range sets {
		// With OnDelete or a partition, old pods stay on purpose.
		u := s.Spec.UpdateStrategy
		part := u.RollingUpdate != nil && ptrOr(u.RollingUpdate.Partition, 0) > 0
		rolls := u.Type != appsv1.OnDeleteStatefulSetStrategyType && !part && s.Status.UpdateRevision != s.Status.CurrentRevision
		add("statefulsets", s.Namespace, s.Name, s.Status.ReadyReplicas, ptrOr(s.Spec.Replicas, 1), s.Status.UpdatedReplicas, rolls)
	}
	for _, d := range daemons {
		add("daemonsets", d.Namespace, d.Name, d.Status.NumberReady, d.Status.DesiredNumberScheduled, d.Status.UpdatedNumberScheduled, d.Spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType)
	}
	slices.SortFunc(out, func(a, b UnmetWorkload) int { // those without any ready pod first
		none := func(w UnmetWorkload) int { return int(min(w.Ready, 1)) }
		return cmp.Or(none(a)-none(b), strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name), strings.Compare(a.Kind, b.Kind))
	})
	return out
}

func (d *UpgradeDetail) fillUnmet(c *cluster) {
	deploys, sets, daemons := listed(c, "deployments", c.deploys), listed(c, "statefulsets", c.sts), listed(c, "daemonsets", c.ds)
	d.Unmet, d.Workloads, d.Unread = unmetWorkloads(deploys, sets, daemons), len(deploys)+len(sets)+len(daemons), []string{}
	for _, k := range []string{"deployments", "statefulsets", "daemonsets"} {
		if !c.synced(k) {
			d.Unread = append(d.Unread, k)
		}
	}
}
