package monitor

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// The Upgrading k8s view: is a cluster being upgraded, how far is it, what would draining each node
// do, and do the ingress controllers and gateways hold up. It only watches. The upgrade itself is
// started and run elsewhere (the cloud provider, kubeadm, Karpenter…).

// nodeBuild is what an upgrade changes on a node.
type nodeBuild struct{ kubelet, os, kernel, image string }

// Labels with the node image a provider installed, for image updates that keep the OS name.
var imageLabels = []string{"kubernetes.azure.com/node-image-version", "eks.amazonaws.com/nodegroup-image"}

func buildOf(n *corev1.Node) nodeBuild {
	i := n.Status.NodeInfo
	b := nodeBuild{kubelet: i.KubeletVersion, os: i.OSImage, kernel: i.KernelVersion}
	for _, l := range imageLabels {
		b.image = firstNonEmpty(b.image, n.Labels[l])
	}
	return b
}

var datedImage = regexp.MustCompile(`^(.*-)(\d+(?:\.\d+)+)$`)

// newerBuild compares two nodes with the same kubelet by their node image's version ("…-202601.10.0"),
// or by their kernel. It returns 0 when neither tells, as with image IDs.
func newerBuild(a, b nodeBuild) int {
	x, y := datedImage.FindStringSubmatch(a.image), datedImage.FindStringSubmatch(b.image)
	if x != nil && y != nil && x[1] == y[1] && x[2] != y[2] {
		return compareNumbers(x[2], y[2])
	}
	return compareNumbers(a.kernel, b.kernel)
}

var digits = regexp.MustCompile(`\d+`)

func compareNumbers(a, b string) int {
	return slices.CompareFunc(digits.FindAllString(a, -1), digits.FindAllString(b, -1), func(x, y string) int {
		x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
		if d := len(x) - len(y); d != 0 {
			return d
		}
		return strings.Compare(x, y)
	})
}

// Taints that close a node for replacement without cordoning it.
var drainTaints = []string{"karpenter.sh/disrupted", "karpenter.sh/disruption", "ToBeDeletedByClusterAutoscaler"}

// nodeDraining: closed to new pods because someone cordoned it or a node autoscaler is replacing it.
func nodeDraining(n *corev1.Node) bool {
	return n.Spec.Unschedulable || slices.ContainsFunc(n.Spec.Taints, func(t corev1.Taint) bool { return slices.Contains(drainTaints, t.Key) })
}

var versionNumber = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?`)

// versionOf reads major, minor and patch off "v1.33.5-something".
func versionOf(s string) (v [3]int) {
	for i, p := range versionNumber.FindStringSubmatch(s) {
		if i > 0 {
			v[i-1], _ = strconv.Atoi(p)
		}
	}
	return v
}

func compareVersions(a, b string) int {
	x, y := versionOf(a), versionOf(b)
	return slices.Compare(x[:], y[:])
}

// behindMinor: a's minor version is older than b's.
func behindMinor(a, b string) bool {
	x, y := versionOf(a), versionOf(b)
	return x[0] > 0 && slices.Compare(x[:2], y[:2]) < 0
}

// Node phases during an upgrade.
const (
	phaseIdle     = "idle"      // nothing to say
	phaseWaiting  = "waiting"   // still on the old version
	phaseDraining = "draining"  // closed to new pods, pods still leaving
	phaseDrained  = "drained"   // closed and empty
	phaseDown     = "down"      // not ready: rebooting, being replaced, or in trouble
	phaseReplaced = "replacing" // drained, and now rebooting or removed to come back new
	phaseJoining  = "joining"   // new and not ready yet
	phaseDone     = "done"      // on the new version
)

type UpgradePool struct {
	Name     string   `json:"name"`
	Nodes    int      `json:"nodes"`
	Surge    int      `json:"surge,omitempty"` // of its nodes, those there only for the upgrade
	Done     int      `json:"done"`
	Versions []string `json:"versions"` // "v1.33.5 ×2", oldest first
	Target   string   `json:"target,omitempty"`
	Mixed    bool     `json:"mixed,omitempty"`
}

type UpgradeSummary struct {
	Cluster string `json:"cluster"`
	Status  string `json:"status"` // ok | loading | error
	Error   string `json:"error,omitempty"`
	Version string `json:"version"` // control plane
	// State: upgrading; draining (a node is being emptied, no sign of a new version); mixed (a pool
	// has two versions and nothing is moving); behind (nodes are older than the control plane);
	// finishing (every node is on the new version, but a spare one is being removed or moved pods
	// aren't ready); complete; idle.
	State    string        `json:"state"`
	Signals  []string      `json:"signals"` // why
	Nodes    int           `json:"nodes"`
	Done     int           `json:"done"`
	Scope    int           `json:"scope"`           // nodes of the pools being upgraded, without surge nodes
	Surge    int           `json:"surge,omitempty"` // extra nodes, there only for the upgrade
	Away     []string      `json:"away,omitempty"`  // removed for now, to come back new
	Settling int           `json:"settling"`        // pods that had to move and aren't ready again
	Pools    []UpgradePool `json:"pools"`
	Run      *UpgradeRun   `json:"run,omitempty"`
	Marked   *time.Time    `json:"marked,omitempty"` // someone marked it as completed, and nothing new happened since
	Moves    *UpgradeMoves `json:"progress,omitempty"`

	phases map[string]string
	apart  map[string]bool // nodes of pools that aren't being upgraded
	surge  map[string]bool
}

func (s UpgradeSummary) busy() bool {
	return s.State == "upgrading" || s.State == "draining" || s.State == "finishing"
}

// recentChange is how long a node joining or changing version counts as something happening.
const recentChange = time.Hour

type upgradeFacts struct {
	version  string
	cpFrom   string
	cpAt     time.Time
	changed  map[string]time.Time
	left     map[string]int  // pods a drain still has to move, per node
	pools    map[string]bool // pools that got a new version during the run being watched
	settling int
	surge    map[string]bool // extra nodes, there only for the upgrade
}

// upgradeState works out from the nodes alone whether they are being upgraded, and where each is.
func upgradeState(nodes []*corev1.Node, f upgradeFacts, now time.Time) UpgradeSummary {
	s := UpgradeSummary{Status: "ok", Version: f.version, State: phaseIdle, Signals: []string{}, Pools: []UpgradePool{}, Nodes: len(nodes), Settling: f.settling, phases: map[string]string{}, apart: map[string]bool{}}
	recent := func(t time.Time) bool { return !t.IsZero() && now.Sub(t) < recentChange }
	fresh := func(n *corev1.Node) time.Time { // when the node got the version it runs
		if t := f.changed[n.Name]; t.After(n.CreationTimestamp.Time) {
			return t
		}
		return n.CreationTimestamp.Time
	}
	pools := map[string][]*corev1.Node{}
	draining, behind, away, moving := 0, 0, 0, false
	for _, n := range nodes {
		pools[poolOf(n)] = append(pools[poolOf(n)], n)
		if nodeDraining(n) {
			draining++
		}
		if !nodeReady(n) {
			away++
		}
		if behindMinor(n.Status.NodeInfo.KubeletVersion, f.version) {
			behind++
		}
		if nodeDraining(n) || !nodeReady(n) || recent(n.CreationTimestamp.Time) || recent(f.changed[n.Name]) {
			moving = true
		}
	}
	cpRecent := recent(f.cpAt)
	mixed := false
	for _, name := range slices.Sorted(maps.Keys(pools)) {
		list := pools[name]
		// The version a pool is going to is its newest kubelet, and among those its newest node
		// image. Where the images don't tell, the build of the node that got it last. The kernel alone only counts while nodes are moving: patching in
		// place leaves different kernels in a pool for good.
		kernels := slices.ContainsFunc(list, func(n *corev1.Node) bool { return nodeDraining(n) || recent(f.changed[n.Name]) })
		key := func(n *corev1.Node) nodeBuild {
			b := buildOf(n)
			if !kernels {
				b.kernel = ""
			}
			return b
		}
		newest := slices.MaxFunc(list, func(a, b *corev1.Node) int {
			if d := compareVersions(a.Status.NodeInfo.KubeletVersion, b.Status.NodeInfo.KubeletVersion); d != 0 {
				return d
			}
			if d := newerBuild(buildOf(a), buildOf(b)); d != 0 {
				return d
			}
			return fresh(a).Compare(fresh(b))
		})
		target := key(newest)
		p := UpgradePool{Name: name, Nodes: len(list)}
		count := map[string]int{}
		builds := map[nodeBuild]bool{}
		for _, n := range list {
			count[n.Status.NodeInfo.KubeletVersion]++
			builds[key(n)] = true
		}
		p.Mixed = len(builds) > 1
		mixed = mixed || p.Mixed
		vs := slices.SortedFunc(maps.Keys(count), func(a, b string) int {
			if d := compareVersions(a, b); d != 0 {
				return d
			}
			return strings.Compare(a, b)
		})
		for _, v := range vs {
			p.Versions = append(p.Versions, fmt.Sprintf("%s ×%d", v, count[v]))
		}
		if p.Mixed {
			p.Target = target.kubelet
			what := strings.Join(p.Versions, ", ")
			if len(count) == 1 { // same Kubernetes, new node image
				what = fmt.Sprintf("%s with different node images", target.kubelet)
			}
			s.Signals = append(s.Signals, fmt.Sprintf("Pool %s runs %s", name, what))
		}
		touched, extra := p.Mixed || f.pools[name], 0
		for _, n := range list {
			onTarget := key(n) == target
			old := p.Mixed && !onTarget || behindMinor(n.Status.NodeInfo.KubeletVersion, f.version)
			ph := phaseIdle
			switch {
			case !nodeReady(n) && recent(n.CreationTimestamp.Time) && !nodeDraining(n):
				ph = phaseJoining
			case !nodeReady(n) && nodeDraining(n) && f.left[n.Name] == 0:
				ph = phaseReplaced
			case !nodeReady(n):
				ph = phaseDown
			case nodeDraining(n) && f.left[n.Name] > 0:
				ph = phaseDraining
			case nodeDraining(n):
				ph = phaseDrained
			case old:
				ph = phaseWaiting
			case p.Mixed, behind > 0, recent(f.changed[n.Name]), f.pools[name]:
				ph = phaseDone
			}
			touched = touched || ph != phaseIdle
			// With the whole pool on the new version, a node still being emptied is the spare one.
			// A surge node isn't one of those to upgrade.
			if f.surge[n.Name] {
				extra++
			} else if ph == phaseDone || nodeReady(n) && nodeDraining(n) && !old && !p.Mixed && f.pools[name] {
				p.Done++
				s.Done++
			}
			s.phases[n.Name] = ph
		}
		if touched {
			s.Scope += len(list) - extra
			s.Surge += extra
			p.Surge = extra
		} else {
			for _, n := range list {
				s.apart[n.Name] = true
			}
		}
		s.Pools = append(s.Pools, p)
	}
	if cpRecent {
		s.Signals = append(s.Signals, fmt.Sprintf("Control plane went from %s to %s %s ago", f.cpFrom, f.version, ago(f.cpAt)))
	}
	if behind > 0 {
		s.Signals = append(s.Signals, fmt.Sprintf("%d of %d nodes are older than the control plane (%s)", behind, len(nodes), f.version))
	}
	if draining > 0 {
		are := "nodes are"
		if draining == 1 {
			are = "node is"
		}
		s.Signals = append(s.Signals, fmt.Sprintf("%d %s closed to new pods", draining, are))
	}
	if s.Scope == 0 { // nothing is going on: an upgrade would be of all of them
		s.Scope, s.apart = len(nodes), map[string]bool{}
	}
	over := len(f.pools) > 0 && !mixed && behind == 0
	switch {
	case over && (draining > 0 || away > 0 || f.settling > 0):
		s.State = "finishing"
	case over:
		s.State = "complete"
	case mixed && moving, draining > 0 && behind > 0, cpRecent:
		s.State = "upgrading"
	case draining > 0:
		s.State = "draining"
	case mixed:
		s.State = "mixed"
	case behind > 0:
		s.State = "behind"
	case f.settling > 0: // a drain is over, its pods aren't back yet
		s.State = "finishing"
	}
	return s
}

type UpgradeNode struct {
	Name     string    `json:"name"`
	Pool     string    `json:"pool"`
	Zone     string    `json:"zone,omitempty"`
	Kubelet  string    `json:"kubelet"`
	OS       string    `json:"os"`
	Kernel   string    `json:"kernel"`
	Image    string    `json:"image,omitempty"`
	Phase    string    `json:"phase"`
	Since    time.Time `json:"since,omitzero"`
	Created  time.Time `json:"created"`
	Surge    bool      `json:"surge,omitempty"` // an extra node, there only for the upgrade
	Pods     int       `json:"pods"`            // pods a drain moves
	Leaving  int       `json:"leaving"`         // of those, already terminating
	Disks    int       `json:"disks"`
	Slots    int       `json:"slots"` // -1: unknown
	Drain    NodeDrain `json:"drain"`
	Waits    int       `json:"waits"`
	Blocked  int       `json:"blocked"`
	Held     int       `json:"held"` // only until a starting pod is ready
	Lost     int       `json:"lost"`
	Singles  int       `json:"singles"`
	Arrivals int       `json:"arrivals"` // pods that would come here when the picked node drains
}

// UpgradeDisks sums up the volumes in use by class and by where they can go.
type UpgradeDisks struct {
	Class      string `json:"class"`
	SKU        string `json:"sku,omitempty"`
	Redundancy string `json:"redundancy,omitempty"`
	Reach      string `json:"reach"`
	Shared     bool   `json:"shared,omitempty"`
	Volumes    int    `json:"volumes"`
	Stuck      int    `json:"stuck"` // volumes whose pod has no node to go to right now
}

type UpgradeEntry struct {
	Kind       string   `json:"kind"`
	Namespace  string   `json:"namespace"`
	Name       string   `json:"name"`
	Controller string   `json:"controller"`
	Workload   string   `json:"workload,omitempty"`
	Internal   bool     `json:"internal,omitempty"`
	Addresses  []string `json:"addresses"`
	Routes     int      `json:"routes"`
	Ready      int      `json:"ready"`
	Total      int      `json:"total"`
	Nodes      []string `json:"nodes"`
	Budget     string   `json:"budget,omitempty"`
	Health     string   `json:"health"` // ok | warn | bad
	Notes      []string `json:"notes"`
	// Least ready pods seen during the run, and how long it had none. Least is -1 without a run.
	Least   int `json:"least"`
	DownSec int `json:"downSec"`
}

// UpgradePod is one pod as the galaxy draws it. DaemonSet and static pods belong to their node and
// never move: they are left out, except those in used, which take traffic from outside.
type UpgradePod struct {
	ID        string `json:"id"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Workload  string `json:"workload"` // what it is a pod of, for a name without random letters
	Node      string `json:"node,omitempty"`
	State     string `json:"state"`            // ready | starting | pending (no node yet) | leaving | failing
	Reason    string `json:"reason,omitempty"` // failing: CrashLoopBackOff, ImagePullBackOff, …
	Restarts  int32  `json:"restarts,omitempty"`
}

// failing says why a pod on a node can't run, if that is so. In a crash loop a container runs for a
// moment between two crashes: that is still the same loop.
func failing(p *corev1.Pod, now time.Time) (reason string, restarts int32) {
	if p.DeletionTimestamp != nil || p.Spec.NodeName == "" {
		return "", 0
	}
	for _, cs := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
		restarts = max(restarts, cs.RestartCount)
		if t := cs.State.Terminated; t != nil && t.ExitCode == 0 {
			continue // an init container that made it in the end
		}
		last, run := cs.LastTerminationState.Terminated, cs.State.Running
		if reason == "" && cs.RestartCount >= 2 && last != nil && last.ExitCode != 0 && (run == nil || now.Sub(run.StartedAt.Time) < time.Minute) {
			reason = "CrashLoopBackOff"
		}
	}
	if status, health := podStatus(p); reason == "" && health == HealthBad {
		reason = strings.TrimPrefix(status, "Init:")
	}
	return reason, restarts
}

func upgradePods(pods []*corev1.Pod, nodes []*corev1.Node, used map[string]bool) []UpgradePod {
	live := map[string]bool{}
	for _, n := range nodes {
		live[n.Name] = true
	}
	out := []UpgradePod{}
	for _, p := range pods {
		// Pods of a removed node stay listed until Kubernetes cleans them up.
		if p.Spec.NodeName != "" && !live[p.Spec.NodeName] {
			continue
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		reason, restarts := failing(p, time.Now())
		if staysOnDrain(p) && !used[string(p.UID)] && reason == "" {
			continue
		}
		u := UpgradePod{ID: string(p.UID), Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, State: "starting"}
		_, u.Workload = workloadOf(p)
		switch {
		case p.DeletionTimestamp != nil:
			u.State = "leaving"
		case p.Spec.NodeName == "":
			u.State = "pending"
		case reason != "":
			u.State, u.Reason, u.Restarts = "failing", reason, restarts
		case podIsReady(p):
			u.State = "ready"
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b UpgradePod) int { return strings.Compare(a.ID, b.ID) })
	return out
}

type UpgradeDetail struct {
	Pods    []UpgradePod  `json:"pods,omitempty"` // only when asked for
	Traffic []TrafficDoor `json:"traffic,omitempty"`
	Risks   []UpgradeRisk `json:"risks"`
	UpgradeSummary
	Zones       []string        `json:"zones"`
	NodeList    []UpgradeNode   `json:"nodeList"`
	Budgets     []UpgradeBudget `json:"budgets"`
	Disks       []UpgradeDisks  `json:"disks"`
	Entries     []UpgradeEntry  `json:"entries"`
	Moves       []PodMove       `json:"moves"`
	Events      []UpgradeEvent  `json:"events"`
	Unavailable []Unavailable   `json:"unavailable"` // Cluster holds what couldn't be read
	Unmet       []UnmetWorkload `json:"unmet"`       // workloads that don't have what they ask for
	Workloads   int             `json:"workloads"`   // of this many
	Unread      []string        `json:"unread"`      // kinds of workloads that couldn't be read
}

// upgradeLazy are kinds only watched once someone looks at this view.
var upgradeLazy = []struct{ id, label string }{{"pdbs", "disruption budgets"}, {"pvs", "persistent volumes"}, {"storageclasses", "storage classes"}}

func (c *cluster) upgradeSummary(now time.Time) (UpgradeSummary, []*corev1.Node, []*corev1.Pod) {
	c.mu.Lock()
	version, status, lastErr := c.version, c.status, c.lastErr
	c.mu.Unlock()
	if !c.synced("nodes") || !c.synced("pods") {
		s := UpgradeSummary{Cluster: c.name, Status: "loading", Version: version, State: phaseIdle, Signals: []string{}, Pools: []UpgradePool{}}
		s.Error = firstNonEmpty(c.resourceError("nodes"), c.resourceError("pods"), lastErr)
		if s.Error != "" || status == StatusError || status == StatusSignIn {
			s.Status = "error"
		}
		return s, nil, nil
	}
	nodes, _ := c.nodes.List(labels.Everything())
	pods, _ := c.pods.List(labels.Everything())
	left := map[string]int{}
	for _, p := range pods {
		if p.Spec.NodeName != "" && p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed && !staysOnDrain(p) {
			left[p.Spec.NodeName]++
		}
	}
	t := c.up
	t.mu.Lock()
	f := upgradeFacts{version: version, cpFrom: t.cpFrom, cpAt: t.cpAt, changed: maps.Clone(t.changed), left: left}
	if t.run != nil && t.run.Ended.IsZero() {
		f.pools = maps.Clone(t.pools)
	}
	t.mu.Unlock()
	f.settling = c.settling(now)
	// Nodes removed to come back new still count, but only live ones are shown.
	away := t.away(nodes, now)
	all := append(slices.Clone(nodes), away...)
	f.surge = t.surge(all)
	s := upgradeState(all, f, now)
	s.surge = f.surge
	for _, n := range away {
		s.Away = append(s.Away, n.Name)
	}
	slices.Sort(s.Away)
	s.Cluster = c.name
	s.Marked = t.marked(nodes, version)
	t.mu.Lock()
	if t.run != nil {
		r := *t.run
		s.Run = &r
	}
	t.mu.Unlock()
	if status == StatusError || status == StatusSignIn {
		// The API server is often away for a moment while it is upgraded itself: keep showing what
		// was last known, and say so.
		s.Error = firstNonEmpty(lastErr, "not answering")
	}
	return s, nodes, pods
}

// upgradeLoop keeps the record of a run. It looks at the ingress controllers a few seconds after
// pods changed, and otherwise only checks now and then whether an upgrade is going on.
func (c *cluster) upgradeLoop(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !c.up.dirty.Swap(false) && i%10 != 0 {
			continue
		}
		now := time.Now()
		s, _, _ := c.upgradeSummary(now)
		if s.Status != "ok" {
			continue
		}
		var entries []ExposureEntry
		if s.busy() || s.Run != nil && s.Run.Ended.IsZero() {
			entries = c.doors()
		}
		c.up.observe(s.busy(), entries, now)
		c.up.upgrading(s.Pools)
	}
}

// doors are the ingress controllers and gateways.
func (c *cluster) doors() []ExposureEntry {
	return slices.DeleteFunc(c.exposure().Entries, func(e ExposureEntry) bool { return e.Kind != "controller" && e.Kind != "gateway" })
}

// Upgrades says for each cluster whether it is being upgraded, those that are first.
func (m *Manager) Upgrades(only []string) []UpgradeSummary {
	var list []*cluster
	for _, c := range m.connected() {
		if inScope(only, c.name) {
			list = append(list, c)
		}
	}
	out := make([]UpgradeSummary, len(list))
	var wg sync.WaitGroup
	now := time.Now()
	for i, c := range list {
		wg.Go(func() {
			s, nodes, pods := c.upgradeSummary(now)
			if s.Status == "ok" && (s.busy() || s.State == "mixed" || s.Run != nil && s.Run.Ended.IsZero()) {
				s.Moves = c.upgradeMoves(c.drainState(nodes, pods), s, nodes)
			}
			out[i] = s
		})
	}
	wg.Wait()
	rank := map[string]int{"upgrading": 0, "draining": 1, "finishing": 2, "mixed": 3, "complete": 4, "behind": 5, phaseIdle: 6}
	slices.SortStableFunc(out, func(a, b UpgradeSummary) int { return rank[a.State] - rank[b.State] })
	return out
}

// next is the summary to simulate from: with an upgrade under way, the rest of it; with one that is
// over, the next one, of every node.
func (s UpgradeSummary) next() UpgradeSummary {
	if s.State != "finishing" && s.State != "complete" && s.State != phaseIdle {
		return s
	}
	s.State, s.Run, s.Signals, s.Done, s.Settling, s.Scope = phaseIdle, nil, []string{}, 0, 0, s.Nodes
	s.Nodes, s.Scope, s.Away = s.Nodes-len(s.Away), s.Nodes-len(s.Away), nil
	s.phases, s.apart, s.surge, s.Surge = map[string]string{}, map[string]bool{}, nil, 0
	s.Pools = slices.Clone(s.Pools)
	for i := range s.Pools {
		s.Pools[i].Done = 0
	}
	return s
}

// settleWindow is how long a moved pod that isn't ready keeps an upgrade from counting as over.
const settleWindow = time.Hour

// settling counts the pods that had to move and aren't ready again. One its workload no longer asks
// for, or that nothing would start again, isn't waited for.
func (c *cluster) settling(now time.Time) int {
	c.up.mu.Lock()
	var open []PodMove
	for _, l := range c.up.open {
		for _, m := range l {
			if m.Kind != "Pod" && now.Sub(m.LeftAt) < settleWindow {
				open = append(open, *m)
			}
		}
	}
	c.up.mu.Unlock()
	n := 0
	for i := range open {
		if open[i].NewPod != "" || !c.workloadFull(&open[i]) {
			n++
		}
	}
	return n
}

// askVersion has the control plane's version read again when the last time is over a minute ago, so
// its upgrade shows while someone is watching and not at the next 15-minute check. fresh: someone
// pressed Refresh, so only a read from seconds ago will do.
func (c *cluster) askVersion(now time.Time, fresh bool) {
	every := time.Minute
	if fresh {
		every = 5 * time.Second
	}
	c.mu.Lock()
	ask := now.Sub(c.versionAsked) > every
	if ask {
		c.versionAsked = now
	}
	c.mu.Unlock()
	if ask {
		select {
		case c.retry <- struct{}{}:
		default:
		}
	}
}

// Upgrade is the whole picture of one cluster. node is the node picked in the view: its pods are all
// listed, those of the others only where a drain has something to say about them.
func (m *Manager) Upgrade(clusterName, node string, simulate, withPods, fresh bool) (UpgradeDetail, error) {
	c, err := m.cluster(clusterName)
	if err != nil {
		return UpgradeDetail{}, err
	}
	now := time.Now()
	c.askVersion(now, fresh)
	d := UpgradeDetail{Risks: []UpgradeRisk{}, Zones: []string{}, NodeList: []UpgradeNode{}, Budgets: []UpgradeBudget{}, Disks: []UpgradeDisks{}, Entries: []UpgradeEntry{},
		Moves: []PodMove{}, Events: []UpgradeEvent{}, Unavailable: []Unavailable{}, Unmet: []UnmetWorkload{}, Unread: []string{}}
	var nodes []*corev1.Node
	var pods []*corev1.Pod
	d.UpgradeSummary, nodes, pods = c.upgradeSummary(now)
	if d.Status != "ok" {
		return d, nil
	}
	if withPods {
		var used map[string]bool
		d.Traffic, used = trafficDoors(c.exposure().Entries, pods)
		svcs, _ := c.services.List(labels.Everything())
		nameDoors(d.Traffic, svcs, nodes)
		d.Pods = upgradePods(pods, nodes, used)
	}
	if simulate {
		d.UpgradeSummary = d.UpgradeSummary.next()
	}
	for _, k := range upgradeLazy {
		c.ensureLazy(k.id)
		if !c.synced(k.id) {
			u := unavailable(c, k.id)
			u.Cluster = k.label
			d.Unavailable = append(d.Unavailable, u)
		}
	}
	d.fillUnmet(c)
	st := c.drainState(nodes, pods)
	d.Budgets = st.budgetRows(d.phases)
	d.fillNodes(c, st, nodes, pods, node)
	d.UpgradeSummary.Moves = c.upgradeMoves(st, d.UpgradeSummary, nodes)
	doors := c.doors()
	c.up.mu.Lock()
	stats := map[string]entryStat{}
	for k, s := range c.up.entries {
		stats[k] = *s
	}
	d.Events = append(d.Events, c.up.events...)
	for _, mv := range c.up.moves {
		m := *mv
		m.ID, m.NewID = string(m.uid), string(m.newUID)
		d.Moves = append(d.Moves, m)
	}
	c.up.mu.Unlock()
	slices.Reverse(d.Events)
	slices.Reverse(d.Moves)
	for i := range d.Moves {
		c.explainMove(&d.Moves[i], st, now)
	}
	for _, e := range doors {
		var s *entryStat
		if v, ok := stats[e.Kind+"/"+e.Namespace+"/"+e.Name]; ok {
			s = &v
		}
		d.Entries = append(d.Entries, checkEntry(e, st, s, now))
	}
	return d, nil
}

func (c *cluster) drainState(nodes []*corev1.Node, pods []*corev1.Pod) *drainState {
	s := newDrainState(nodes, pods, listed(c, "pvcs", c.pvcs), listed(c, "pvs", c.pvs), listed(c, "storageclasses", c.storageClasses), listed(c, "pdbs", c.pdbs), c.csiNode)
	return s
}

// listed is what a lister holds, or nothing while its kind isn't synced.
func listed[T any](c *cluster, id string, l interface {
	List(labels.Selector) ([]T, error)
}) []T {
	if !c.synced(id) {
		return nil
	}
	out, _ := l.List(labels.Everything())
	return out
}

func (d *UpgradeDetail) fillNodes(c *cluster, st *drainState, nodes []*corev1.Node, pods []*corev1.Pod, picked string) {
	leaving := map[string]int{}
	for _, p := range pods {
		if p.DeletionTimestamp != nil && !staysOnDrain(p) {
			leaving[p.Spec.NodeName]++
		}
	}
	c.up.mu.Lock()
	since := maps.Clone(c.up.since)
	c.up.mu.Unlock()
	zones := map[string]bool{}
	arrivals := map[string]int{}
	type diskKey struct {
		class, sku, red, reach string
		shared                 bool
	}
	disks := map[diskKey]*UpgradeDisks{}
	seen := map[string]bool{}
	drains := map[string]NodeDrain{}
	for _, n := range nodes {
		b, nd := buildOf(n), nodeDisks(n, c.csiNode(n.Name))
		u := UpgradeNode{Name: n.Name, Pool: poolOf(n), Zone: n.Labels[zoneLabel], Kubelet: b.kubelet, OS: b.os, Kernel: b.kernel, Image: b.image,
			Phase: firstNonEmpty(d.phases[n.Name], phaseIdle), Since: since[n.Name], Created: n.CreationTimestamp.Time, Surge: d.surge[n.Name], Leaving: leaving[n.Name], Disks: nd.Attached, Slots: nd.Limit,
			Drain: st.drain(n.Name)}
		if u.Zone == "0" { // Azure's name for "not in a zone"
			u.Zone = ""
		}
		zones[u.Zone] = true
		drains[n.Name] = NodeDrain{Pods: slices.Clone(u.Drain.Pods)} // the list is cut short below
		u.Pods = len(u.Drain.Pods) + u.Leaving
		for _, p := range u.Drain.Pods {
			switch p.Verdict {
			case drainWaits:
				u.Waits++
			case drainHeld:
				u.Held++
			case drainBlocked:
				u.Blocked++
			case drainLost:
				u.Lost++
			}
			if p.Single {
				u.Singles++
			}
			if n.Name == picked && p.To != "" {
				arrivals[p.To]++
			}
			for _, v := range p.Volumes {
				if id := p.Namespace + "/" + v.Claim; !seen[id] {
					seen[id] = true
					k := diskKey{v.Class, v.SKU, v.Redundancy, v.Reach, v.Shared}
					if disks[k] == nil {
						disks[k] = &UpgradeDisks{Class: v.Class, SKU: v.SKU, Redundancy: v.Redundancy, Reach: v.Reach, Shared: v.Shared}
					}
					disks[k].Volumes++
					if p.To == "" {
						disks[k].Stuck++
					}
				}
			}
		}
		if n.Name != picked {
			u.Drain.Pods = slices.DeleteFunc(u.Drain.Pods, func(p DrainPod) bool { return p.Verdict == drainMoves })
		}
		d.NodeList = append(d.NodeList, u)
	}
	d.Risks = st.risks(d.phases, drains)
	for i := range d.NodeList {
		d.NodeList[i].Arrivals = arrivals[d.NodeList[i].Name]
	}
	slices.SortFunc(d.NodeList, func(a, b UpgradeNode) int { return strings.Compare(a.Pool+"/"+a.Name, b.Pool+"/"+b.Name) })
	d.Zones = slices.Sorted(maps.Keys(zones))
	for _, v := range disks {
		d.Disks = append(d.Disks, *v)
	}
	slices.SortFunc(d.Disks, func(a, b UpgradeDisks) int {
		if a.Stuck != b.Stuck {
			return b.Stuck - a.Stuck
		}
		return strings.Compare(a.Class+a.SKU+a.Reach, b.Class+b.SKU+b.Reach)
	})
}

// explainMove says where a replacement is stuck, from the pod itself and its latest warning.
func (c *cluster) explainMove(m *PodMove, st *drainState, now time.Time) {
	for _, cl := range m.claims {
		v, _ := st.volume(m.Namespace, cl)
		m.Volumes = append(m.Volumes, v)
	}
	if !m.ReadyAt.IsZero() {
		m.State = "ready"
		return
	}
	if m.NewPod == "" {
		m.State = "waiting"
		m.Why = "Nothing has replaced it yet."
		if c.workloadFull(m) {
			m.State, m.Why = "covered", "Not replaced: the workload has all the pods it asks for."
		} else if m.Kind == "Pod" {
			m.Why = "No controller owns this pod, so nothing starts it again."
		} else if m.Kind == "StatefulSet" {
			m.Why = "A StatefulSet starts the new pod only once the old one is completely gone."
		}
		return
	}
	m.State = "starting"
	if m.To == "" {
		m.State = "pending"
	}
	if !c.synced("events") {
		return
	}
	evs, _ := c.events.Events(m.Namespace).List(labels.Everything())
	var last *corev1.Event
	for _, e := range evs {
		o := e.InvolvedObject
		if o.Kind == "Pod" && o.UID == m.newUID && (last == nil || eventTime(e).After(eventTime(last))) {
			last = e
		}
	}
	if last != nil && now.Sub(eventTime(last)) < 15*time.Minute {
		m.Why = last.Reason + ": " + truncate(last.Message, 300)
	}
}

// workloadFull: the workload runs as many ready pods as it wants, so the pod that left was one too
// many (scaled down, or an older revision).
func (c *cluster) workloadFull(m *PodMove) bool {
	switch m.Kind {
	case "Deployment":
		if c.synced("deployments") {
			d, err := c.deploys.Deployments(m.Namespace).Get(m.Workload)
			return err != nil || d.Status.ReadyReplicas >= ptrOr(d.Spec.Replicas, 1)
		}
	case "StatefulSet":
		if c.synced("statefulsets") {
			s, err := c.sts.StatefulSets(m.Namespace).Get(m.Workload)
			return err != nil || s.Status.ReadyReplicas >= ptrOr(s.Spec.Replicas, 1)
		}
	}
	return false
}

// checkEntry judges one ingress controller or gateway: how it is doing, and what a drain does to it.
func checkEntry(e ExposureEntry, st *drainState, seen *entryStat, now time.Time) UpgradeEntry {
	ready, total := entryPods(e)
	u := UpgradeEntry{Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, Controller: e.Controller, Internal: e.Internal, Addresses: e.Addresses,
		Routes: len(e.Ingresses), Ready: ready, Total: total, Nodes: []string{}, Notes: []string{}, Health: "ok", Least: -1}
	note := func(health, f string, a ...any) {
		u.Notes = append(u.Notes, fmt.Sprintf(f, a...))
		if health == "bad" || health == "warn" && u.Health == "ok" {
			u.Health = health
		}
	}
	onNode := map[string]int{}
	perNode := true // run by DaemonSets only: a drain leaves those pods alone
	var names []string
	for _, w := range e.Workloads {
		names = append(names, w.Kind+" "+w.Name)
		perNode = perNode && w.Kind == "DaemonSet"
		for _, p := range w.Pods {
			if p.Node != "" {
				onNode[p.Node]++
			}
		}
	}
	u.Workload = strings.Join(names, ", ")
	u.Nodes = slices.Sorted(maps.Keys(onNode))
	inEntry := map[string]bool{}
	for _, w := range e.Workloads {
		for _, p := range w.Pods {
			inEntry[p.Name] = true
		}
	}
	budgets := map[string]*budget{}
	for _, p := range st.pods {
		if !inEntry[p.Name] || p.Namespace != e.Namespace && e.Kind == "controller" {
			continue
		}
		for i, b := range st.budgets {
			if b.matches(p) {
				budgets[b.p.Namespace+"/"+b.p.Name] = &st.budgets[i]
			}
		}
	}
	if e.Problem != "" {
		note("bad", "%s", e.Problem)
	}
	if len(e.Addresses) == 0 && e.Type != string(corev1.ServiceTypeNodePort) {
		note("warn", "Has no address.")
	}
	switch {
	case total == 0 && e.Kind == "gateway":
		note("ok", "Its pods aren't in this cluster or can't be told apart, so only its status is checked.")
	case ready == 0:
		note("bad", "No pod is ready: nothing answers here.")
	case ready < total:
		note("warn", "%d of %d pods ready.", ready, total)
	}
	zones := map[string]bool{}
	allZones := map[string]bool{}
	for _, n := range st.nodes {
		if z := n.n.Labels[zoneLabel]; z != "" && z != "0" {
			allZones[z] = true
			if onNode[n.n.Name] > 0 {
				zones[z] = true
			}
		}
	}
	if total > 0 && !perNode {
		u.Budget = strings.Join(slices.Sorted(maps.Keys(budgets)), ", ")
		for _, k := range slices.Sorted(maps.Keys(budgets)) {
			if v, _ := budgetVerdict(budgets[k].p); v == "never" {
				note("warn", "Budget %s never allows an eviction: draining its nodes gets stuck.", k)
			}
		}
		switch {
		case total == 1:
			note("warn", "Only one pod: nothing answers here while its node is drained, until the new pod is ready.")
		case len(onNode) == 1:
			note("warn", "All %d pods are on one node, so draining it moves every one of them.", total)
		case len(budgets) == 0:
			note("ok", "No disruption budget: nothing keeps two nodes from being drained at once with its pods on them.")
		}
		if total > 1 && len(zones) == 1 && len(allZones) > 1 {
			note("ok", "All its pods are in one zone.")
		}
	}
	if seen != nil {
		u.Least = seen.least
		down := seen.down
		if !seen.downSince.IsZero() {
			down += now.Sub(seen.downSince)
		}
		u.DownSec = int(down.Round(time.Second).Seconds())
		if down > 0 && ready > 0 {
			note("warn", "Had no ready pod for %s during this upgrade.", max(down.Round(time.Second), time.Second))
		}
		if len(seen.was) > 0 {
			note("bad", "Its address changed from %s: DNS must follow.", strings.Join(seen.was, ", "))
		}
	}
	return u
}
