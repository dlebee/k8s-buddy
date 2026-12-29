package monitor

import (
	"cmp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// UpgradeMoves is how far an upgrade is, counted in pods that move rather than in nodes. A pod that
// lands on a node still on the old version has to move again when that node's turn comes.
type UpgradeMoves struct {
	Moved int `json:"moved"` // so far, as watched
	// Unseen estimates the moves off nodes that were upgraded before k8s-buddy started watching.
	Unseen int `json:"unseen"`
	ToGo   int `json:"toGo"`
	Pods   int `json:"pods"`  // pods still to move
	Again  int `json:"again"` // of those, the ones expected to move more than once
	Most   int `json:"most"`  // the most moves expected for one pod
}

// rollingMoves plays the rest of the upgrade through: one node after the other is emptied, its pods go
// where the scheduler would put them, and it comes back empty on the new version. It returns how many
// times each pod moves. The nodes in apart aren't being upgraded: they only take pods. The real order, and any spare node added meanwhile, can make it differ.
func (s *drainState) rollingMoves(phases map[string]string, apart map[string]bool) (moves map[types.UID]int, ahead int) {
	moves = map[types.UID]int{}
	pl := s.placement()
	counts := func(p *corev1.Pod) bool {
		kind, _ := workloadOf(p)
		return !staysOnDrain(p) && kind != "Job" && kind != "CronJob"
	}
	on, base := map[string][]*corev1.Pod{}, map[string]drainNode{}
	var order []*drainNode
	turn := map[string]int{phaseDrained: 0, phaseReplaced: 0, phaseDown: 0, phaseDraining: 1}
	rank := func(n *drainNode) int {
		if r, ok := turn[phases[n.n.Name]]; ok {
			return r
		}
		return 2
	}
	for _, n := range pl.nodes {
		name := n.n.Name
		empty := *n
		empty.n = reopened(n.n)
		empty.usedCPU, empty.usedMem, empty.pods, empty.disks, empty.closed = 0, 0, 0, 0, false
		for _, p := range s.byNode[name] {
			if counts(p) {
				on[name] = append(on[name], p)
			} else if staysOnDrain(p) {
				empty.add(p)
			}
		}
		base[name] = empty
		if ph := phases[name]; ph != phaseDone && ph != phaseJoining && !apart[name] {
			order = append(order, n)
		}
	}
	slices.SortStableFunc(order, func(a, b *drainNode) int { return cmp.Compare(rank(a), rank(b)) })

	var parked []*corev1.Pod // Pending: no node can take them yet
	for _, p := range s.unplaced {
		if counts(p) {
			parked = append(parked, p)
		}
	}
	settle := func(pods []*corev1.Pod) (left []*corev1.Pod) {
		slices.SortFunc(pods, func(a, b *corev1.Pod) int { return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name) })
		for _, p := range pods {
			pvs, disks := s.podDisks(p)
			if to, _ := pl.place(p, pvs, disks); to != nil {
				on[to.n.Name] = append(on[to.n.Name], p)
			} else {
				left = append(left, p)
			}
		}
		return left
	}
	for _, n := range order {
		name := n.n.Name
		out := on[name]
		on[name] = nil
		n.closed = true
		evicted := parked
		for _, p := range out {
			moves[p.UID]++
			delete(pl.at, p)
			delete(pl.anti, p)
			if kind, _ := workloadOf(p); kind != "Pod" { // nothing starts a bare pod again
				evicted = append(evicted, p)
			}
		}
		parked = settle(evicted)
		back := base[name]
		*n = back
		parked = settle(parked)
	}
	return moves, len(order)
}

// reopened is the node as it comes back: without the taints of being cordoned, drained or not ready.
func reopened(n *corev1.Node) *corev1.Node {
	gone := func(t corev1.Taint) bool {
		return slices.Contains(drainTaints, t.Key) || slices.Contains([]string{corev1.TaintNodeUnschedulable, corev1.TaintNodeNotReady, corev1.TaintNodeUnreachable}, t.Key)
	}
	if !n.Spec.Unschedulable && !slices.ContainsFunc(n.Spec.Taints, gone) {
		return n
	}
	n = n.DeepCopy()
	n.Spec.Unschedulable = false
	n.Spec.Taints = slices.DeleteFunc(n.Spec.Taints, gone)
	return n
}

// podDisks are the pod's volumes, and how many of the node's disk slots they take.
func (s *drainState) podDisks(p *corev1.Pod) (pvs []*corev1.PersistentVolume, disks int) {
	for _, c := range podClaims(p) {
		if v, pv := s.volume(p.Namespace, c); pv != nil {
			pvs = append(pvs, pv)
			if pv.Spec.CSI != nil && !v.Shared {
				disks++
			}
		}
	}
	return pvs, disks
}

// upgradeMoves adds what was watched so far to what is still to come.
func (c *cluster) upgradeMoves(st *drainState, s UpgradeSummary, nodes []*corev1.Node) *UpgradeMoves {
	c.up.mu.Lock()
	moved, emptied := c.up.moved, len(c.up.emptied)
	if s.Run == nil { // nothing was watched, or it is a simulation
		moved, emptied = 0, 0
	}
	unseen := 0
	for _, n := range nodes {
		// A node that joined during the run was never emptied, one emptied while watching is counted.
		if s.phases[n.Name] == phaseDone && !c.up.emptied[n.Name] && (s.Run == nil || n.CreationTimestamp.Time.Before(s.Run.Started)) {
			unseen++
		}
	}
	c.up.mu.Unlock()
	return countMoves(st, s.phases, s.apart, moved, emptied, unseen)
}

func countMoves(st *drainState, phases map[string]string, apart map[string]bool, moved, emptied, unseen int) *UpgradeMoves {
	m := &UpgradeMoves{Moved: moved}
	moves, ahead := st.rollingMoves(phases, apart)
	for _, n := range moves {
		m.ToGo += n
		m.Pods++
		if n > 1 {
			m.Again++
		}
		m.Most = max(m.Most, n)
	}
	if k := emptied + ahead; unseen > 0 && k > 0 { // as many as the nodes that are known
		m.Unseen = unseen * (moved + m.ToGo) / k
	}
	return m
}
