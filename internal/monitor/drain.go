package monitor

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/component-helpers/resource"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	volumehelpers "k8s.io/component-helpers/storage/volume"
)

// What a node upgrade does to the pods on each node, worked out from the pods running now: which
// disruption budget holds the drain up, and where the scheduler could put each pod. Unlike the cost
// simulator, which keeps headroom, this follows the scheduler's own rules: requests against
// allocatable, node selector and affinity, taints, required anti-affinity, DoNotSchedule topology
// spread, the zone a disk lives in and free disk slots. Nothing is changed in the cluster.

const zoneLabel = corev1.LabelTopologyZone

// Where a volume can be attached.
const (
	reachNode    = "node"    // the disk is part of one node
	reachZone    = "zone"    // one zone only (LRS, EBS, a zonal persistent disk)
	reachZones   = "zones"   // several zones (ZRS, a regional persistent disk)
	reachAny     = "any"     // no zone restriction
	reachUnknown = "unknown" // the volume can't be read
)

type DrainVolume struct {
	Claim string `json:"claim"`
	Class string `json:"class,omitempty"`
	// Redundancy is how the storage keeps its copies, when its settings say so: LRS, ZRS, GRS…
	Redundancy string   `json:"redundancy,omitempty"`
	SKU        string   `json:"sku,omitempty"`
	Reach      string   `json:"reach"`
	Zones      []string `json:"zones,omitempty"`
	Shared     bool     `json:"shared,omitempty"` // several nodes can mount it at once (files, NFS)
}

// Pod verdicts, from fine to worst.
const (
	drainMoves   = "moves"   // evicted and fits on another node now
	drainWaits   = "waits"   // evicted, then Pending until a new or upgraded node is there
	drainHeld    = "held"    // a disruption budget refuses it only until a pod that is starting is ready
	drainBlocked = "blocked" // a disruption budget refuses the eviction, and nothing under way changes that
	drainLost    = "lost"    // nothing recreates it, or its data stays behind on the node
)

var drainRank = map[string]int{drainMoves: 0, drainWaits: 1, drainHeld: 2, drainBlocked: 3, drainLost: 4}

type DrainPod struct {
	Namespace string        `json:"namespace"`
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	Workload  string        `json:"workload"`
	Verdict   string        `json:"verdict"`
	Why       string        `json:"why,omitempty"`
	To        string        `json:"to,omitempty"` // the node it would go to
	Budget    string        `json:"budget,omitempty"`
	Single    bool          `json:"single,omitempty"` // the workload's only pod: down while it moves
	Volumes   []DrainVolume `json:"volumes,omitempty"`
	Rules     []string      `json:"rules,omitempty"` // scheduling rules it carries, in words
}

// NodeDrain is the simulated drain of one node, on its own, with every other node as it is now.
type NodeDrain struct {
	Verdict string     `json:"verdict"`
	Pods    []DrainPod `json:"pods"`
	// OneByOne: a budget allows fewer evictions at once than it has pods on this node.
	OneByOne []string `json:"oneByOne,omitempty"`
}

type UpgradeBudget struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Rule      string `json:"rule"` // "minAvailable 2"
	Healthy   int32  `json:"healthy"`
	Desired   int32  `json:"desired"`
	Expected  int32  `json:"expected"`
	Allowed   int32  `json:"allowed"`
	Nodes     int    `json:"nodes"` // nodes its pods run on
	// never: can't allow an eviction even with every pod healthy; now: refuses at the moment;
	// unused: matches no pods; ok.
	Verdict string `json:"verdict"`
	Why     string `json:"why"`
	Ahead   int    `json:"ahead"` // nodes still to be drained that run its pods
}

// UpgradeRisk is one thing that can hold the upgrade up, or keep a pod from coming back.
type UpgradeRisk struct {
	// Level: stuck (the upgrade, or this pod, may not get further without help); note (it should get
	// through, with the pod down or the drain waiting for a while).
	Level     string   `json:"level"`
	Kind      string   `json:"kind"` // budget | zone | local
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"` // the budget, or the pod
	Text      string   `json:"text"`
	Nodes     []string `json:"nodes"`
}

type budget struct {
	p   *policyv1.PodDisruptionBudget
	sel labels.Selector
}

func (b budget) matches(p *corev1.Pod) bool {
	return b.p.Namespace == p.Namespace && b.sel.Matches(labels.Set(p.Labels))
}

// budgetVerdict says whether a budget lets a drain through.
func budgetVerdict(p *policyv1.PodDisruptionBudget) (verdict, why string) {
	st := p.Status
	switch {
	case st.ObservedGeneration < p.Generation:
		return "now", "Kubernetes hasn't worked this budget out yet, and refuses evictions until it has."
	case st.ExpectedPods == 0:
		return "unused", "Matches no pods."
	case st.DisruptionsAllowed > 0:
		// Also when every pod must stay up: an extra one can be running, during a rollout for instance.
		return "ok", fmt.Sprintf("%d at a time.", st.DisruptionsAllowed)
	case st.DesiredHealthy >= st.ExpectedPods && st.ExpectedPods == 1:
		return "never", "Its only pod must stay up, so no eviction is ever allowed: the drain waits until the budget is relaxed, the workload is scaled up, or the drain times out."
	case st.DesiredHealthy >= st.ExpectedPods:
		return "never", fmt.Sprintf("All %d pods must stay up, so no eviction is ever allowed: the drain waits until the budget is relaxed, the workload is scaled up, or the drain times out.", st.ExpectedPods)
	}
	return "now", fmt.Sprintf("%d of %d pods are healthy and %d must stay up: no eviction until more are healthy.", st.CurrentHealthy, st.ExpectedPods, st.DesiredHealthy)
}

func budgetRule(p *policyv1.PodDisruptionBudget) string {
	switch {
	case p.Spec.MinAvailable != nil:
		return "minAvailable " + p.Spec.MinAvailable.String()
	case p.Spec.MaxUnavailable != nil:
		return "maxUnavailable " + p.Spec.MaxUnavailable.String()
	}
	return "minAvailable 1"
}

type drainNode struct {
	n                 *corev1.Node
	allocCPU, usedCPU int64
	allocMem, usedMem int64
	maxPods, pods     int64
	disks, diskLimit  int // limit -1: unknown
	closed            bool
}

// drainState is a cluster as the simulation sees it.
type drainState struct {
	now      time.Time
	unplaced []*corev1.Pod // not on a node yet
	nodes    []*drainNode
	pods     []*corev1.Pod // pods that hold a place on a node
	byNode   map[string][]*corev1.Pod
	owned    map[string]int // pods per workload
	pvcs     map[string]*corev1.PersistentVolumeClaim
	pvs      map[string]*corev1.PersistentVolume
	classes  map[string]*storagev1.StorageClass
	budgets  []budget
	anti     map[*corev1.Pod][]antiTerm
	// Where the pods are now, shared by all the simulated drains.
	at      map[*corev1.Pod]*corev1.Node
	inNS    map[string][]*corev1.Pod // those in at, by namespace
	keep    []*corev1.Pod            // those in at with required anti-affinity
	matched map[string][]*corev1.Pod // namespace and selector → those in at that match
	away    map[string][]keeper      // namespace and labels → what keeps such a pod away
}

func workloadKey(p *corev1.Pod) string {
	k, n := workloadOf(p)
	return p.Namespace + "/" + k + "/" + n
}

func newDrainState(nodes []*corev1.Node, pods []*corev1.Pod, pvcs []*corev1.PersistentVolumeClaim, pvs []*corev1.PersistentVolume,
	classes []*storagev1.StorageClass, pdbs []*policyv1.PodDisruptionBudget, csi func(string) *storagev1.CSINode) *drainState {
	s := &drainState{now: time.Now(), byNode: map[string][]*corev1.Pod{}, owned: map[string]int{}, pvcs: map[string]*corev1.PersistentVolumeClaim{},
		pvs: map[string]*corev1.PersistentVolume{}, classes: map[string]*storagev1.StorageClass{}, anti: map[*corev1.Pod][]antiTerm{},
		at: map[*corev1.Pod]*corev1.Node{}, inNS: map[string][]*corev1.Pod{}, matched: map[string][]*corev1.Pod{}, away: map[string][]keeper{}}
	for _, p := range pvcs {
		s.pvcs[p.Namespace+"/"+p.Name] = p
	}
	for _, p := range pvs {
		s.pvs[p.Name] = p
	}
	for _, c := range classes {
		s.classes[c.Name] = c
	}
	for _, b := range pdbs {
		if sel, err := metav1.LabelSelectorAsSelector(b.Spec.Selector); err == nil {
			s.budgets = append(s.budgets, budget{b, sel})
		}
	}
	byName := map[string]*drainNode{}
	for _, n := range nodes {
		d := nodeDisks(n, csi(n.Name))
		dn := &drainNode{n: n, allocCPU: n.Status.Allocatable.Cpu().MilliValue(), allocMem: n.Status.Allocatable.Memory().Value(),
			maxPods: n.Status.Allocatable.Pods().Value(), disks: d.Attached, diskLimit: d.Limit, closed: nodeDraining(n) || !nodeReady(n)}
		byName[n.Name] = dn
		s.nodes = append(s.nodes, dn)
	}
	slices.SortFunc(s.nodes, func(a, b *drainNode) int { return strings.Compare(a.n.Name, b.n.Name) })
	for _, p := range pods {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed || p.DeletionTimestamp != nil {
			continue
		}
		s.owned[workloadKey(p)]++
		if p.Spec.NodeName == "" {
			s.unplaced = append(s.unplaced, p)
			continue
		}
		s.pods = append(s.pods, p)
		s.byNode[p.Spec.NodeName] = append(s.byNode[p.Spec.NodeName], p)
		if dn := byName[p.Spec.NodeName]; dn != nil {
			dn.add(p)
			s.at[p] = dn.n
			s.inNS[p.Namespace] = append(s.inNS[p.Namespace], p)
			if len(s.antiOf(p)) > 0 {
				s.keep = append(s.keep, p)
			}
		}
	}
	return s
}

func podNeeds(p *corev1.Pod) (cpu, mem int64) {
	r := resource.PodRequests(p, resource.PodResourcesOptions{})
	return r.Cpu().MilliValue(), r.Memory().Value()
}

func (n *drainNode) add(p *corev1.Pod) {
	cpu, mem := podNeeds(p)
	n.usedCPU, n.usedMem, n.pods = n.usedCPU+cpu, n.usedMem+mem, n.pods+1
}

func nodeReady(n *corev1.Node) bool {
	c := nodeCondition(n, corev1.NodeReady)
	return c != nil && c.Status == corev1.ConditionTrue
}

// staysOnDrain: DaemonSet pods and the kubelet's own static pods aren't evicted by a drain.
func staysOnDrain(p *corev1.Pod) bool {
	if _, ok := p.Annotations[corev1.MirrorPodAnnotationKey]; ok {
		return true
	}
	return slices.ContainsFunc(p.OwnerReferences, func(o metav1.OwnerReference) bool {
		return o.Controller != nil && *o.Controller && (o.Kind == "DaemonSet" || o.Kind == "Node")
	})
}

func paramFold(m map[string]string, keys ...string) string {
	for k, v := range m {
		if slices.ContainsFunc(keys, func(x string) bool { return strings.EqualFold(k, x) }) && v != "" {
			return v
		}
	}
	return ""
}

// redundancy reads LRS, ZRS… off an Azure SKU name, or a zonal/regional Google disk.
func redundancy(sku string, params map[string]string) string {
	if i := strings.LastIndexByte(sku, '_'); i >= 0 {
		switch r := strings.ToUpper(sku[i+1:]); r {
		case "LRS", "ZRS", "GRS", "GZRS", "RAGRS", "RAGZRS":
			return r
		}
	}
	if paramFold(params, "replication-type") == "regional-pd" {
		return "regional"
	}
	return ""
}

// volume describes the storage behind one claim. What it can attach to comes from the volume's own
// node affinity, which the scheduler goes by; the SKU only names it.
func (s *drainState) volume(ns, claim string) (DrainVolume, *corev1.PersistentVolume) {
	v := DrainVolume{Claim: claim, Reach: reachUnknown}
	c := s.pvcs[ns+"/"+claim]
	if c == nil {
		return v, nil
	}
	v.Class = volumehelpers.GetPersistentVolumeClaimClass(c)
	v.Shared = slices.Contains(c.Spec.AccessModes, corev1.ReadWriteMany) || slices.Contains(c.Spec.AccessModes, corev1.ReadOnlyMany)
	var params map[string]string
	if sc := s.classes[v.Class]; sc != nil {
		params = sc.Parameters
	}
	pv := s.pvs[c.Spec.VolumeName]
	if pv != nil && pv.Spec.CSI != nil {
		v.SKU = paramFold(pv.Spec.CSI.VolumeAttributes, "skuName", "storageAccountType")
	}
	if v.SKU == "" {
		v.SKU = paramFold(params, "skuName", "storageAccountType", "type")
	}
	v.Redundancy = redundancy(v.SKU, params)
	if pv == nil {
		return v, nil
	}
	v.Reach = reachAny
	if pv.Spec.HostPath != nil || pv.Spec.Local != nil {
		v.Reach = reachNode
	}
	if a := pv.Spec.NodeAffinity; a != nil && a.Required != nil {
		zones := map[string]bool{}
		for _, t := range a.Required.NodeSelectorTerms {
			for _, e := range t.MatchExpressions {
				switch {
				case e.Key == corev1.LabelHostname:
					v.Reach = reachNode
				case strings.HasSuffix(e.Key, "/zone"):
					for _, z := range e.Values {
						if z != "" {
							zones[z] = true
						}
					}
				}
			}
		}
		if len(zones) > 0 && v.Reach != reachNode {
			v.Zones = slices.Sorted(maps.Keys(zones))
			v.Reach = reachZones
			if len(zones) == 1 {
				v.Reach = reachZone
			}
		}
	}
	return v, pv
}

func podClaims(p *corev1.Pod) []string {
	var out []string
	for _, v := range p.Spec.Volumes {
		switch {
		case v.PersistentVolumeClaim != nil:
			out = append(out, v.PersistentVolumeClaim.ClaimName)
		case v.Ephemeral != nil:
			out = append(out, p.Name+"-"+v.Name)
		}
	}
	return out
}

func topologyName(key string) string {
	switch key {
	case corev1.LabelHostname:
		return "node"
	case zoneLabel:
		return "zone"
	}
	return key
}

// schedulingRules puts the rules that decide where a pod may land in words.
func schedulingRules(p *corev1.Pod) []string {
	var out []string
	if a := p.Spec.Affinity; a != nil {
		if a.PodAntiAffinity != nil {
			for _, t := range a.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution {
				out = append(out, "never two on one "+topologyName(t.TopologyKey))
			}
			for _, t := range a.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution {
				out = append(out, "prefers separate "+topologyName(t.PodAffinityTerm.TopologyKey)+"s")
			}
		}
		if a.PodAffinity != nil && len(a.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution) > 0 {
			out = append(out, "must sit with other pods")
		}
		if a.NodeAffinity != nil && a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil {
			out = append(out, "only on matching nodes")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(p.Spec.NodeSelector)) {
		if k != corev1.LabelOSStable && k != corev1.LabelArchStable {
			out = append(out, "only on "+k+"="+p.Spec.NodeSelector[k])
		}
	}
	for _, t := range p.Spec.TopologySpreadConstraints {
		w := "spread over "
		if t.WhenUnsatisfiable != corev1.DoNotSchedule {
			w = "prefers a spread over "
		}
		out = append(out, fmt.Sprintf("%s%ss (skew %d)", w, topologyName(t.TopologyKey), t.MaxSkew))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// antiTerm is one required anti-affinity term, ready to match pods.
type antiTerm struct {
	key string // the topology: at most one of the matching pods per value of this label
	ns  func(string) bool
	sel labels.Selector
}

func (t antiTerm) matches(o *corev1.Pod) bool {
	return t.ns(o.Namespace) && t.sel.Matches(labels.Set(o.Labels))
}

// antiTerms compiles a pod's required anti-affinity. A namespaceSelector other than "every
// namespace" isn't followed: only the namespaces listed count then.
func antiTerms(p *corev1.Pod) []antiTerm {
	var out []antiTerm
	for _, t := range requiredAnti(p) {
		sel, err := metav1.LabelSelectorAsSelector(t.LabelSelector)
		if err != nil {
			continue
		}
		every := t.NamespaceSelector != nil && len(t.NamespaceSelector.MatchLabels) == 0 && len(t.NamespaceSelector.MatchExpressions) == 0
		own := len(t.Namespaces) == 0 && t.NamespaceSelector == nil
		out = append(out, antiTerm{key: t.TopologyKey, sel: sel, ns: func(ns string) bool {
			return every || own && ns == p.Namespace || slices.Contains(t.Namespaces, ns)
		}})
	}
	return out
}

func requiredAnti(p *corev1.Pod) []corev1.PodAffinityTerm {
	if p.Spec.Affinity == nil || p.Spec.Affinity.PodAntiAffinity == nil {
		return nil
	}
	return p.Spec.Affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution
}

// placement is the cluster while one node drains: where each pod is, and what each node holds.
type placement struct {
	s     *drainState
	nodes []*drainNode
	moved map[*corev1.Pod]*corev1.Node // where a pod is that isn't where it was: nil when it is nowhere
	added []*corev1.Pod                // placed pods that weren't on a node before
}

// node is where a pod is now, or nil.
func (pl *placement) node(p *corev1.Pod) *corev1.Node {
	if n, ok := pl.moved[p]; ok {
		return n
	}
	return pl.s.at[p]
}

func (pl *placement) remove(p *corev1.Pod) { pl.moved[p] = nil }

func (pl *placement) put(p *corev1.Pod, n *corev1.Node) {
	if _, ok := pl.moved[p]; !ok && pl.s.at[p] == nil {
		pl.added = append(pl.added, p)
	}
	pl.moved[p] = n
}

// keeper is a pod whose required anti-affinity keeps another one out of its topology.
type keeper struct {
	pod *corev1.Pod
	key string
}

// keepers are those that keep p away, of the pods on a node to begin with. Pods with the same labels
// have the same ones.
func (s *drainState) keepers(p *corev1.Pod) []keeper {
	k := p.Namespace + " " + labels.Set(p.Labels).String()
	l, ok := s.away[k]
	if !ok {
		for _, o := range s.keep {
			for _, t := range s.antiOf(o) {
				if t.matches(p) {
					l = append(l, keeper{o, t.key})
				}
			}
		}
		s.away[k] = l
	}
	return l
}

// matching are the pods of a namespace that a selector picks, of those on a node to begin with.
func (s *drainState) matching(ns string, sel labels.Selector) []*corev1.Pod {
	k := ns + " " + sel.String()
	l, ok := s.matched[k]
	if !ok {
		for _, p := range s.inNS[ns] {
			if sel.Matches(labels.Set(p.Labels)) {
				l = append(l, p)
			}
		}
		s.matched[k] = l
	}
	return l
}

// antiOf compiles each pod's anti-affinity once for all the simulated drains.
func (s *drainState) antiOf(p *corev1.Pod) []antiTerm {
	t, ok := s.anti[p]
	if !ok {
		t = antiTerms(p)
		s.anti[p] = t
	}
	return t
}

func (s *drainState) placement() *placement {
	pl := &placement{s: s, moved: map[*corev1.Pod]*corev1.Node{}}
	for _, n := range s.nodes {
		cp := *n
		pl.nodes = append(pl.nodes, &cp)
	}
	return pl
}

// Reasons a node can't take a pod, the ones worth naming first.
const (
	noDisk     = "disk zone"
	noRules    = "node rules"
	noTaint    = "taint"
	noAnti     = "anti-affinity"
	noSpread   = "spread"
	noRoom     = "room"
	noDiskSlot = "disk slots"
)

// podFit is what a pod needs from a node, worked out once against where every other pod is.
type podFit struct {
	p        *corev1.Pod
	cpu, mem int64
	disks    int
	vols     []*corev1.PersistentVolume
	nodes    nodeaffinity.RequiredNodeAffinity
	taken    map[[2]string]bool // topology label and value that anti-affinity rules out
	spread   []spreadFit
}

type spreadFit struct {
	key   string
	full  map[string]bool // label values that would go over the skew
	count map[string]int
}

func (pl *placement) fit(p *corev1.Pod, vols []*corev1.PersistentVolume, disks int) podFit {
	f := podFit{p: p, vols: vols, disks: disks, nodes: nodeaffinity.GetRequiredNodeAffinity(p), taken: map[[2]string]bool{}}
	f.cpu, f.mem = podNeeds(p)
	if own := pl.s.antiOf(p); len(own) > 0 {
		for _, t := range own {
			take := func(o *corev1.Pod) {
				if on := pl.node(o); on != nil {
					if v, ok := on.Labels[t.key]; ok {
						f.taken[[2]string{t.key, v}] = true
					}
				}
			}
			for ns := range pl.s.inNS {
				if t.ns(ns) {
					for _, o := range pl.s.matching(ns, t.sel) {
						take(o)
					}
				}
			}
			for _, o := range pl.added {
				if t.matches(o) {
					take(o)
				}
			}
		}
	}
	// Required anti-affinity also keeps others away from the pods that have it.
	for _, k := range pl.s.keepers(p) {
		if on := pl.node(k.pod); on != nil {
			if v, ok := on.Labels[k.key]; ok {
				f.taken[[2]string{k.key, v}] = true
			}
		}
	}
	for _, o := range pl.added {
		if on := pl.node(o); on != nil {
			for _, t := range pl.s.antiOf(o) {
				if v, ok := on.Labels[t.key]; ok && t.matches(p) {
					f.taken[[2]string{t.key, v}] = true
				}
			}
		}
	}
	for _, c := range p.Spec.TopologySpreadConstraints {
		if c.WhenUnsatisfiable == corev1.DoNotSchedule {
			if sf, ok := pl.spreadFit(p, c, f.nodes); ok {
				f.spread = append(f.spread, sf)
			}
		}
	}
	return f
}

// spreadFit applies one DoNotSchedule topology spread. As in the scheduler, a cordoned node still
// counts as a place with zero pods (unless the constraint honours taints), which is why replicas
// can wait for a drained node to come back although others have room.
func (pl *placement) spreadFit(p *corev1.Pod, c corev1.TopologySpreadConstraint, aff nodeaffinity.RequiredNodeAffinity) (spreadFit, bool) {
	sel, err := metav1.LabelSelectorAsSelector(c.LabelSelector)
	if err != nil {
		return spreadFit{}, false
	}
	for _, k := range c.MatchLabelKeys { // usually the pod-template-hash: only the same revision counts
		if v, ok := p.Labels[k]; ok {
			if r, err := labels.NewRequirement(k, selection.Equals, []string{v}); err == nil {
				sel = sel.Add(*r)
			}
		}
	}
	honorTaints := c.NodeTaintsPolicy != nil && *c.NodeTaintsPolicy == corev1.NodeInclusionPolicyHonor
	sf := spreadFit{key: c.TopologyKey, full: map[string]bool{}, count: map[string]int{}}
	for _, m := range pl.nodes {
		v, ok := m.n.Labels[c.TopologyKey]
		if !ok || honorTaints && m.closed {
			continue
		}
		if fits, _ := aff.Match(m.n); fits {
			sf.count[v] += 0
		}
	}
	count := func(o *corev1.Pod) {
		if on := pl.node(o); on != nil {
			if v := on.Labels[c.TopologyKey]; v != "" {
				if _, counted := sf.count[v]; counted {
					sf.count[v]++
				}
			}
		}
	}
	for _, o := range pl.s.matching(p.Namespace, sel) {
		count(o)
	}
	for _, o := range pl.added {
		if o.Namespace == p.Namespace && sel.Matches(labels.Set(o.Labels)) {
			count(o)
		}
	}
	least := -1
	for _, k := range sf.count {
		if least < 0 || k < least {
			least = k
		}
	}
	if least < 0 || c.MinDomains != nil && len(sf.count) < int(*c.MinDomains) {
		least = 0
	}
	self := 0
	if sel.Matches(labels.Set(p.Labels)) {
		self = 1
	}
	for v, k := range sf.count {
		if k+self-least > int(c.MaxSkew) {
			sf.full[v] = true
		}
	}
	return sf, true
}

// refuses returns why node n can't take the pod, or "".
func (f *podFit) refuses(n *drainNode) string {
	for _, pv := range f.vols {
		if volumehelpers.CheckNodeAffinity(pv, n.n.Labels) != nil {
			return noDisk
		}
	}
	if ok, err := f.nodes.Match(n.n); err != nil || !ok {
		return noRules
	}
	for i := range n.n.Spec.Taints {
		t := &n.n.Spec.Taints[i]
		if t.Effect != corev1.TaintEffectPreferNoSchedule &&
			!slices.ContainsFunc(f.p.Spec.Tolerations, func(tol corev1.Toleration) bool { return tolerates(tol, t) }) {
			return noTaint
		}
	}
	for k := range f.taken {
		if v, ok := n.n.Labels[k[0]]; ok && v == k[1] {
			return noAnti
		}
	}
	for _, sf := range f.spread {
		if v, ok := n.n.Labels[sf.key]; !ok || sf.full[v] {
			return noSpread
		}
	}
	if n.usedCPU+f.cpu > n.allocCPU || n.usedMem+f.mem > n.allocMem || n.maxPods > 0 && n.pods+1 > n.maxPods {
		return noRoom
	}
	if n.diskLimit >= 0 && n.disks+f.disks > n.diskLimit {
		return noDiskSlot
	}
	return ""
}

// place finds the emptiest node that can take p, as the scheduler's default scoring would, or says
// what kept it off every node.
func (pl *placement) place(p *corev1.Pod, vols []*corev1.PersistentVolume, disks int) (*drainNode, map[string]int) {
	var best *drainNode
	var bestFull float64
	why := map[string]int{}
	f := pl.fit(p, vols, disks)
	for _, n := range pl.nodes {
		if n.closed {
			continue
		}
		if r := f.refuses(n); r != "" {
			why[r]++
			continue
		}
		full := float64(n.usedCPU+f.cpu)/float64(max(n.allocCPU, 1)) + float64(n.usedMem+f.mem)/float64(max(n.allocMem, 1))
		if best == nil || full < bestFull {
			best, bestFull = n, full
		}
	}
	if best != nil {
		best.add(p)
		best.disks += disks
		pl.put(p, best.n)
	}
	return best, why
}

var waitWords = map[string]string{
	noRules:    "its node selector or affinity",
	noTaint:    "taints it doesn't tolerate",
	noAnti:     "anti-affinity: a replica is already there",
	noSpread:   "its topology spread",
	noRoom:     "no room for its requests",
	noDiskSlot: "no free disk slot",
}

func waitReason(why map[string]int, vols []DrainVolume) string {
	if why[noDisk] > 0 {
		for _, v := range vols {
			if v.Reach != reachZone {
				continue
			}
			name := strings.TrimSpace(v.Redundancy + " disk")
			rest := ""
			for _, r := range []string{noRoom, noDiskSlot, noAnti, noSpread, noTaint, noRules} {
				if why[r] > 0 {
					rest = fmt.Sprintf(" The nodes there can't take it (%s).", waitWords[r])
					break
				}
			}
			return fmt.Sprintf("Its %s %s exists only in one zone (%s).%s It waits for a new or upgraded node in that zone.", name, v.Claim, v.Zones[0], rest)
		}
	}
	var parts []string
	for _, r := range []string{noRoom, noDiskSlot, noAnti, noSpread, noTaint, noRules} {
		if n := why[r]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s (%d)", waitWords[r], n))
		}
	}
	if len(parts) == 0 {
		return "No other node is open: it waits for a new or upgraded one."
	}
	return "No other node can take it now: " + strings.Join(parts, ", ") + ". It waits for a new or upgraded node."
}

// startWindow is how long a pod may take to be ready before it counts as failing to start.
const startWindow = 15 * time.Minute

// holds explains why a budget refuses evictions now, and whether that passes by itself. During an
// upgrade it usually does: the pod moved last is still starting, and the drain goes on once it's ready.
func (s *drainState) holds(b budget) (passes bool, why string) {
	v, why := budgetVerdict(b.p)
	st := b.p.Status
	if v != "now" || st.ObservedGeneration < b.p.Generation {
		return v == "now", why
	}
	var starting, failing []string
	for _, p := range slices.Concat(s.pods, s.unplaced) {
		if !b.matches(p) || podIsReady(p) {
			continue
		}
		since := p.CreationTimestamp.Time
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.LastTransitionTime.After(since) {
				since = c.LastTransitionTime.Time
			}
		}
		if s.now.Sub(since) < startWindow && !cantStart(p) {
			starting = append(starting, p.Name)
		} else {
			failing = append(failing, p.Name)
		}
	}
	count := fmt.Sprintf("%d of %d pods are healthy and %d must stay up", st.CurrentHealthy, st.ExpectedPods, st.DesiredHealthy)
	short := int(st.DesiredHealthy-st.CurrentHealthy) + 1 // pods that must become ready before one may leave
	names := func(l []string) string {
		slices.Sort(l)
		if len(l) > 3 {
			return fmt.Sprintf("%s and %d more", strings.Join(l[:3], ", "), len(l)-3)
		}
		return strings.Join(l, ", ")
	}
	switch {
	case len(failing) > 0 && int(st.ExpectedPods-st.CurrentHealthy)-len(failing) < short:
		return false, fmt.Sprintf("%s. Not starting: %s. No eviction until that is fixed.", count, names(failing))
	case len(starting) > 0:
		return true, fmt.Sprintf("%s. Still starting: %s. The budget allows the next move once enough of them are ready.", count, names(starting))
	}
	return true, count + ". The budget allows the next move once a replacement is ready."
}

// cantStart: a container keeps crashing, or its image can't be pulled.
func cantStart(p *corev1.Pod) bool {
	return slices.ContainsFunc(slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses), func(c corev1.ContainerStatus) bool {
		w := c.State.Waiting
		return w != nil && slices.Contains([]string{"CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "CreateContainerConfigError"}, w.Reason)
	})
}

// evictable applies the eviction API's budget rules to one pod.
func evictable(p *corev1.Pod, budgets []budget, left map[*policyv1.PodDisruptionBudget]int32) (ok bool, name, why string) {
	var hit []budget
	for _, b := range budgets {
		if b.matches(p) {
			hit = append(hit, b)
		}
	}
	if len(hit) == 0 {
		return true, "", ""
	}
	if p.Status.Phase == corev1.PodPending {
		return true, hit[0].p.Name, "" // a pod that never started is let go, whatever covers it
	}
	if len(hit) > 1 {
		names := make([]string, len(hit))
		for i, b := range hit {
			names[i] = b.p.Name
		}
		slices.Sort(names)
		return false, strings.Join(names, ", "), "More than one budget covers this pod (" + strings.Join(names, ", ") + "). Kubernetes refuses to evict it until only one does."
	}
	b := hit[0].p
	if !podIsReady(p) {
		always := b.Spec.UnhealthyPodEvictionPolicy != nil && *b.Spec.UnhealthyPodEvictionPolicy == policyv1.AlwaysAllow
		if always || b.Status.CurrentHealthy >= b.Status.DesiredHealthy && b.Status.DesiredHealthy > 0 {
			return true, b.Name, ""
		}
	}
	if v, why := budgetVerdict(b); v != "ok" {
		return false, b.Name, why
	}
	left[b]--
	return true, b.Name, ""
}

// drain simulates draining one node. Pods with disks and big ones are placed first.
func (s *drainState) drain(name string) NodeDrain {
	out := NodeDrain{Verdict: drainMoves, Pods: []DrainPod{}}
	pl := s.placement()
	var moving []*corev1.Pod
	for _, p := range s.byNode[name] {
		if !staysOnDrain(p) {
			moving = append(moving, p)
			pl.remove(p)
		}
	}
	for _, n := range pl.nodes {
		if n.n.Name == name {
			n.closed = true
		}
	}
	slices.SortFunc(moving, func(a, b *corev1.Pod) int {
		if d := len(podClaims(b)) - len(podClaims(a)); d != 0 {
			return d
		}
		_, am := podNeeds(a)
		_, bm := podNeeds(b)
		if am != bm {
			if bm > am {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	left := map[*policyv1.PodDisruptionBudget]int32{}
	for _, p := range moving {
		kind, wl := workloadOf(p)
		dp := DrainPod{Namespace: p.Namespace, Name: p.Name, Kind: kind, Workload: wl, Verdict: drainMoves, Rules: schedulingRules(p),
			Single: s.owned[workloadKey(p)] == 1}
		var pvs []*corev1.PersistentVolume
		disks, local := 0, ""
		for _, c := range podClaims(p) {
			v, pv := s.volume(p.Namespace, c)
			dp.Volumes = append(dp.Volumes, v)
			if pv != nil {
				pvs = append(pvs, pv)
				if pv.Spec.CSI != nil && !v.Shared {
					disks++
				}
			}
			if v.Reach == reachNode {
				local = c
			}
		}
		ok, b, why := evictable(p, s.budgets, left)
		dp.Budget = b
		to, whyNot := pl.place(p, pvs, disks)
		if to != nil {
			dp.To = to.n.Name
		}
		switch {
		case !ok:
			dp.Verdict, dp.Why = drainBlocked, why
			if i := slices.IndexFunc(s.budgets, func(x budget) bool { return x.p.Namespace == p.Namespace && x.p.Name == b }); i >= 0 {
				passes, why := s.holds(s.budgets[i])
				dp.Why = why
				if passes {
					dp.Verdict = drainHeld
				}
			}
		case local != "":
			dp.Verdict, dp.Why = drainLost, "The data of "+local+" is on this node itself. The pod can only run here, and replacing or reimaging the node loses the data."
		case kind == "Pod":
			dp.Verdict, dp.Why = drainLost, "No controller owns this pod: once evicted, nothing starts it again."
		case to == nil:
			dp.Verdict, dp.Why = drainWaits, waitReason(whyNot, dp.Volumes)
		}
		if drainRank[dp.Verdict] > drainRank[out.Verdict] {
			out.Verdict = dp.Verdict
		}
		out.Pods = append(out.Pods, dp)
	}
	for b, n := range left {
		if -n > b.Status.DisruptionsAllowed {
			out.OneByOne = append(out.OneByOne, fmt.Sprintf("%s/%s", b.Namespace, b.Name))
		}
	}
	slices.Sort(out.OneByOne)
	slices.SortStableFunc(out.Pods, func(a, b DrainPod) int {
		if d := drainRank[b.Verdict] - drainRank[a.Verdict]; d != 0 {
			return d
		}
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return out
}

// risks calls out what may get the upgrade stuck, from the simulated drains of the nodes still to go.
// A disk that exists in one zone needs its pod's replacement node in that zone. A pool in that zone
// alone always gives one; a pool spread over several may bring its new node up in another.
func (s *drainState) risks(phases map[string]string, drains map[string]NodeDrain) []UpgradeRisk {
	out := []UpgradeRisk{}
	poolZones, nodePool := map[string]map[string]bool{}, map[string]string{}
	for _, n := range s.nodes {
		p := poolOf(n.n)
		nodePool[n.n.Name] = p
		if poolZones[p] == nil {
			poolZones[p] = map[string]bool{}
		}
		poolZones[p][n.n.Labels[zoneLabel]] = true
	}
	held := map[string]int{} // the budget's place in out
	for _, n := range s.nodes {
		name := n.n.Name
		if ph := phases[name]; ph == phaseDone || ph == phaseJoining {
			continue
		}
		for _, p := range drains[name].Pods {
			if p.Verdict == drainBlocked || p.Verdict == drainHeld {
				k := p.Namespace + "/" + p.Budget
				i, ok := held[k]
				if !ok {
					i = len(out)
					held[k] = i
					r := UpgradeRisk{Level: "stuck", Kind: "budget", Namespace: p.Namespace, Name: p.Budget, Text: p.Why}
					if p.Verdict == drainHeld {
						r.Level = "note"
					}
					out = append(out, r)
				}
				if !slices.Contains(out[i].Nodes, name) {
					out[i].Nodes = append(out[i].Nodes, name)
				}
			}
			for _, v := range p.Volumes {
				r := UpgradeRisk{Level: "stuck", Namespace: p.Namespace, Name: p.Name, Nodes: []string{name}}
				disk := strings.TrimSpace(v.Redundancy+" disk") + " " + v.Claim
				switch {
				case v.Reach == reachNode:
					r.Kind = "local"
					r.Text = fmt.Sprintf("Its disk %s is on the node itself: the pod can't run anywhere else, and replacing the node loses the data.", v.Claim)
				case v.Reach == reachZone && p.To == "":
					r.Kind = "zone"
					pool := nodePool[name]
					zones := slices.Sorted(maps.Keys(poolZones[pool]))
					r.Text = fmt.Sprintf("Its %s exists only in zone %s, and no other node there can take the pod now. ", disk, v.Zones[0])
					if len(zones) > 1 {
						r.Text += fmt.Sprintf("Its pool %s spans zones %s: if the new node comes up in another one, the pod stays Pending.", pool, strings.Join(zones, ", "))
					} else {
						r.Level = "note"
						r.Text += fmt.Sprintf("Its pool %s has nodes in that zone only, so the new node should come up there: the pod is down until then.", pool)
					}
				default:
					continue
				}
				out = append(out, r)
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b UpgradeRisk) int { return strings.Compare(b.Level, a.Level) }) // stuck first
	return out
}

// budgetRows lists every budget, the ones that stop a drain first. phases says how far each node is.
func (s *drainState) budgetRows(phases map[string]string) []UpgradeBudget {
	out := []UpgradeBudget{}
	for _, b := range s.budgets {
		st := b.p.Status
		on, ahead := map[string]bool{}, map[string]bool{}
		for _, p := range s.pods {
			if !b.matches(p) {
				continue
			}
			on[p.Spec.NodeName] = true
			if ph := phases[p.Spec.NodeName]; ph != phaseDone && ph != phaseJoining && !staysOnDrain(p) {
				ahead[p.Spec.NodeName] = true
			}
		}
		v, why := budgetVerdict(b.p)
		if v == "now" {
			_, why = s.holds(b)
		}
		out = append(out, UpgradeBudget{Namespace: b.p.Namespace, Name: b.p.Name, Rule: budgetRule(b.p), Healthy: st.CurrentHealthy, Desired: st.DesiredHealthy,
			Expected: st.ExpectedPods, Allowed: st.DisruptionsAllowed, Nodes: len(on), Ahead: len(ahead), Verdict: v, Why: why})
	}
	rank := map[string]int{"never": 0, "now": 1, "ok": 2, "unused": 3}
	slices.SortFunc(out, func(a, b UpgradeBudget) int {
		if d := rank[a.Verdict] - rank[b.Verdict]; d != 0 {
			return d
		}
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return out
}
