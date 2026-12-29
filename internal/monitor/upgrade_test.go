package monitor

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/dlebee/k8s-buddy/internal/alert"
)

var upNow = time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)

func upNode(name, zone, kubelet string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(upNow.Add(-100 * time.Hour)),
			Labels: map[string]string{"agentpool": "a", zoneLabel: zone, corev1.LabelHostname: name}},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"), corev1.ResourcePods: resource.MustParse("30")},
			NodeInfo:    corev1.NodeSystemInfo{KubeletVersion: kubelet, OSImage: "Example Linux 1", KernelVersion: "6.1.0"},
			Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
}

func upPod(kind, workload, name, node, cpu string) *corev1.Pod {
	yes := true
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, UID: types.UID(name), Labels: map[string]string{"app": workload},
			OwnerReferences: []metav1.OwnerReference{{Kind: kind, Name: workload, Controller: &yes}}},
		Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "c",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
}

func upBudget(name, app string, expected, desired, allowed int32) *policyv1.PodDisruptionBudget {
	m := intstr.FromInt32(desired)
	return &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name},
		Spec:   policyv1.PodDisruptionBudgetSpec{MinAvailable: &m, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}},
		Status: policyv1.PodDisruptionBudgetStatus{ExpectedPods: expected, DesiredHealthy: desired, CurrentHealthy: expected, DisruptionsAllowed: allowed}}
}

// upDisk mounts a claim on the pod, bound to a volume that can attach in the given zones.
func upDisk(p *corev1.Pod, sku string, zones ...string) (*corev1.PersistentVolumeClaim, *corev1.PersistentVolume, *storagev1.StorageClass) {
	claim := "data-" + p.Name
	p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}})
	class := strings.ToLower(strings.ReplaceAll(sku, "_", "-"))
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: p.Namespace, Name: claim},
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-" + p.Name, StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}}}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-" + p.Name},
		Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "disk.example.com"}}}}
	sel := &corev1.NodeSelector{}
	for _, z := range zones { // as the Azure driver writes them: a term per zone
		sel.NodeSelectorTerms = append(sel.NodeSelectorTerms, corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: zoneLabel, Operator: corev1.NodeSelectorOpIn, Values: []string{z}}}})
	}
	pv.Spec.NodeAffinity = &corev1.VolumeNodeAffinity{Required: sel}
	return pvc, pv, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: class}, Parameters: map[string]string{"skuname": sku}}
}

func noCSI(string) *storagev1.CSINode { return nil }

func drainOf(t *testing.T, d NodeDrain, pod string) DrainPod {
	t.Helper()
	i := slices.IndexFunc(d.Pods, func(p DrainPod) bool { return p.Name == pod })
	if i < 0 {
		t.Fatalf("pod %s not in %+v", pod, d)
	}
	return d.Pods[i]
}

func TestDrainDisksFollowTheirZones(t *testing.T) {
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z2", "v1.33.1")}
	lrs, zrs := upPod("StatefulSet", "db", "db-0", "n1", "100m"), upPod("StatefulSet", "store", "store-0", "n1", "100m")
	c1, v1, s1 := upDisk(lrs, "Premium_LRS", "z1")
	c2, v2, s2 := upDisk(zrs, "Premium_ZRS", "z1", "z2")
	s := newDrainState(nodes, []*corev1.Pod{lrs, zrs}, []*corev1.PersistentVolumeClaim{c1, c2}, []*corev1.PersistentVolume{v1, v2}, []*storagev1.StorageClass{s1, s2}, nil, noCSI)
	d := s.drain("n1")
	p := drainOf(t, d, "db-0")
	if p.Verdict != drainWaits || p.To != "" || !strings.Contains(p.Why, "one zone (z1)") || p.Volumes[0].Redundancy != "LRS" || p.Volumes[0].Reach != reachZone {
		t.Errorf("LRS disk with no other node in its zone: %+v", p)
	}
	if p := drainOf(t, d, "store-0"); p.Verdict != drainMoves || p.To != "n2" || p.Volumes[0].Redundancy != "ZRS" || p.Volumes[0].Reach != reachZones {
		t.Errorf("ZRS disk should follow to the other zone: %+v", p)
	}
	// Another node in the zone: the LRS disk can go there.
	s = newDrainState(append(nodes, upNode("n3", "z1", "v1.33.1")), []*corev1.Pod{lrs}, []*corev1.PersistentVolumeClaim{c1}, []*corev1.PersistentVolume{v1}, nil, nil, noCSI)
	if p := drainOf(t, s.drain("n1"), "db-0"); p.Verdict != drainMoves || p.To != "n3" || !p.Single {
		t.Errorf("same zone: %+v", p)
	}
	// A disk that is part of the node.
	v1.Spec.NodeAffinity.Required.NodeSelectorTerms[0].MatchExpressions[0] = corev1.NodeSelectorRequirement{Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{"n1"}}
	if p := drainOf(t, s.drain("n1"), "db-0"); p.Verdict != drainLost {
		t.Errorf("local disk: %+v", p)
	}
}

func TestDrainBudgets(t *testing.T) {
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z1", "v1.33.1")}
	pods := []*corev1.Pod{upPod("ReplicaSet", "web", "web-1", "n1", "10m"), upPod("ReplicaSet", "web", "web-2", "n1", "10m"),
		upPod("ReplicaSet", "api", "api-1", "n1", "10m"), upPod("ReplicaSet", "free", "free-1", "n1", "10m"),
		upPod("ReplicaSet", "two", "two-1", "n1", "10m"), upPod("DaemonSet", "agent", "agent-1", "n1", "10m")}
	d := newDrainState(nodes, pods, nil, nil, nil, []*policyv1.PodDisruptionBudget{upBudget("web", "web", 2, 1, 1), upBudget("api", "api", 1, 1, 0),
		upBudget("two-a", "two", 1, 0, 1), upBudget("two-b", "two", 1, 0, 1)}, noCSI).drain("n1")
	if d.Verdict != drainBlocked || len(d.Pods) != 5 { // the DaemonSet pod stays
		t.Fatalf("got %+v", d)
	}
	for pod, want := range map[string]string{"web-1": drainMoves, "web-2": drainMoves, "api-1": drainBlocked, "free-1": drainMoves, "two-1": drainBlocked} {
		if p := drainOf(t, d, pod); p.Verdict != want {
			t.Errorf("%s: got %+v, want %s", pod, p, want)
		}
	}
	if !slices.Equal(d.OneByOne, []string{"shop/web"}) {
		t.Errorf("one by one: %v", d.OneByOne)
	}
}

func TestBudgetVerdict(t *testing.T) {
	unhealthy := upBudget("b", "a", 3, 2, 0)
	unhealthy.Status.CurrentHealthy = 2
	stale := upBudget("b", "a", 3, 2, 1)
	stale.Generation = 2
	for want, b := range map[string]*policyv1.PodDisruptionBudget{"never": upBudget("b", "a", 3, 3, 0), "now": unhealthy, "ok": upBudget("b", "a", 3, 2, 1), "unused": upBudget("b", "a", 0, 1, 0)} {
		if got, why := budgetVerdict(b); got != want {
			t.Errorf("got %s (%s), want %s", got, why, want)
		}
	}
	// All must stay up, but an extra pod is running: Kubernetes allows one eviction.
	if got, _ := budgetVerdict(upBudget("b", "a", 3, 3, 1)); got != "ok" {
		t.Errorf("an extra pod is up: %s", got)
	}
	// Two budgets on one pod are refused, unless the pod never started.
	two := newDrainState(nil, nil, nil, nil, nil, []*policyv1.PodDisruptionBudget{upBudget("b1", "a", 3, 2, 1), upBudget("b2", "a", 3, 2, 1)}, noCSI).budgets
	p := upPod("ReplicaSet", "a", "a-1", "n1", "100m")
	for phase, want := range map[corev1.PodPhase]bool{corev1.PodRunning: false, corev1.PodPending: true} {
		p.Status.Phase = phase
		if ok, _, _ := evictable(p, two, map[*policyv1.PodDisruptionBudget]int32{}); ok != want {
			t.Errorf("two budgets, pod %s: evictable %v, want %v", phase, ok, want)
		}
	}
	if got, _ := budgetVerdict(stale); got != "now" {
		t.Errorf("a budget not worked out yet: %s", got)
	}
}

// A pod whose disk is in one zone, on the only node there: stuck if its pool can bring the new node up
// in another zone, only down for a while if the pool is fixed to that zone.
func TestUpgradeRisks(t *testing.T) {
	check := func(name string, fixed bool, sku string, volZones []string, phases map[string]string, want ...string) {
		t.Helper()
		nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z2", "v1.33.1")}
		if fixed {
			nodes[1].Labels["agentpool"] = "b"
		}
		db, api := upPod("StatefulSet", "db", "db-0", "n1", "100m"), upPod("ReplicaSet", "api", "api-1", "n1", "100m")
		pvc, pv, class := upDisk(db, sku, volZones...)
		st := newDrainState(nodes, []*corev1.Pod{db, api}, []*corev1.PersistentVolumeClaim{pvc}, []*corev1.PersistentVolume{pv}, []*storagev1.StorageClass{class},
			[]*policyv1.PodDisruptionBudget{upBudget("api", "api", 1, 1, 0)}, noCSI)
		var got []string
		for _, r := range st.risks(phases, map[string]NodeDrain{"n1": st.drain("n1"), "n2": st.drain("n2")}) {
			got = append(got, r.Level+" "+r.Kind+" "+r.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	check("pool over two zones", false, "Premium_LRS", []string{"z1"}, nil, "stuck budget api", "stuck zone db-0")
	check("pool fixed to the zone", true, "Premium_LRS", []string{"z1"}, nil, "note zone db-0", "stuck budget api")
	check("disk in both zones", false, "Premium_ZRS", []string{"z1", "z2"}, nil, "stuck budget api")
	check("node already upgraded", false, "Premium_LRS", []string{"z1"}, map[string]string{"n1": phaseDone})
}

// Three pods, two must stay up, one isn't ready. That passes while it is starting, not once it fails to.
func TestBudgetWaitsForAStartingPod(t *testing.T) {
	for name, c := range map[string]struct {
		age     time.Duration
		waiting string
		want    string
	}{
		"starting":         {time.Minute, "ContainerCreating", drainHeld},
		"crashing":         {time.Minute, "CrashLoopBackOff", drainBlocked},
		"never gets ready": {time.Hour, "", drainBlocked},
	} {
		var pods []*corev1.Pod
		for _, n := range []string{"n1", "n2", "n3"} {
			pods = append(pods, upPod("ReplicaSet", "api", "api-"+n, n, "100m"))
		}
		late := pods[2]
		late.CreationTimestamp = metav1.NewTime(upNow.Add(-c.age))
		late.Status.Conditions = nil
		late.Status.ContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: c.waiting}}}}
		b := upBudget("api", "api", 3, 2, 0)
		b.Status.CurrentHealthy = 2
		st := newDrainState([]*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z1", "v1.33.1"), upNode("n3", "z1", "v1.33.1")}, pods, nil, nil, nil, []*policyv1.PodDisruptionBudget{b}, noCSI)
		st.now = upNow
		p := drainOf(t, st.drain("n1"), "api-n1")
		if p.Verdict != c.want || !strings.Contains(p.Why, "api-n3") {
			t.Errorf("%s: got %s (%s), want %s", name, p.Verdict, p.Why, c.want)
		}
		level := map[string]string{drainHeld: "note", drainBlocked: "stuck"}[c.want]
		if r := st.risks(nil, map[string]NodeDrain{"n1": st.drain("n1")}); len(r) != 1 || r[0].Level != level {
			t.Errorf("%s: risks %+v, want one %s", name, r, level)
		}
	}
}

func TestDrainFollowsSchedulingRules(t *testing.T) {
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z2", "v1.33.1"), upNode("n3", "z3", "v1.33.1")}
	mk := func(change func(*corev1.Pod)) []*corev1.Pod {
		var out []*corev1.Pod
		for i, n := range []string{"n1", "n2", "n3"} {
			p := upPod("ReplicaSet", "web", "web-"+string(rune('1'+i)), n, "100m")
			change(p)
			out = append(out, p)
		}
		return out
	}
	sel := &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}
	drain := func(pods []*corev1.Pod) DrainPod {
		return drainOf(t, newDrainState(nodes, pods, nil, nil, nil, nil, noCSI).drain("n1"), "web-1")
	}
	if p := drain(mk(func(*corev1.Pod) {})); p.Verdict != drainMoves {
		t.Errorf("no rules: %+v", p)
	}
	anti := mk(func(p *corev1.Pod) {
		p.Spec.Affinity = &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{LabelSelector: sel, TopologyKey: corev1.LabelHostname}}}}
	})
	if p := drain(anti); p.Verdict != drainWaits || !strings.Contains(p.Why, "anti-affinity") || !slices.Contains(p.Rules, "never two on one node") {
		t.Errorf("anti-affinity: %+v", p)
	}
	// Skew 1 over zones: the emptied zone still counts with zero pods, so a second one elsewhere is refused…
	honor := corev1.NodeInclusionPolicyHonor
	spread := func(policy *corev1.NodeInclusionPolicy) []*corev1.Pod {
		return mk(func(p *corev1.Pod) {
			p.Spec.TopologySpreadConstraints = []corev1.TopologySpreadConstraint{{MaxSkew: 1, TopologyKey: zoneLabel, WhenUnsatisfiable: corev1.DoNotSchedule, LabelSelector: sel, NodeTaintsPolicy: policy}}
		})
	}
	if p := drain(spread(nil)); p.Verdict != drainWaits || !strings.Contains(p.Why, "topology spread") {
		t.Errorf("spread: %+v", p)
	}
	// …unless the constraint leaves cordoned nodes out.
	if p := drain(spread(&honor)); p.Verdict != drainMoves {
		t.Errorf("spread honouring taints: %+v", p)
	}
	if p := drain(mk(func(p *corev1.Pod) {
		p.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU] = resource.MustParse("1500m")
	})); p.Verdict != drainWaits || !strings.Contains(p.Why, "no room") {
		t.Errorf("no room: %+v", p)
	}
}

func TestUpgradeState(t *testing.T) {
	old, new := "v1.33.1", "v1.34.2"
	set := func(kubelets ...string) []*corev1.Node {
		var out []*corev1.Node
		for i, k := range kubelets {
			out = append(out, upNode("n"+string(rune('1'+i)), "z1", k))
		}
		return out
	}
	is := func(name string, nodes []*corev1.Node, f upgradeFacts, state string, phases ...string) {
		t.Helper()
		s := upgradeState(nodes, f, upNow)
		if s.State != state {
			t.Errorf("%s: state %s, want %s (%v)", name, s.State, state, s.Signals)
		}
		for i, p := range phases {
			if got := s.phases[nodes[i].Name]; got != p {
				t.Errorf("%s: %s is %s, want %s", name, nodes[i].Name, got, p)
			}
		}
	}
	is("quiet", set(old, old), upgradeFacts{version: old}, "idle", "idle", "idle")
	is("patch behind only", set("v1.33.0", "v1.33.0"), upgradeFacts{version: old}, "idle")
	is("nodes behind", set(old, old), upgradeFacts{version: new}, "behind", "waiting", "waiting")
	is("control plane just upgraded", set(old, old), upgradeFacts{version: new, cpFrom: old, cpAt: upNow.Add(-time.Minute)}, "upgrading")
	is("paused", set(new, old), upgradeFacts{version: old}, "mixed", "done", "waiting")

	n := set(new, old, old, old)
	n[0].CreationTimestamp = metav1.NewTime(upNow.Add(-2 * time.Minute))
	n[1].Spec.Unschedulable, n[2].Spec.Unschedulable = true, true
	is("rolling", n, upgradeFacts{version: new, left: map[string]int{"n2": 3}}, "upgrading", "done", "draining", "drained", "waiting")

	n = set(old, old)
	n[0].Spec.Unschedulable = true
	is("one cordoned node", n, upgradeFacts{version: old}, "draining", "drained", "idle")
	n = set(old, old)
	n[0].Spec.Taints = []corev1.Taint{{Key: "karpenter.sh/disrupted", Effect: corev1.TaintEffectNoSchedule}}
	is("replaced by an autoscaler", n, upgradeFacts{version: old, left: map[string]int{"n1": 1}}, "draining", "draining")

	// Kernels differ for good after patching in place; only a pool being worked on counts them.
	n = set(old, old)
	n[0].Status.NodeInfo.KernelVersion = "6.1.9"
	is("kernels differ", n, upgradeFacts{version: old}, "idle", "idle", "idle")
	is("kernel patching", n, upgradeFacts{version: old, changed: map[string]time.Time{"n1": upNow.Add(-time.Minute)}}, "upgrading", "done", "waiting")

	// A new node image under the same Kubernetes version and OS name.
	n = set(old, old)
	n[0].Labels["kubernetes.azure.com/node-image-version"], n[1].Labels["kubernetes.azure.com/node-image-version"] = "example-2", "example-1"
	n[0].CreationTimestamp = metav1.NewTime(upNow.Add(-time.Minute))
	is("node image", n, upgradeFacts{version: old}, "upgrading", "done", "waiting")
}

func TestUpgradeTrackerMoves(t *testing.T) {
	tr := newUpgradeTracker()
	a, b := upPod("ReplicaSet", "web", "web-a", "n1", "1m"), upPod("ReplicaSet", "web", "web-b", "n1", "1m")
	tr.podLeft(a, upNow)
	tr.podLeft(a, upNow.Add(time.Second)) // its deletion, after its termination was seen
	tr.podLeft(b, upNow.Add(time.Second))
	tr.podLeft(upPod("DaemonSet", "agent", "agent-1", "n1", "1m"), upNow)
	if len(tr.moves) != 2 {
		t.Fatalf("moves: %d", len(tr.moves))
	}
	earlier := upPod("ReplicaSet", "web", "web-old", "n2", "1m")
	earlier.CreationTimestamp = metav1.NewTime(upNow.Add(-time.Hour))
	tr.podSeen(earlier, upNow)
	next := upPod("ReplicaSet", "web", "web-c", "", "1m")
	next.CreationTimestamp, next.Status = metav1.NewTime(upNow), corev1.PodStatus{Phase: corev1.PodPending}
	tr.podSeen(next, upNow.Add(2*time.Second))
	if m := tr.moves[0]; m.NewPod != "web-c" || m.To != "" || !m.ReadyAt.IsZero() || tr.moves[1].NewPod != "" {
		t.Fatalf("pending replacement: %+v %+v", m, tr.moves[1])
	}
	tr.podDeleted(next) // gone before it was ready: the one after takes its place
	done := upPod("ReplicaSet", "web", "web-d", "n2", "1m")
	done.CreationTimestamp = metav1.NewTime(upNow)
	tr.podSeen(done, upNow.Add(30*time.Second))
	if m := tr.moves[0]; m.NewPod != "web-d" || m.To != "n2" || m.ReadyAt.Sub(m.LeftAt) != 30*time.Second {
		t.Fatalf("ready replacement: %+v", m)
	}
	tr.podSeen(done, upNow.Add(time.Minute)) // it isn't the other one's replacement too
	if tr.moves[1].NewPod != "" || len(tr.open["shop/ReplicaSet/web"]) != 1 {
		t.Fatalf("second move: %+v", tr.moves[1])
	}
}

func TestUpgradeRunRemembersTheWorstMoment(t *testing.T) {
	tr := newUpgradeTracker()
	door := func(ready int, addr string) []ExposureEntry {
		w := ExposureWorkload{Kind: "Deployment", Name: "ingress", Ready: ready, Total: 2, Pods: []ExposurePod{{Name: "i-1", Node: "n1"}, {Name: "i-2", Node: "n2"}}}
		return []ExposureEntry{{Kind: "controller", Namespace: "shop", Name: "ingress", Addresses: []string{addr}, Workloads: []ExposureWorkload{w}}}
	}
	at := func(s int) time.Time { return upNow.Add(time.Duration(s) * time.Second) }
	tr.observe(false, nil, at(0))
	if tr.run != nil {
		t.Fatal("a run without an upgrade")
	}
	tr.observe(true, door(2, "192.0.2.1"), at(1))
	tr.observe(true, door(0, "192.0.2.1"), at(10))
	tr.observe(true, door(2, "192.0.2.2"), at(22))
	st := newDrainState([]*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z2", "v1.33.1")}, nil, nil, nil, nil, nil, noCSI)
	e := checkEntry(door(2, "192.0.2.2")[0], st, tr.entries["controller/shop/ingress"], at(30))
	if e.Least != 0 || e.DownSec != 12 || e.Health != "bad" || !strings.Contains(strings.Join(e.Notes, " "), "changed from 192.0.2.1") {
		t.Errorf("got %+v", e)
	}
	// A pause between two nodes doesn't end the run; a long quiet time does.
	tr.observe(false, door(2, "192.0.2.2"), at(300))
	if !tr.run.Ended.IsZero() {
		t.Error("ended during a pause")
	}
	tr.observe(false, door(2, "192.0.2.2"), at(22).Add(runQuiet))
	if tr.run.Ended != at(22) {
		t.Errorf("ended %v", tr.run.Ended)
	}
	one := door(1, "192.0.2.1")
	one[0].Workloads[0].Total, one[0].Workloads[0].Pods = 1, one[0].Workloads[0].Pods[:1]
	if e := checkEntry(one[0], st, nil, at(0)); e.Health != "warn" || e.Least != -1 {
		t.Errorf("single pod: %+v", e)
	}
}

// Three nodes, one after the other. What a drained node's pods land on is old for the first ones, so
// some move twice; a pod that fits on no other node waits for its own to come back and moves once.
func TestRollingMoves(t *testing.T) {
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.33.1"), upNode("n2", "z1", "v1.33.1"), upNode("n3", "z1", "v1.33.1")}
	var pods []*corev1.Pod
	for _, n := range []string{"n1", "n2", "n3"} {
		pods = append(pods, upPod("ReplicaSet", "web", "web-"+n, n, "100m"), upPod("DaemonSet", "agent", "agent-"+n, n, "100m"))
	}
	pinned := upPod("StatefulSet", "db", "db-0", "n3", "100m")
	pinned.Spec.NodeSelector = map[string]string{corev1.LabelHostname: "n3"}
	st := newDrainState(nodes, append(pods, pinned), nil, nil, nil, nil, noCSI)
	moves, ahead := st.rollingMoves(nil, nil)
	// web-n1 goes to n2, which is emptied next: then both go to n1, the empty one. n3's go last.
	want := map[types.UID]int{"web-n1": 2, "web-n2": 1, "web-n3": 1, "db-0": 1}
	if ahead != 3 || !maps.Equal(moves, want) {
		t.Errorf("got %v over %d nodes, want %v", moves, ahead, want)
	}
	if m := countMoves(st, nil, nil, 0, 0, 0); m.ToGo != 5 || m.Pods != 4 || m.Again != 1 || m.Most != 2 {
		t.Errorf("not started: %+v", m)
	}
	// n1 is emptied and still cordoned: it is back, and open, before n2's turn. So n2's pods go there.
	nodes[0].Spec.Unschedulable = true
	nodes[0].Spec.Taints = []corev1.Taint{{Key: corev1.TaintNodeUnschedulable, Effect: corev1.TaintEffectNoSchedule}}
	emptied := newDrainState(nodes, []*corev1.Pod{pods[2], pods[4]}, nil, nil, nil, nil, noCSI)
	if m := countMoves(emptied, map[string]string{"n1": phaseDrained}, nil, 1, 1, 0); m.ToGo != 2 || m.Again != 0 {
		t.Errorf("first node emptied: %+v", m)
	}
	nodes[0].Spec = corev1.NodeSpec{}
	// n1 is done, before k8s-buddy was watching: counted as an average node.
	if m := countMoves(st, map[string]string{"n1": phaseDone}, nil, 0, 0, 1); m.ToGo != 3 || m.Unseen != 1 {
		t.Errorf("one node done: %+v", m)
	}
	if m := countMoves(st, map[string]string{"n1": phaseDone, "n2": phaseDone, "n3": phaseDone}, nil, 5, 3, 0); m.ToGo != 0 || m.Moved != 5 {
		t.Errorf("all done: %+v", m)
	}
}

// The end of an upgrade: every node of the pool has the new version, and only what was watched tells
// that it was upgraded. Another pool isn't part of it.
func TestUpgradeStateAtTheEnd(t *testing.T) {
	nodes := []*corev1.Node{upNode("n1", "z1", "v1.34.0"), upNode("n2", "z1", "v1.34.0"), upNode("n3", "z1", "v1.34.0"), upNode("o1", "z1", "v1.34.0")}
	nodes[3].Labels["agentpool"] = "other"
	check := func(name string, f upgradeFacts, state string, done, scope int) UpgradeSummary {
		t.Helper()
		f.version = "v1.34.0"
		s := upgradeState(nodes, f, upNow)
		if s.State != state || s.Done != done || s.Scope != scope {
			t.Errorf("%s: got %s, %d of %d; want %s, %d of %d", name, s.State, s.Done, s.Scope, state, done, scope)
		}
		return s
	}
	ran := map[string]bool{"a": true}
	check("not watched", upgradeFacts{}, "idle", 0, 4)
	check("pods still starting", upgradeFacts{pools: ran, settling: 2}, "finishing", 3, 3)
	check("control plane upgraded lately", upgradeFacts{pools: ran, cpFrom: "v1.33.1", cpAt: upNow.Add(-time.Minute)}, "complete", 3, 3)
	s := check("all settled", upgradeFacts{pools: ran}, "complete", 3, 3)
	if n := s.next(); n.State != "idle" || n.Done != 0 || n.Scope != 4 || len(n.phases) != 0 {
		t.Errorf("simulating the next one: %+v", n)
	}
	check("a drain without an upgrade", upgradeFacts{settling: 1}, "finishing", 0, 4)
	nodes[2].Spec.Unschedulable = true
	check("spare node being removed", upgradeFacts{pools: ran, left: map[string]int{"n3": 2}}, "finishing", 3, 3)
	if s := upgradeState(nodes, upgradeFacts{version: "v1.34.0", pools: ran, left: map[string]int{"n3": 2}}, upNow); s.phases["n3"] != phaseDraining || !s.apart["o1"] {
		t.Errorf("spare node: %+v", s)
	}
}

// Watched only from halfway through a node image upgrade: the newer image is the target, even on the
// oldest node.
func TestUpgradeTargetIsTheNewerImage(t *testing.T) {
	var nodes []*corev1.Node
	for i, img := range []string{"linux-202601.10.0", "linux-202601.9.0", "linux-202512.30.1"} {
		n := upNode("n"+string(rune('1'+i)), "z1", "v1.34.0")
		n.CreationTimestamp = metav1.NewTime(upNow.Add(time.Duration(i-100) * time.Hour))
		n.Labels[imageLabels[0]] = img
		nodes = append(nodes, n)
	}
	s := upgradeState(nodes, upgradeFacts{version: "v1.34.0"}, upNow)
	if s.phases["n1"] != phaseDone || s.phases["n2"] != phaseWaiting || s.phases["n3"] != phaseWaiting {
		t.Errorf("got %v", s.phases)
	}
	// Image IDs say nothing about age: the kernel does.
	if newerBuild(nodeBuild{image: "ami-0ab", kernel: "6.1.10-1"}, nodeBuild{image: "ami-0ff", kernel: "6.1.9-3"}) <= 0 || newerBuild(nodeBuild{image: "ami-0ab"}, nodeBuild{image: "ami-0ff"}) != 0 {
		t.Error("image IDs")
	}
}

func TestUpgradePods(t *testing.T) {
	gone, starting, pending := upPod("ReplicaSet", "web", "b-leaving", "n1", "1m"), upPod("ReplicaSet", "web", "c-starting", "n1", "1m"), upPod("ReplicaSet", "web", "d-pending", "", "1m")
	gone.DeletionTimestamp = &metav1.Time{Time: upNow}
	starting.Status.Conditions = nil
	done := upPod("Job", "job", "e-done", "n1", "1m")
	done.Status.Phase = corev1.PodSucceeded
	var got []string
	for _, p := range upgradePods([]*corev1.Pod{pending, done, starting, gone, upPod("ReplicaSet", "web", "a", "n1", "1m"), upPod("DaemonSet", "agent", "f-agent", "n1", "1m"), upPod("DaemonSet", "ingress", "g-ingress", "n1", "1m"), upPod("ReplicaSet", "web", "h-left-behind", "removed", "1m")}, []*corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}}, map[string]bool{"g-ingress": true}) {
		got = append(got, p.Name+" "+p.State+" "+p.Node)
		if p.Workload != "web" && p.Workload != "ingress" {
			t.Errorf("%s is a pod of %q", p.Name, p.Workload)
		}
	}
	if want := []string{"a ready n1", "b-leaving leaving n1", "c-starting starting n1", "d-pending pending ", "g-ingress ready n1"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestTrafficDoors(t *testing.T) {
	in, api := upPod("DaemonSet", "ingress", "in-1", "n1", "1m"), upPod("ReplicaSet", "api", "api-1", "n1", "1m")
	in.Namespace = "edge"
	wl := func(name string, ready bool) []ExposureWorkload {
		return []ExposureWorkload{{Kind: "Deployment", Name: name, Total: 1, Pods: []ExposurePod{{Name: name + "-1", Ready: ready}}}}
	}
	entry := func(change func(*ExposureEntry)) []ExposureEntry {
		e := ExposureEntry{Kind: "controller", Namespace: "edge", Name: "ingress", Type: "LoadBalancer", Addresses: []string{"192.0.2.1"}, Workloads: wl("in", true),
			Ingresses: []ExposureIngress{{Name: "one", TLS: true, Hosts: []string{"a.example.com", "*"}, Services: []ExposureService{{Namespace: "shop", Name: "api", Workloads: wl("api", false)}}},
				{Name: "two", Hosts: []string{"b.example.com"}, Services: []ExposureService{{Namespace: "shop", Name: "api", Workloads: wl("api", false)}}}}}
		change(&e)
		return []ExposureEntry{e, {Kind: "class", Name: "unused"}}
	}
	pods := []*corev1.Pod{in, api}
	doors, used := trafficDoors(entry(func(*ExposureEntry) {}), pods)
	if len(doors) != 1 || doors[0].Problem != "" || !slices.Equal(doors[0].Pods, []string{"in-1"}) || !used["in-1"] || !used["api-1"] {
		t.Fatalf("got %+v %v", doors, used)
	}
	if s := doors[0].Services; len(s) != 1 || !slices.Equal(s[0].URLs, []string{"https://a.example.com", "http://b.example.com"}) || !slices.Equal(s[0].Ingresses, []string{"one", "two"}) || s[0].Total != 1 || len(s[0].Pods) != 0 {
		t.Errorf("a service whose only pod isn't ready: %+v", s)
	}
	for want, change := range map[string]func(*ExposureEntry){
		"It has no address.":         func(e *ExposureEntry) { e.Addresses = nil },
		"None of its pods is ready.": func(e *ExposureEntry) { e.Workloads = wl("in", false) },
		"":                           func(e *ExposureEntry) { e.Kind, e.Workloads = "gateway", nil }, // run from elsewhere
	} {
		if d, _ := trafficDoors(entry(change), pods); d[0].Problem != want {
			t.Errorf("got %q, want %q", d[0].Problem, want)
		}
	}
}

func TestUpgradeNotesServiceOutages(t *testing.T) {
	tr := newUpgradeTracker()
	see := func(sec, web, broken int) {
		svc := func(name string, ready int) ExposureService {
			return ExposureService{Namespace: "shop", Name: name, Workloads: []ExposureWorkload{{Name: name, Ready: ready, Total: 2}}}
		}
		both := []ExposureService{svc("web", web), svc("broken", broken)}
		tr.observe(true, []ExposureEntry{{Kind: "controller", Name: "edge", Ingresses: []ExposureIngress{{Services: both}, {Services: both}}}}, upNow.Add(time.Duration(sec)*time.Second))
	}
	see(0, 2, 0)
	see(3, 0, 0)
	see(6, 0, 0)
	see(12, 1, 0)
	var got []string
	for _, e := range tr.events {
		got = append(got, e.Tone+": "+e.Text)
	}
	if want := []string{"bad: Traffic to shop/web can't get through: none of its pods is ready", "ok: Traffic to shop/web can get through again after 9s"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestSurgeNodes(t *testing.T) {
	node := func(name string, aks bool) *corev1.Node {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"agentpool": "apps"}}}
		n.Status.NodeInfo.KubeletVersion = "v1.33.0"
		if aks {
			n.Labels[aksImageLabel] = "linux-1"
		}
		return n
	}
	at := func(min int) time.Time { return upNow.Add(time.Duration(min) * time.Minute) }
	redo := func(tr *upgradeTracker, n *corev1.Node, min int) {
		cur := n.DeepCopy()
		cur.Status.NodeInfo.KubeletVersion = "v1.34.0"
		tr.nodeUpdated(n, cur, at(min))
	}
	for name, c := range map[string]struct {
		aks  bool
		do   func(*upgradeTracker, *corev1.Node, *corev1.Node)
		want bool
	}{
		"joins first, on AKS":   {true, func(tr *upgradeTracker, _, s *corev1.Node) { tr.nodeAdded(s, at(-1)); tr.observe(true, nil, at(0)) }, true},
		"elsewhere it may stay": {false, func(tr *upgradeTracker, _, s *corev1.Node) { tr.nodeAdded(s, at(-1)); tr.observe(true, nil, at(0)) }, false},
		"elsewhere, once an old node is upgraded in place": {false, func(tr *upgradeTracker, o, s *corev1.Node) {
			tr.nodeAdded(s, at(0))
			tr.observe(true, nil, at(0))
			redo(tr, o, 4)
		}, true},
		"added later, by a scale up": {true, func(tr *upgradeTracker, o, s *corev1.Node) {
			tr.observe(true, nil, at(0))
			redo(tr, o, 4)
			tr.nodeAdded(s, at(6))
		}, false},
		"added long before":    {true, func(tr *upgradeTracker, _, s *corev1.Node) { tr.nodeAdded(s, at(-60)); tr.observe(true, nil, at(0)) }, false},
		"there from the start": {true, func(tr *upgradeTracker, _, _ *corev1.Node) { tr.observe(true, nil, at(0)) }, false},
		"no upgrade":           {true, func(tr *upgradeTracker, _, s *corev1.Node) { tr.nodeAdded(s, at(0)) }, false},
		"a node that was only away": {true, func(tr *upgradeTracker, _, s *corev1.Node) {
			tr.observe(true, nil, at(0))
			tr.nodeGone(s, at(1))
			tr.nodeAdded(s, at(3))
		}, false},
		"it took the place of one that is gone": {true, func(tr *upgradeTracker, o, s *corev1.Node) {
			tr.nodeAdded(s, at(0))
			tr.observe(true, nil, at(0))
			tr.nodeGone(o, at(2))
			tr.observe(true, nil, at(19))
		}, false},
	} {
		tr, old, s := newUpgradeTracker(), node("old", c.aks), node("extra", c.aks)
		c.do(tr, old, s)
		if got := tr.surge([]*corev1.Node{old, s}); got["extra"] != c.want || got["old"] {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestSurgeNodeIsNotCounted(t *testing.T) {
	var nodes []*corev1.Node
	for _, name := range []string{"n1", "n2", "extra"} {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"agentpool": "apps"}}}
		n.Status.NodeInfo.KubeletVersion = "v1.34.0"
		n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		nodes = append(nodes, n)
	}
	f := upgradeFacts{version: "v1.34.0", pools: map[string]bool{"apps": true}, surge: map[string]bool{"extra": true}, left: map[string]int{"extra": 2}}
	for _, step := range []string{"in use", "draining", "empty"} {
		if step == "draining" {
			nodes[2].Spec.Unschedulable = true
		}
		if step == "empty" {
			f.left = nil
		}
		if s := upgradeState(nodes, f, upNow); s.Done != 2 || s.Scope != 2 || s.Surge != 1 || s.Pools[0].Surge != 1 {
			t.Errorf("%s: %d of %d done, %d surge, want 2 of 2 and 1", step, s.Done, s.Scope, s.Surge)
		}
	}
}

// An AKS node image upgrade: the Kubernetes version stays, an extra node joins, and each node is
// drained, rebooted, removed and added again under its name.
func TestNodeImageUpgradeReplacesNodes(t *testing.T) {
	at := func(min int) time.Time { return upNow.Add(time.Duration(min) * time.Minute) }
	node := func(name, image string, min int) *corev1.Node {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(at(min)), Labels: map[string]string{"agentpool": "apps", aksImageLabel: image}}}
		n.Status.NodeInfo.KubeletVersion = "v1.34.0"
		n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		return n
	}
	const from, to = "AKSExample-202601.10.0", "AKSExample-202601.13.0"
	old := func(name string) *corev1.Node { return node(name, from, -9000) }
	for _, seen := range []bool{true, false} { // was k8s-buddy there when the extra node joined
		tr := newUpgradeTracker()
		tr.observe(true, nil, at(0))
		look := func(what string, min, done int, phase string, live ...*corev1.Node) {
			t.Helper()
			all := append(slices.Clone(live), tr.away(live, at(min))...)
			f := upgradeFacts{version: "v1.34.0", pools: tr.pools, changed: tr.changed, surge: tr.surge(all)}
			s := upgradeState(all, f, at(min))
			if s.Done != done || s.Scope != 2 || s.Surge != 1 || !f.surge["n4"] || s.State != "upgrading" || s.phases["n0"] != phase {
				t.Errorf("%s (seen %v): %s, %d of %d, surge %v, n0 %s; want upgrading, %d of 2, n4, %s", what, seen, s.State, s.Done, s.Scope, f.surge, s.phases["n0"], done, phase)
			}
		}
		extra := node("n4", to, 0)
		if seen {
			tr.nodeAdded(extra, at(0))
		}
		n0, n1 := old("n0"), old("n1")
		look("joined", 1, 0, phaseWaiting, n0, n1, extra)
		n0.Spec.Unschedulable = true
		look("emptied", 2, 0, phaseDrained, n0, n1, extra)
		n0.Status.Conditions[0].Status = corev1.ConditionUnknown
		look("rebooting", 3, 0, phaseReplaced, n0, n1, extra)
		tr.nodeGone(n0, at(4))
		look("removed", 5, 0, phaseReplaced, n1, extra)
		back := node("n0", to, 6)
		tr.nodeAdded(back, at(6))
		look("back", 6, 1, phaseDone, back, n1, extra)
		n1.Spec.Unschedulable = true
		tr.nodeGone(n1, at(8))
		look("the last one removed", 9, 1, phaseDone, back, extra)
		n1 = node("n1", to, 10)
		tr.nodeAdded(n1, at(10))
		extra.Spec.Unschedulable = true
		tr.nodeGone(extra, at(12))
		if got := tr.away([]*corev1.Node{back, n1}, at(12)); len(got) != 0 {
			t.Errorf("the extra node is expected back: %v", got[0].Name)
		}
	}
	// A pool made smaller: the node that is gone isn't expected back.
	tr, n0, n1 := newUpgradeTracker(), old("n0"), old("n1")
	n1.Spec.Unschedulable = true
	tr.nodeGone(n1, at(0))
	if got := tr.away([]*corev1.Node{n0}, at(1)); len(got) != 0 {
		t.Error("a node removed by a scale down is expected back")
	}
}

func TestLoadBalancerNames(t *testing.T) {
	const ext, label, inside = "external-dns.alpha.kubernetes.io/hostname", "service.beta.kubernetes.io/azure-dns-label-name", "service.beta.kubernetes.io/azure-load-balancer-internal"
	for name, c := range map[string]struct {
		kind   corev1.ServiceType
		region string
		notes  map[string]string
		want   []string
	}{
		"none":                {"LoadBalancer", "examplewest", nil, nil},
		"external-dns":        {"LoadBalancer", "", map[string]string{ext: "a.example.com., b.example.com,"}, []string{"a.example.com", "b.example.com"}},
		"Azure label":         {"LoadBalancer", "examplewest", map[string]string{label: "shop"}, []string{"shop.examplewest.cloudapp.azure.com"}},
		"both":                {"LoadBalancer", "examplewest", map[string]string{label: "shop", ext: "a.example.com"}, []string{"a.example.com", "shop.examplewest.cloudapp.azure.com"}},
		"label, no region":    {"LoadBalancer", "", map[string]string{label: "shop"}, nil},
		"label, internal":     {"LoadBalancer", "examplewest", map[string]string{label: "shop", inside: "true"}, nil},
		"not a load balancer": {"NodePort", "examplewest", map[string]string{label: "shop"}, nil},
		"Azure in US gov":     {"LoadBalancer", "usgovexample", map[string]string{label: "shop"}, []string{"shop.usgovexample.cloudapp.usgovcloudapi.net"}},
	} {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", Annotations: c.notes}, Spec: corev1.ServiceSpec{Type: c.kind}}
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1", Labels: map[string]string{"topology.kubernetes.io/region": c.region}}}
		doors := []TrafficDoor{{Kind: "lb", Namespace: "shop", Name: "web"}}
		if nameDoors(doors, []*corev1.Service{svc}, []*corev1.Node{node}); !slices.Equal(doors[0].DNS, c.want) {
			t.Errorf("%s: got %v, want %v", name, doors[0].DNS, c.want)
		}
	}
}

func TestFailingPods(t *testing.T) {
	now := time.Now()
	ran := func(d time.Duration) *corev1.ContainerStateRunning {
		return &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(now.Add(-d))}
	}
	crashed := corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}
	for name, c := range map[string]struct {
		status corev1.ContainerStatus
		want   string
	}{
		"waiting":               {corev1.ContainerStatus{RestartCount: 4, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}, LastTerminationState: crashed}, "CrashLoopBackOff"},
		"between two crashes":   {corev1.ContainerStatus{RestartCount: 4, Ready: true, State: corev1.ContainerState{Running: ran(5 * time.Second)}, LastTerminationState: crashed}, "CrashLoopBackOff"},
		"just crashed":          {corev1.ContainerStatus{RestartCount: 4, State: crashed, LastTerminationState: crashed}, "CrashLoopBackOff"},
		"recovered":             {corev1.ContainerStatus{RestartCount: 4, Ready: true, State: corev1.ContainerState{Running: ran(5 * time.Minute)}, LastTerminationState: crashed}, ""},
		"restarted once":        {corev1.ContainerStatus{RestartCount: 1, State: corev1.ContainerState{Running: ran(5 * time.Second)}, LastTerminationState: crashed}, ""},
		"image can't be pulled": {corev1.ContainerStatus{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}, "ImagePullBackOff"},
		"starting":              {corev1.ContainerStatus{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}}, ""},
	} {
		p := upPod("DaemonSet", "agent", "agent-1", "n1", "1m")
		p.Status.Phase, p.Status.ContainerStatuses = corev1.PodRunning, []corev1.ContainerStatus{c.status}
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}}
		got := upgradePods([]*corev1.Pod{p}, []*corev1.Node{n}, nil) // a DaemonSet's pod is only listed when it fails
		if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || got[0].State != "failing" || got[0].Reason != c.want) {
			t.Errorf("%s: got %+v, want %q", name, got, c.want)
		}
	}
}

func TestInitContainerThatMadeIt(t *testing.T) {
	p := upPod("ReplicaSet", "web", "web-1", "n1", "1m")
	p.Status.InitContainerStatuses = []corev1.ContainerStatus{{RestartCount: 3, Ready: true, // waited for a database
		State:                corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}}}
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	if got := upgradePods([]*corev1.Pod{p}, []*corev1.Node{upNode("n1", "z1", "v1.33.5")}, nil); len(got) != 1 || got[0].State != "ready" {
		t.Errorf("got %+v, want a ready pod", got)
	}
}

func TestReplacementEvictedBeforeReady(t *testing.T) {
	tr, now := newUpgradeTracker(), upNow
	pod := func(name, node string, at time.Time) *corev1.Pod {
		p := upPod("Widget", "web", name, node, "1m") // run by an operator: how many it wants isn't known
		p.CreationTimestamp = metav1.NewTime(at)
		p.Status.Conditions = nil
		return p
	}
	tr.podLeft(pod("web-1", "n1", now.Add(-time.Hour)), now)
	two := pod("web-2", "n2", now.Add(time.Second))
	tr.podSeen(two, now.Add(time.Second))
	tr.podLeft(two, now.Add(time.Minute))
	tr.podLeft(two, now.Add(time.Minute)) // its deletion is seen twice
	three := pod("web-3", "n3", now.Add(time.Minute))
	three.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	tr.podSeen(three, now.Add(2*time.Minute))
	open := 0
	for _, l := range tr.open {
		open += len(l)
	}
	if open != 0 || tr.moved != 2 {
		t.Errorf("%d moves still open, want 0; %d moved, want 2", open, tr.moved)
	}
}

func TestVersionFromTwoServers(t *testing.T) {
	c := newCluster("demo-shop", "", nil, alert.NewStore())
	var got []string
	for _, v := range []string{"v1.33.5", "v1.34.1", "v1.33.5", "v1.34.1", "v1.33.5", "v1.33.5", "v1.34.1", "v1.33.5", "v1.33.5", "v1.33.5"} {
		c.onVersion(v)
		got = append(got, c.version[3:5])
	}
	if want := []string{"33", "34", "34", "34", "34", "34", "34", "34", "34", "33"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestUpgradeErrorsBeforeLoaded(t *testing.T) {
	c := newCluster("demo-shop", "", nil, alert.NewStore())
	m := &Manager{running: map[string]*running{"demo-shop": {c: c}}}
	if _, err := m.UpgradeErrors(t.Context(), "demo-shop"); err == nil {
		t.Error("a cluster that isn't loaded yet must say so")
	}
}
