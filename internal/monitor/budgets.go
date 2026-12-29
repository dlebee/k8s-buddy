package monitor

import (
	"encoding/json"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
)

// What the list says about a budget that holds up every drain, and about one whose pods are tied to a node.
const (
	tooStrict = "Too strict"
	tiedPods  = "Tied to one node"
)

// strictBudget says why a budget can't let a node drain finish, or "". Only what is certain from how
// things are set up counts: a budget that refuses because a pod isn't ready right now isn't too strict.
// always is false when an extra node would solve it.
func strictBudget(p *policyv1.PodDisruptionBudget, pods []*corev1.Pod, nodes []*corev1.Node, replicas map[string]int32) (why string, always bool) {
	st := p.Status
	sel, err := metav1.LabelSelectorAsSelector(p.Spec.Selector)
	if err != nil || st.ObservedGeneration < p.Generation || st.ExpectedPods == 0 || st.DesiredHealthy < 1 {
		return "", false
	}
	var mine []*corev1.Pod
	b := budget{p, sel}
	for _, x := range pods {
		// A drain leaves DaemonSet pods alone, so a budget on them holds nothing up.
		if b.matches(x) && !staysOnDrain(x) && x.DeletionTimestamp == nil && x.Status.Phase != corev1.PodSucceeded && x.Status.Phase != corev1.PodFailed {
			if o := metav1.GetControllerOf(x); o == nil || o.Kind == "Job" {
				return "", false // it runs to its end, and then the budget is out of the way
			}
			mine = append(mine, x)
		}
	}
	if len(mine) == 0 {
		return "", false
	}
	// Kubernetes may count fewer pods than the workload asks for: with a plain number as minAvailable it
	// counts those that exist, so a StatefulSet that starts its pods one by one, or a Deployment in the
	// middle of a rollout, makes the budget look tighter than it is.
	asked, known, seen := int32(0), true, map[string]bool{}
	for _, x := range mine {
		kind, name := workloadOf(x)
		k := kind + "/" + p.Namespace + "/" + name
		if seen[k] {
			continue
		}
		seen[k] = true
		n, ok := replicas[k]
		known = known && ok
		asked += n
	}
	if !known && (p.Spec.MinAvailable == nil || p.Spec.MinAvailable.Type == intstr.Int) && p.Spec.MaxUnavailable == nil {
		return "", false
	}
	expected := max(st.ExpectedPods, asked)
	if st.DesiredHealthy >= expected {
		all := fmt.Sprintf("all %d pods", expected)
		if expected == 1 {
			all = "its only pod"
		}
		return fmt.Sprintf("%s keeps %s running, so none can ever be evicted: draining its node gets stuck. Run more pods or relax the budget.", budgetRule(p), all), true
	}
	// With one worker node nothing at all can move: that says something about the cluster, not about a
	// budget, and an upgrade adds a node first.
	workers := 0
	for _, n := range nodes {
		if !controlPlane(n) {
			workers++
		}
	}
	if workers < 2 {
		return "", false
	}
	on := ""
	for _, x := range mine { // one still waiting for a node counts by where it may run
		on = firstNonEmpty(on, x.Spec.NodeName)
	}
	if on == "" {
		return "", false
	}
	for _, x := range mine {
		if x.Spec.NodeName != "" && x.Spec.NodeName != on {
			return "", false
		}
		for _, n := range nodes {
			if n.Name != on && mayRunOn(x, n) {
				return "", false
			}
		}
	}
	return fmt.Sprintf("%s keeps %d of %d pods running, but they can run on no node other than %s%s: draining it gets stuck, unless another such node is added first.",
		budgetRule(p), st.DesiredHealthy, expected, on, onlyBecause(mine[0])), false
}

// askedReplicas is how many pods each Deployment and StatefulSet asks for, by "kind/namespace/name".
func (c *cluster) askedReplicas() map[string]int32 {
	out := map[string]int32{}
	for _, d := range listed(c, "deployments", c.deploys) {
		out["Deployment/"+d.Namespace+"/"+d.Name] = ptrOr(d.Spec.Replicas, 1)
	}
	for _, d := range listed(c, "statefulsets", c.sts) {
		out["StatefulSet/"+d.Namespace+"/"+d.Name] = ptrOr(d.Spec.Replicas, 1)
	}
	return out
}

func controlPlane(n *corev1.Node) bool {
	return slices.ContainsFunc(n.Spec.Taints, func(t corev1.Taint) bool {
		return t.Key == "node-role.kubernetes.io/control-plane" || t.Key == "node-role.kubernetes.io/master"
	})
}

// onlyBecause names what keeps a pod off the other nodes.
func onlyBecause(p *corev1.Pod) string {
	if len(p.Spec.NodeSelector) > 0 {
		return " (node selector " + labels.SelectorFromSet(p.Spec.NodeSelector).String() + ")"
	}
	if a := p.Spec.Affinity; a != nil && a.NodeAffinity != nil && a.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil {
		return " (node affinity)"
	}
	return " (the others have taints they don't tolerate)"
}

// mayRunOn says whether a pod's node rules and tolerations allow a node. A cordon, or a node that isn't
// ready, passes, so neither counts against it.
func mayRunOn(p *corev1.Pod, n *corev1.Node) bool {
	n = reopened(n)
	if ok, err := nodeaffinity.GetRequiredNodeAffinity(p).Match(n); err != nil || !ok {
		return false
	}
	for i := range n.Spec.Taints {
		t := &n.Spec.Taints[i]
		if t.Effect == corev1.TaintEffectPreferNoSchedule {
			continue
		}
		tolerated := false
		for _, tol := range p.Spec.Tolerations {
			tolerated = tolerated || tolerates(tol, t)
		}
		if !tolerated {
			return false
		}
	}
	return true
}

// judgeBudgets marks the budgets that hold a drain up in their list, and says why.
func judgeBudgets(t *metav1.Table, cols []string, rows []Resource, pods []*corev1.Pod, nodes []*corev1.Node, replicas map[string]int32) []string {
	for i := range rows {
		var p policyv1.PodDisruptionBudget
		why := ""
		if json.Unmarshal(t.Rows[i].Object.Raw, &p) == nil {
			always := false
			if why, always = strictBudget(&p, pods, nodes, replicas); why != "" {
				rows[i].Status, rows[i].Health = tiedPods, HealthWarn
				if always {
					rows[i].Status, rows[i].Health = tooStrict, HealthBad
				}
			}
		}
		rows[i].Cols = append(rows[i].Cols, why)
	}
	return append(cols, "Why")
}
