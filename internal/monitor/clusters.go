package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// The Clusters list isn't a Kubernetes resource: it has one row per connected cluster, built from
// its nodes. On a cluster row RowUsage reads like a node's, summed over every node: CPU/Mem = used
// now (metrics API), CPUReq/MemReq = what the pods request, CPULim/MemLim = allocatable.

// ClusterNode is one node in a cluster's summary.
type ClusterNode struct {
	Name    string   `json:"name"`
	Ready   bool     `json:"ready"`
	Roles   []string `json:"roles,omitempty"`
	Pool    string   `json:"pool"`
	Version string   `json:"version"`
	Usage   RowUsage `json:"usage"`
}

// ClusterSummary is a cluster's Summary: its nodes and their totals.
type ClusterSummary struct {
	Version string `json:"version,omitempty"`
	// Metrics is false when the cluster has no metrics API: used numbers are then -1.
	Metrics bool          `json:"metrics"`
	Total   RowUsage      `json:"total"`
	Cap     RowUsage      `json:"capacity"` // CPULim/MemLim: total capacity (allocatable is in Total)
	Nodes   []ClusterNode `json:"nodes"`
	Pools   []NodePool    `json:"pools"`
	Ready   int           `json:"ready"`
	Oldest  time.Time     `json:"oldest,omitzero"` // the oldest node's creation: about when the cluster was made
	Pods    int           `json:"pods"`            // pods holding resources on a node
}

// NodePool is a group of nodes sharing a pool label (AKS agent pool, EKS node group, GKE node
// pool, Karpenter node pool...), "default" when a node has none.
type NodePool struct {
	Name  string `json:"name"`
	Nodes int    `json:"nodes"`
	Ready int    `json:"ready"`
}

// poolsCell is the Node pools column: each pool with its node count, "system ×2, user ×3".
func poolsCell(pools []NodePool) string {
	parts := make([]string, len(pools))
	for i, p := range pools {
		parts[i] = fmt.Sprintf("%s ×%d", p.Name, p.Nodes)
	}
	return strings.Join(parts, ", ")
}

func (c *cluster) currentVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.version
}

// clusterInfo sums a cluster's nodes. metrics is live node usage by node name, nil without a
// metrics API.
func (c *cluster) clusterInfo(metrics map[string]ResourceNumbers) ClusterSummary {
	info := ClusterSummary{Version: c.currentVersion(), Metrics: metrics != nil, Nodes: []ClusterNode{}}
	info.Total = RowUsage{CPU: -1, Mem: -1, CPUReq: -1, MemReq: -1}
	nodes, _ := c.nodes.List(labels.Everything())
	var req map[string]ResourceNumbers
	podsKnown := c.synced("pods")
	if podsKnown {
		pods, _ := c.pods.List(labels.Everything())
		req, _ = nodeRequests(pods)
		for _, p := range pods {
			if podHoldsResources(p) {
				info.Pods++
			}
		}
		info.Total.CPUReq, info.Total.MemReq = 0, 0
	}
	if metrics != nil {
		info.Total.CPU, info.Total.Mem = 0, 0
	}
	for _, n := range nodes {
		u := *nodeRowUsage(n, req, podsKnown)
		if m, ok := metrics[n.Name]; ok {
			u.CPU, u.Mem = m.CPU, m.Memory
			info.Total.CPU += m.CPU
			info.Total.Mem += m.Memory
		}
		info.Total.CPULim += u.CPULim
		info.Total.MemLim += u.MemLim
		if podsKnown {
			info.Total.CPUReq += u.CPUReq
			info.Total.MemReq += u.MemReq
		}
		if t := n.CreationTimestamp.Time; info.Oldest.IsZero() || t.Before(info.Oldest) {
			info.Oldest = t
		}
		cpu, mem := n.Status.Capacity[corev1.ResourceCPU], n.Status.Capacity[corev1.ResourceMemory]
		info.Cap.CPULim += cpu.MilliValue()
		info.Cap.MemLim += mem.Value()
		ready := false
		if cond := nodeCondition(n, corev1.NodeReady); cond != nil && cond.Status == corev1.ConditionTrue {
			ready = true
			info.Ready++
		}
		var roles []string
		for l := range n.Labels {
			if r, ok := strings.CutPrefix(l, "node-role.kubernetes.io/"); ok {
				roles = append(roles, r)
			}
		}
		slices.Sort(roles)
		info.Nodes = append(info.Nodes, ClusterNode{Name: n.Name, Ready: ready, Roles: roles, Pool: poolOf(n), Version: n.Status.NodeInfo.KubeletVersion, Usage: u})
	}
	slices.SortFunc(info.Nodes, func(a, b ClusterNode) int { return strings.Compare(a.Pool+"/"+a.Name, b.Pool+"/"+b.Name) })
	info.Pools = []NodePool{}
	for _, n := range info.Nodes { // sorted by pool, so each pool's nodes are together
		if k := len(info.Pools); k == 0 || info.Pools[k-1].Name != n.Pool {
			info.Pools = append(info.Pools, NodePool{Name: n.Pool})
		}
		p := &info.Pools[len(info.Pools)-1]
		p.Nodes++
		if n.Ready {
			p.Ready++
		}
	}
	return info
}

// clusterRow is a cluster's row in the Clusters list.
func (c *cluster) clusterRow(metrics map[string]ResourceNumbers) Resource {
	info := c.clusterInfo(metrics)
	n := len(info.Nodes)
	status, h := "Ready", HealthOK
	switch {
	case n == 0:
		status, h = "No nodes", HealthWarn
	case info.Ready == 0:
		status, h = "No node ready", HealthBad
	case info.Ready < n:
		status, h = fmt.Sprintf("%d of %d nodes ready", info.Ready, n), HealthWarn
	}
	pods := "–"
	if c.synced("pods") {
		pods = fmt.Sprint(info.Pods)
	}
	total := info.Total
	return Resource{Name: c.name, Status: status, Health: h, Created: info.Oldest,
		Cols:  []string{fmt.Sprint(n), poolsCell(info.Pools), info.Version, pods},
		Usage: &total}
}

func listClusters(c *cluster) []Resource {
	return []Resource{c.clusterRow(nil)}
}

// clusterYAML is the YAML tab of a cluster: its version, node count and totals, as plain numbers.
func clusterYAML(name string, info ClusterSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "cluster: %s\nversion: %s\nnodes: %d\nreadyNodes: %d\npods: %d\n", name, info.Version, len(info.Nodes), info.Ready, info.Pods)
	t := info.Total
	fmt.Fprintf(&b, "cpu:\n  capacity: %dm\n  allocatable: %dm\n", info.Cap.CPULim, t.CPULim)
	if t.CPUReq >= 0 {
		fmt.Fprintf(&b, "  requested: %dm\n", t.CPUReq)
	}
	if t.CPU >= 0 {
		fmt.Fprintf(&b, "  used: %dm\n", t.CPU)
	}
	fmt.Fprintf(&b, "memory:\n  capacity: %s\n  allocatable: %s\n", fmtBytes(info.Cap.MemLim), fmtBytes(t.MemLim))
	if t.MemReq >= 0 {
		fmt.Fprintf(&b, "  requested: %s\n", fmtBytes(t.MemReq))
	}
	if t.Mem >= 0 {
		fmt.Fprintf(&b, "  used: %s\n", fmtBytes(t.Mem))
	}
	b.WriteString("nodePools:\n")
	for _, p := range info.Pools {
		fmt.Fprintf(&b, "  - name: %s\n    nodes: %d\n    ready: %d\n", p.Name, p.Nodes, p.Ready)
	}
	b.WriteString("nodeList:\n")
	for _, n := range info.Nodes {
		fmt.Fprintf(&b, "  - name: %s\n    pool: %s\n    ready: %t\n    version: %s\n", n.Name, n.Pool, n.Ready, n.Version)
	}
	return b.String()
}

// clusterDetail is the YAML tab and console commands of a cluster.
func (m *Manager) clusterDetail(clusterName string) (ResourceDetail, error) {
	c, err := m.cluster(clusterName)
	if err != nil {
		return ResourceDetail{}, err
	}
	if !c.synced("nodes") {
		return ResourceDetail{}, fmt.Errorf("%s: nodes aren't loaded yet", clusterName)
	}
	metrics, _ := c.allNodeMetrics()
	return ResourceDetail{Cluster: clusterName, Kind: "clusters", Name: clusterName, YAML: clusterYAML(clusterName, c.clusterInfo(metrics)), Events: []Resource{},
		Commands: []string{kubectl(clusterName, "", "get nodes -o wide"), kubectl(clusterName, "", "top nodes"), kubectl(clusterName, "", "version")}}, nil
}
