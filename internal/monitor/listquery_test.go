package monitor

import (
	"slices"
	"testing"
	"time"
)

func listNames(q ResourceQuery, columns []string, rows []Resource) ([]string, ResourceList) {
	out := newResourceList("pods", columns, true)
	q.Kind = "pods"
	out.apply(rows, q)
	var names []string
	for _, r := range out.Items {
		names = append(names, r.Name)
	}
	return names, out
}

func TestListSearch(t *testing.T) {
	cols := []string{"Restarts", "Node", "Cluster IP", "Images"}
	rows := []Resource{
		{Cluster: "rpc", Namespace: "shop", Name: "api-1", Status: "Running", Cols: []string{"0", "node-a", "10.0.0.1", "nginx:1.27"}},
		{Cluster: "main", Namespace: "shop", Name: "rpc-1", Status: "Running", Cols: []string{"3", "node-b", "10.0.0.2", "redis:7"}},
		{Cluster: "main", Namespace: "store", Name: "web-rpc", Status: "Completed", Cols: []string{"0", "node-b", "10.0.0.3", "web app"}},
	}
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"", []string{"rpc-1", "web-rpc", "api-1"}},
		{"RPC", []string{"rpc-1", "web-rpc"}}, // not the cluster of that name
		{"cluster:rpc", []string{"api-1"}},
		{"-cluster:rpc", []string{"rpc-1", "web-rpc"}},
		{"rpc*", []string{"rpc-1"}},
		{"*rpc", []string{"web-rpc"}},
		{"*", []string{"rpc-1", "web-rpc", "api-1"}},
		{"name:w*c", []string{"web-rpc"}},
		{"rpc -status:completed", []string{"rpc-1"}},
		{"ns:store", []string{"web-rpc"}},
		{"node:node-b shop", []string{"rpc-1"}},
		{"clusterip:10.0.0.1", []string{"api-1"}},
		{"nginx:1.27", []string{"api-1"}}, // no column nginx: as typed
		{`images:"web app"`, []string{"web-rpc"}},
		{"rpc -", []string{"rpc-1", "web-rpc"}}, // still typing
		{"rpc name:", []string{"rpc-1", "web-rpc"}},
		{"nope", nil},
	} {
		if got, _ := listNames(ResourceQuery{Search: c.q}, cols, rows); !slices.Equal(got, c.want) {
			t.Errorf("search %q = %v, want %v", c.q, got, c.want)
		}
	}
}

func TestTextMatchesWildcard(t *testing.T) {
	for _, c := range []struct {
		value, pattern string
		want           bool
	}{
		{"web-api-1", "web*1", true}, {"web-api-1", "web*api*", true}, {"web-api-1", "api*", false},
		{"aba", "ab*ba", false}, {"abba", "ab*ba", true}, {"", "*", true}, {"a", "**", true},
	} {
		if got := textMatches(c.value, c.pattern); got != c.want {
			t.Errorf("textMatches(%q, %q) = %v", c.value, c.pattern, got)
		}
	}
}

func TestListHiddenStatuses(t *testing.T) {
	rows := []Resource{{Name: "a", Status: "Running"}, {Name: "b", Status: "Completed"}, {Name: "c", Status: "Completed"}, {Name: "d", Status: "Error", Health: HealthBad}}
	got, list := listNames(ResourceQuery{HideStatus: []string{"Completed"}}, nil, rows)
	if !slices.Equal(got, []string{"a", "d"}) || list.Total != 2 || list.Hidden != 2 || list.Statuses["Completed"] != 2 || list.Problems != 1 {
		t.Fatalf("got %v %+v", got, list)
	}
}

// The sort covers every row, not only the ones the limit lets through.
func TestListSort(t *testing.T) {
	now := time.Now()
	cols := []string{"Restarts", "Ready"}
	rows := []Resource{
		{Name: "a", Created: now.Add(-3 * time.Hour), Started: now.Add(-time.Minute), Cols: []string{"10", "1/1"}, Usage: &RowUsage{CPU: 5}},
		{Name: "b", Created: now.Add(-1 * time.Hour), Started: now.Add(-time.Hour), Cols: []string{"2", "10/10"}, Usage: &RowUsage{CPU: 50}},
		{Name: "c", Created: now.Add(-2 * time.Hour), Cols: []string{"", "2/3"}},
	}
	for _, c := range []struct {
		q    ResourceQuery
		want []string
	}{
		{ResourceQuery{}, []string{"a", "b", "c"}},
		{ResourceQuery{Sort: "age", Limit: 1}, []string{"b"}},
		{ResourceQuery{Sort: "age", Reverse: true}, []string{"a", "c", "b"}},
		{ResourceQuery{Sort: "started"}, []string{"a", "b", "c"}}, // restarted a minute ago; c never started
		{ResourceQuery{Sort: "started", Reverse: true}, []string{"c", "b", "a"}},
		{ResourceQuery{Sort: "c:Restarts"}, []string{"b", "a", "c"}},
		{ResourceQuery{Sort: "c:Ready"}, []string{"a", "c", "b"}},
		{ResourceQuery{Sort: "cpu"}, []string{"b", "a", "c"}},
		{ResourceQuery{Sort: "c:Gone"}, []string{"a", "b", "c"}},
	} {
		if got, _ := listNames(c.q, cols, rows); !slices.Equal(got, c.want) {
			t.Errorf("sort %q reverse %v = %v, want %v", c.q.Sort, c.q.Reverse, got, c.want)
		}
	}
}

func TestCompareValues(t *testing.T) {
	want := []string{"1", "2/3", "10/10", "45s", "10m", "1h", "47h", "3d", "3d4h", "500Mi", "20Gi", "100Gi", "1Ti", "", "default", "web-1"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, compareValues)
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
