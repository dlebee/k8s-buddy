package alert

import (
	"slices"
	"testing"
	"time"
)

func TestExcludedClusterAlertsClearAndStayCleared(t *testing.T) {
	s := NewStore()
	s.Observe(Alert{Key: "unreachable", Source: "connectivity", Cluster: "stale", Severity: Notice, Title: "Can't reach stale"})
	s.Observe(Alert{Key: "pvc-pending/a/b", Source: "pvcs", Cluster: "live", Severity: Warning, Title: "PVC stuck"})

	s.Configure([]Filter{ExcludeClusters([]string{"stale"})}, 100, time.Hour, Notice)
	if got := s.ActiveByCluster(); got["stale"] != 0 || got["live"] != 1 {
		t.Fatalf("after exclude: %v", got)
	}

	// A monitor that was mid-request when it got cancelled reports late.
	s.Observe(Alert{Key: "unreachable", Source: "connectivity", Cluster: "stale", Severity: Notice, Title: "Can't reach stale"})
	if got := s.ActiveByCluster(); got["stale"] != 0 {
		t.Fatalf("late report re-raised alert: %v", got)
	}

	s.PurgeClusters([]string{"stale"})
	for _, a := range s.List(Query{Scope: "all"}) {
		if a.Cluster == "stale" {
			t.Fatalf("excluded cluster still in history: %+v", a)
		}
	}
	if n := len(s.List(Query{Scope: "all"})); n != 1 {
		t.Fatalf("history len = %d, want 1 (live cluster only)", n)
	}
}

func TestStateAlertResolvesWhenMissing(t *testing.T) {
	s := NewStore()
	s.Observe(Alert{Key: "k1", Source: "pods", Cluster: "c", Severity: Warning})
	s.Observe(Alert{Key: "k2", Source: "pods", Cluster: "c", Severity: Warning})
	s.ResolveMissing("c", "pods", map[string]bool{"k2": true})
	if sum := s.Summary(); sum.Pending != 1 {
		t.Fatalf("pending = %d, want 1", sum.Pending)
	}
	if h := s.List(Query{Scope: "all"}); len(h) != 2 || !h[1].Resolved {
		t.Fatalf("history should keep the resolved alert: %+v", h)
	}
}

func TestTransientCountsAndSnooze(t *testing.T) {
	s := NewStore()
	now := time.Now()
	s.now = func() time.Time { return now }
	s.Record(Alert{Key: "restart/x", Cluster: "c", Severity: Warning, Count: 2})
	s.Record(Alert{Key: "restart/x", Cluster: "c", Severity: Warning})
	l := s.List(Query{})
	if len(l) != 1 || l[0].Count != 3 {
		t.Fatalf("got %+v", l)
	}
	s.Ack(l[0].ID)
	if s.Summary().Pending != 0 {
		t.Fatal("snoozed alert still pending")
	}
	if l := s.List(Query{Scope: "active"}); len(l) != 1 || !l[0].Snoozed {
		t.Fatalf("active should list it as snoozed: %+v", l)
	}
	now = now.Add(5 * time.Hour)
	if s.Summary().Pending != 1 {
		t.Fatal("snooze should expire")
	}
	if l := s.List(Query{Scope: "active"}); len(l) != 1 || l[0].Snoozed {
		t.Fatalf("listed as snoozed after the snooze ended: %+v", l)
	}
}

func TestRetainClustersDropsUnknown(t *testing.T) {
	s := NewStore()
	s.Observe(Alert{Key: "a", Cluster: "gone", Severity: Warning})
	s.Observe(Alert{Key: "b", Cluster: "kept", Severity: Warning})
	s.RetainClusters([]string{"kept"})
	h := s.List(Query{Scope: "all"})
	if len(h) != 1 || h[0].Cluster != "kept" {
		t.Fatalf("got %+v", h)
	}
}

func TestListAndAckAllByClusters(t *testing.T) {
	s := NewStore()
	for _, c := range []string{"a", "b", "c"} {
		s.Observe(Alert{Key: "k", Cluster: c, Severity: Warning})
	}
	if n := len(s.List(Query{Clusters: []string{"a", "c"}})); n != 2 {
		t.Fatalf("list by clusters: %d", n)
	}
	s.AckAll([]string{"a", "b"})
	if l := s.List(Query{}); len(l) != 1 || l[0].Cluster != "c" {
		t.Fatalf("ack-all by clusters: %+v", l)
	}
}

func TestRenameClusterMovesAlertsWithoutNotifying(t *testing.T) {
	s := NewStore()
	s.Observe(Alert{Key: "pod-crash|buddy-demo/api", Cluster: "shop", Severity: Warning, Title: "api crashes"})
	s.Observe(Alert{Key: "pvc-pending|buddy-demo/data", Cluster: "shop", Severity: Warning})
	s.Observe(Alert{Key: "pvc-pending|buddy-demo/data", Cluster: "shop-vault", Severity: Warning})
	ev, stop := s.Subscribe()
	defer stop()

	s.RenameCluster("shop", "shop-vault")
	select {
	case e := <-ev:
		if e.Type == EventNew {
			t.Fatalf("moving announced a new alert: %+v", e)
		}
	default:
	}
	// The same alert seen again under the new name is the moved one, not a new one.
	s.Observe(Alert{Key: "pod-crash|buddy-demo/api", Cluster: "shop-vault", Severity: Warning, Title: "api crashes"})
	for {
		select {
		case e := <-ev:
			if e.Type == EventNew {
				t.Fatalf("observing a moved alert again announced it as new: %+v", e)
			}
			continue
		default:
		}
		break
	}
	active := s.List(Query{})
	if len(active) != 2 {
		t.Fatalf("active: %+v", active)
	}
	for _, a := range active {
		if a.Cluster != "shop-vault" {
			t.Fatalf("not moved: %+v", a)
		}
	}
	for _, a := range s.List(Query{Scope: "all"}) {
		if a.Cluster == "shop" {
			t.Fatalf("history not moved: %+v", a)
		}
	}
	if !slices.Contains(s.Clusters(), "shop-vault") || slices.Contains(s.Clusters(), "shop") {
		t.Fatalf("clusters: %v", s.Clusters())
	}
}

func TestMutedAlertsListedOnlyWhenAsked(t *testing.T) {
	s := NewStore()
	web := Alert{Key: "pod-crash|shop/web", Source: "pods", Cluster: "a", Severity: Warning, Title: "web keeps crashing"}
	s.Observe(web)
	id := s.List(Query{})[0].ID
	mute := func(keys ...string) { s.Configure([]Filter{Mute(keys)}, 100, time.Hour, Notice) }
	asked := Query{Scope: "active", Muted: true}

	mute(web.FullKey())
	s.Observe(web)
	if n := s.Summary(); n.Pending != 0 || n.Active != 0 || len(s.List(Query{Scope: "active"})) != 0 {
		t.Fatalf("a muted alert still counts: %+v", n)
	}
	if l := s.List(asked); len(l) != 1 || !l[0].Muted || l[0].Resolved || l[0].ID != id {
		t.Fatalf("not listed as muted: %+v", l)
	}
	if l := s.List(Query{Clusters: []string{"b"}, Muted: true}); len(l) != 0 {
		t.Fatalf("listed for another cluster: %+v", l)
	}

	ch, stop := s.Subscribe()
	defer stop()
	mute()
	if l := s.List(asked); len(l) != 1 || l[0].Muted || l[0].Resolved || s.Summary().Pending != 1 || len(s.List(Query{Scope: "all"})) != 1 {
		t.Fatalf("unmuting should continue the same alert: %+v", l)
	}
	if ev := <-ch; ev.Type == EventNew {
		t.Fatal("unmuting announced the alert as new")
	}

	mute(web.FullKey())
	s.ResolveMissing("a", "pods", nil)
	if l := s.List(asked); len(l) != 0 {
		t.Fatalf("a muted problem that ended is still listed: %+v", l)
	}
}

func TestMutedAlertsFollowTheirCluster(t *testing.T) {
	s := NewStore()
	s.Configure([]Filter{Mute([]string{"a|k", "b|k"})}, 100, time.Hour, Notice)
	s.Record(Alert{Key: "k", Cluster: "a", Severity: Warning, Count: 2})
	s.Record(Alert{Key: "k", Cluster: "a", Severity: Warning})
	s.RenameCluster("a", "b")
	l := s.List(Query{Muted: true})
	if len(l) != 1 || l[0].Cluster != "b" || l[0].Count != 3 {
		t.Fatalf("after the rename: %+v", l)
	}
	if h := s.List(Query{Scope: "all"}); len(h) != 0 {
		t.Fatalf("muted alerts don't go in the history: %+v", h)
	}
	s.Configure([]Filter{ExcludeClusters([]string{"b"}), Mute([]string{"b|k"})}, 100, time.Hour, Notice)
	if l := s.List(Query{Muted: true}); len(l) != 0 {
		t.Fatalf("listed for an excluded cluster: %+v", l)
	}
	s.Configure([]Filter{Mute([]string{"b|k"})}, 100, time.Hour, Notice)
	s.Record(Alert{Key: "k", Cluster: "b", Severity: Warning})
	s.RetainClusters([]string{"a"})
	if l := s.List(Query{Muted: true}); len(l) != 0 {
		t.Fatalf("listed for a cluster that is gone: %+v", l)
	}
}

// The mute moves to the new name in the settings before the alerts do.
func TestMutedAlertStaysMutedWhenItsClusterIsRenamed(t *testing.T) {
	s := NewStore()
	s.Configure([]Filter{Mute([]string{"a|k"})}, 100, time.Hour, Notice)
	s.Observe(Alert{Key: "k", Source: "pods", Cluster: "a", Severity: Warning})
	s.Configure([]Filter{Mute([]string{"b|k"})}, 100, time.Hour, Notice)
	s.RenameCluster("a", "b")
	if l := s.List(Query{Scope: "active", Muted: true}); len(l) != 1 || !l[0].Muted || l[0].Cluster != "b" || s.Summary().Pending != 0 {
		t.Fatalf("after the rename: %+v", l)
	}
}

func TestMutedAlertsTellListsAndSurviveARestart(t *testing.T) {
	path := t.TempDir() + "/history.json"
	s := NewStore()
	now := time.Now().Truncate(time.Second)
	s.now = func() time.Time { return now }
	web := Alert{Key: "k", Source: "pods", Cluster: "a", Severity: Warning}
	s.Observe(web)
	first := s.List(Query{})[0]
	s.Ack(first.ID)
	mute, open := []Filter{Mute([]string{"a|k", "a|new"})}, []Filter{Mute(nil)}
	s.Configure(mute, 100, time.Hour, Notice)

	ch, stop := s.Subscribe()
	defer stop()
	events := func() (n int) {
		for len(ch) > 0 {
			if ev := <-ch; ev.Type != EventChanged {
				t.Errorf("event %s for a muted alert", ev.Type)
			}
			n++
		}
		return n
	}
	other := Alert{Key: "new", Source: "nodes", Cluster: "a", Severity: Warning}
	s.Observe(other)
	if events() != 1 {
		t.Error("lists aren't told that a muted problem started")
	}
	s.Observe(other)
	if events() != 0 {
		t.Error("told again though nothing changed")
	}
	s.ResolveMissing("a", "nodes", nil)
	if events() != 1 {
		t.Error("lists aren't told that a muted problem ended")
	}

	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	s = NewStore()
	if err := s.Load(path); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	s.now = func() time.Time { return now }
	s.Configure(mute, 100, time.Hour, Notice)
	s.Observe(web)
	s.Configure(open, 100, time.Hour, Notice)
	h := s.List(Query{Scope: "all"})
	if len(h) != 1 || h[0].ID != first.ID || h[0].Resolved || !h[0].FirstSeen.Equal(first.FirstSeen) {
		t.Fatalf("should continue the same alert after a restart: %+v", h)
	}
	if h[0].Snoozed || s.Summary().Pending != 1 {
		t.Fatalf("unmuted, but still snoozed: %+v", h)
	}
}
