package monitor

import (
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestDoneMark(t *testing.T) {
	node := func(uid, version string, closed bool) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: types.UID(uid)}, Spec: corev1.NodeSpec{Unschedulable: closed},
			Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{KubeletVersion: version}}}
	}
	a, b := node("a", "v1.33.5", false), node("b", "v1.32.9", true)
	for name, c := range map[string]struct {
		nodes   []*corev1.Node
		version string
		holds   bool
	}{
		"nothing new":           {[]*corev1.Node{a, b}, "v1.33.5", true},
		"node opened again":     {[]*corev1.Node{a, node("b", "v1.32.9", false)}, "v1.33.5", true},
		"node removed":          {[]*corev1.Node{a}, "v1.33.5", true},
		"node joined":           {[]*corev1.Node{a, b, node("c", "v1.33.5", false)}, "v1.33.5", false},
		"node upgraded":         {[]*corev1.Node{a, node("b", "v1.33.5", true)}, "v1.33.5", false},
		"another node closed":   {[]*corev1.Node{node("a", "v1.33.5", true), b}, "v1.33.5", false},
		"control plane changed": {[]*corev1.Node{a, b}, "v1.34.1", false},
	} {
		tr := newUpgradeTracker()
		tr.done = newDoneMark([]*corev1.Node{a, b}, "v1.33.5", time.Now())
		if got := tr.marked(c.nodes, c.version) != nil; got != c.holds {
			t.Errorf("%s: still marked %v, want %v", name, got, c.holds)
		}
	}
	tr := newUpgradeTracker()
	tr.done = newDoneMark([]*corev1.Node{b}, "v1.33.5", time.Now())
	tr.marked([]*corev1.Node{node("b", "v1.32.9", false)}, "v1.33.5")
	if tr.marked([]*corev1.Node{b}, "v1.33.5") != nil {
		t.Error("a node that was opened and is drained again must bring the cluster back")
	}
}

func TestUnmetWorkloads(t *testing.T) {
	n := func(i int32) *int32 { return &i }
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: "shop", Name: name} }
	dep := func(name string, want *int32, ready, updated int32, paused bool) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: meta(name), Spec: appsv1.DeploymentSpec{Replicas: want, Paused: paused}, Status: appsv1.DeploymentStatus{ReadyReplicas: ready, UpdatedReplicas: updated}}
	}
	sts := func(name string, typ appsv1.StatefulSetUpdateStrategyType, ready, updated int32) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{ObjectMeta: meta(name), Spec: appsv1.StatefulSetSpec{Replicas: n(3), UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: typ}},
			Status: appsv1.StatefulSetStatus{ReadyReplicas: ready, UpdatedReplicas: updated, CurrentRevision: "1", UpdateRevision: "2"}}
	}
	ds := func(name string, want, ready, updated int32) *appsv1.DaemonSet {
		return &appsv1.DaemonSet{ObjectMeta: meta(name), Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: want, NumberReady: ready, UpdatedNumberScheduled: updated}}
	}
	got := unmetWorkloads(
		[]*appsv1.Deployment{dep("web", n(3), 3, 3, false), dep("api", n(3), 1, 3, false), dep("off", n(0), 0, 0, false), dep("one", nil, 0, 1, false),
			dep("rolling", n(2), 2, 1, false), dep("paused", n(2), 2, 0, true), dep("surging", n(2), 3, 2, false)},
		[]*appsv1.StatefulSet{sts("db", "RollingUpdate", 2, 3), sts("by-hand", "OnDelete", 3, 0), sts("same", "RollingUpdate", 3, 3)},
		[]*appsv1.DaemonSet{ds("agent", 4, 3, 4), ds("logs", 4, 4, 4), ds("nowhere", 0, 0, 0)})
	want := []UnmetWorkload{
		{"deployments", "shop", "one", 0, 1, 0},
		{"daemonsets", "shop", "agent", 3, 4, 0},
		{"deployments", "shop", "api", 1, 3, 0},
		{"statefulsets", "shop", "db", 2, 3, 0},
		{"deployments", "shop", "rolling", 2, 2, 1},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
