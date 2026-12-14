package monitor

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

func testNode(name, pool string, ready bool, cpu, mem string) *corev1.Node {
	st := corev1.ConditionFalse
	if ready {
		st = corev1.ConditionTrue
	}
	rl := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"agentpool": pool}},
		Status: corev1.NodeStatus{Capacity: rl, Allocatable: rl,
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: st}}},
	}
}

func TestClusterSummarySumsNodesAndPools(t *testing.T) {
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	for _, n := range []*corev1.Node{
		testNode("a", "system", true, "2", "4Gi"),
		testNode("b", "user", true, "4", "8Gi"),
		testNode("c", "user", false, "4", "8Gi"),
	} {
		if err := idx.Add(n); err != nil {
			t.Fatal(err)
		}
	}
	c := &cluster{name: "c", nodes: corelisters.NewNodeLister(idx)}

	s := c.clusterInfo(map[string]ResourceNumbers{"a": {CPU: 500, Memory: 1 << 30}, "b": {CPU: 1000, Memory: 2 << 30}})
	if len(s.Nodes) != 3 || s.Ready != 2 {
		t.Fatalf("nodes %d ready %d", len(s.Nodes), s.Ready)
	}
	if s.Total.CPULim != 10000 || s.Total.MemLim != 20<<30 || s.Total.CPU != 1500 || s.Total.Mem != 3<<30 {
		t.Fatalf("totals: %+v", s.Total)
	}
	if s.Total.CPUReq != -1 {
		t.Fatalf("requests should be unknown while pods aren't loaded: %+v", s.Total)
	}
	if got := poolsCell(s.Pools); got != "system ×1, user ×2" {
		t.Fatalf("pools cell: %q", got)
	}
	if s.Pools[1].Ready != 1 {
		t.Fatalf("user pool ready: %+v", s.Pools[1])
	}

	r := c.clusterRow(nil)
	if r.Status != "2 of 3 nodes ready" || r.Health != HealthWarn || r.Usage.CPU != -1 || r.Cols[0] != "3" {
		t.Fatalf("row without metrics: %+v %+v", r, r.Usage)
	}
}
