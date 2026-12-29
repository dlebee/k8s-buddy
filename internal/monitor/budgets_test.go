package monitor

import (
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestStrictBudget(t *testing.T) {
	n1, n2 := upNode("n1", "z1", "v1.33.5"), upNode("n2", "z1", "v1.33.5")
	closed, plane := upNode("n2", "z1", "v1.33.5"), upNode("cp", "z1", "v1.33.5")
	closed.Spec.Unschedulable = true
	plane.Spec.Taints = []corev1.Taint{{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule}}
	gpu := upNode("n2", "z1", "v1.33.5")
	gpu.Spec.Taints = []corev1.Taint{{Key: "example.com/gpu", Effect: corev1.TaintEffectNoSchedule}}
	web := func(node, name string) *corev1.Pod { return upPod("ReplicaSet", "web", name, node, "1m") }
	pinned := web("n1", "web-1")
	pinned.Spec.NodeSelector = map[string]string{corev1.LabelHostname: "n1"}
	pinned2 := pinned.DeepCopy()
	pinned2.Name = "web-2"
	waiting := pinned2.DeepCopy() // evicted already, and nowhere to go
	waiting.Spec.NodeName = ""
	unread := upBudget("web", "web", 1, 1, 0)
	unread.Generation = 2
	surging := upBudget("web", "web", 2, 2, 1) // a rollout runs an extra pod for a moment
	one, two := []*corev1.Pod{web("n1", "web-1")}, []*corev1.Pod{web("n1", "web-1"), web("n1", "web-2")}
	for name, c := range map[string]struct {
		b      *policyv1.PodDisruptionBudget
		pods   []*corev1.Pod
		nodes  []*corev1.Node
		want   string
		always bool
	}{
		"its only pod must stay":        {upBudget("web", "web", 1, 1, 0), one, []*corev1.Node{n1, n2}, "its only pod", true},
		"all must stay":                 {upBudget("web", "web", 2, 2, 0), two, []*corev1.Node{n1, n2}, "all 2 pods", true},
		"all must stay, during rollout": {surging, two, []*corev1.Node{n1, n2}, "all 2 pods", true},
		"one worker node":               {upBudget("web", "web", 2, 1, 1), two, []*corev1.Node{n1}, "", false},
		"one worker and control plane":  {upBudget("web", "web", 2, 1, 1), two, []*corev1.Node{n1, plane}, "", false},
		"pinned to one node":            {upBudget("web", "web", 2, 1, 1), []*corev1.Pod{pinned, pinned2}, []*corev1.Node{n1, n2}, "no node other than n1 (node selector kubernetes.io/hostname=n1)", false},
		"pinned, drain is stuck":        {upBudget("web", "web", 2, 1, 0), []*corev1.Pod{waiting, pinned}, []*corev1.Node{n1, n2}, "no node other than n1", false},
		"kept off the other by a taint": {upBudget("web", "web", 2, 1, 1), two, []*corev1.Node{n1, gpu}, "no node other than n1 (the others have taints", false},
		"another node":                  {upBudget("web", "web", 2, 1, 1), two, []*corev1.Node{n1, n2}, "", false},
		"another node, cordoned now":    {upBudget("web", "web", 2, 1, 1), two, []*corev1.Node{n1, closed}, "", false},
		"a pod is unhealthy right now":  {upBudget("web", "web", 3, 2, 0), []*corev1.Pod{web("n1", "web-1"), web("n2", "web-2")}, []*corev1.Node{n1, n2}, "", false},
		"scaled to zero":                {upBudget("web", "web", 0, 1, 0), nil, []*corev1.Node{n1}, "", false},
		"not worked out yet":            {unread, one, []*corev1.Node{n1, n2}, "", false},
		"a Job, until it is done":       {upBudget("web", "web", 1, 1, 0), []*corev1.Pod{upPod("Job", "web", "web-1", "n1", "1m")}, []*corev1.Node{n1}, "", false},
		"on a DaemonSet":                {upBudget("web", "web", 1, 1, 0), []*corev1.Pod{upPod("DaemonSet", "web", "web-1", "n1", "1m")}, []*corev1.Node{n1}, "", false},
	} {
		why, always := strictBudget(c.b, c.pods, c.nodes, map[string]int32{"ReplicaSet/shop/web": c.b.Status.ExpectedPods})
		if (why == "") != (c.want == "") || !strings.Contains(why, c.want) || always != c.always {
			t.Errorf("%s: %q %v, want %q %v", name, why, always, c.want, c.always)
		}
	}
}

// A rollout that is stuck half way: the ReplicaSets want one pod, the Deployment three.
func TestStrictBudgetDuringRollout(t *testing.T) {
	hash := "5d9f"
	p := upPod("ReplicaSet", "web-"+hash, "web-5d9f-1", "n1", "1m")
	p.Labels = map[string]string{"app": "web", "pod-template-hash": hash}
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.5"), upNode("n2", "z1", "v1.33.5")}
	asked := map[string]int32{"Deployment/shop/web": 3}
	b := upBudget("web", "web", 1, 2, 0)
	if why, _ := strictBudget(b, []*corev1.Pod{p}, nodes, asked); why != "" {
		t.Errorf("2 of 3 isn't too strict: %s", why)
	}
	b.Status.DesiredHealthy = 3
	if why, always := strictBudget(b, []*corev1.Pod{p}, nodes, asked); !always || !strings.Contains(why, "all 3 pods") {
		t.Errorf("got %q %v", why, always)
	}
}

// db-1 isn't ready, so db-2 doesn't exist yet and Kubernetes counts two pods.
func TestStrictBudgetStatefulSetStarting(t *testing.T) {
	pods := []*corev1.Pod{upPod("StatefulSet", "db", "db-0", "n1", "1m"), upPod("StatefulSet", "db", "db-1", "n2", "1m")}
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.5"), upNode("n2", "z1", "v1.33.5")}
	b := upBudget("db", "db", 2, 2, 0)
	if why, _ := strictBudget(b, pods, nodes, map[string]int32{"StatefulSet/shop/db": 3}); why != "" {
		t.Errorf("2 of 3 isn't too strict: %s", why)
	}
	if why, _ := strictBudget(b, pods, nodes, nil); why != "" {
		t.Errorf("not certain without knowing how many pods are asked for: %s", why)
	}
	if why, _ := strictBudget(b, pods, nil, map[string]int32{"StatefulSet/shop/db": 2}); why == "" {
		t.Error("all pods must stay up, and that needs no nodes to know")
	}
}

func TestJudgeBudgets(t *testing.T) {
	table := &metav1.Table{ColumnDefinitions: []metav1.TableColumnDefinition{{Name: "Name"}, {Name: "Min Available"}, {Name: "Age"}}}
	for _, b := range []*policyv1.PodDisruptionBudget{upBudget("strict", "web", 1, 1, 0), upBudget("fine", "api", 3, 1, 2)} {
		b.Status.Conditions = []metav1.Condition{{Type: "DisruptionAllowed", Status: "True"}}
		raw, _ := json.Marshal(b)
		table.Rows = append(table.Rows, metav1.TableRow{Cells: []any{b.Name, "1", "1d"}, Object: runtime.RawExtension{Raw: raw}})
	}
	cols, rows := tableRows(table, genericBuiltins["pdbs"].res)
	cols = judgeBudgets(table, cols, rows, []*corev1.Pod{upPod("ReplicaSet", "web", "web-1", "n1", "1m"), upPod("ReplicaSet", "api", "api-1", "n1", "1m")}, []*corev1.Node{upNode("n1", "z1", "v1.33.5"), upNode("n2", "z1", "v1.33.5")}, map[string]int32{"ReplicaSet/shop/web": 1, "ReplicaSet/shop/api": 3})
	if len(cols) != 2 || cols[1] != "Why" {
		t.Fatalf("columns %v", cols)
	}
	if rows[0].Status != tooStrict || rows[0].Health != HealthBad || rows[0].Cols[1] == "" {
		t.Errorf("strict: %+v", rows[0])
	}
	if rows[1].Status != "Disruptions allowed" || rows[1].Cols[1] != "" {
		t.Errorf("fine: %+v", rows[1])
	}
}
