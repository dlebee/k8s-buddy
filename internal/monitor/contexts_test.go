package monitor

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/kube"
)

func ctxs(pairs ...string) []kube.Context {
	var out []kube.Context
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, kube.Context{Name: pairs[i], Fingerprint: pairs[i+1]})
	}
	return out
}

func TestPlanContextsMarksMissingAndBack(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st := config.Settings{ClusterTags: map[string][]string{"shop": {"prod"}}}

	// shop left the kubeconfig; web was monitored (known) and left too; api is there.
	if _, changed := planContexts(&st, ctxs("api", "fp-api"), []string{"web"}, now); !changed {
		t.Fatal("expected a change")
	}
	for _, n := range []string{"shop", "web"} {
		if !st.Contexts[n].GoneSince.Equal(now) {
			t.Fatalf("%s not marked missing: %+v", n, st.Contexts)
		}
	}
	if _, ok := st.Contexts["api"]; ok {
		t.Fatal("a context in the kubeconfig with nothing learned needs no record")
	}
	// Nothing new: no change, so no settings write every 30 seconds.
	if _, changed := planContexts(&st, ctxs("api", "fp-api"), []string{"web"}, now.Add(time.Hour)); changed {
		t.Fatal("unchanged kubeconfig reported a change")
	}
	// shop is back: no longer missing, its tag still there.
	planContexts(&st, ctxs("api", "fp-api", "shop", "fp-shop"), nil, now.Add(2*time.Hour))
	if !st.Contexts["shop"].GoneSince.IsZero() || !slices.Equal(st.ClusterTags["shop"], []string{"prod"}) {
		t.Fatalf("shop back: %+v %v", st.Contexts["shop"], st.ClusterTags)
	}
}

func TestPlanContextsForgetsAfterKeep(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st := config.Settings{
		ExcludedContexts: []string{"old"},
		Contexts:         map[string]config.ContextRecord{"old": {GoneSince: now.Add(-config.ContextKeep + time.Hour)}},
	}
	if _, changed := planContexts(&st, nil, nil, now); changed {
		t.Fatal("forgot too early")
	}
	if _, changed := planContexts(&st, nil, nil, now.Add(time.Hour)); !changed {
		t.Fatal("expected the context to be forgotten")
	}
	if len(st.ExcludedContexts) != 0 || len(st.Contexts) != 0 {
		t.Fatalf("left behind: %+v", st)
	}
}

func TestPlanContextsFollowsAClusterToItsNewName(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st := config.Settings{
		MutedKeys: []string{"shop|pod-crash|buddy-demo/api"},
		Contexts: map[string]config.ContextRecord{
			"shop":       {UIDs: []config.ContextUID{{Fingerprint: "fp-direct", UID: "uid-shop"}}},
			"shop-vault": {UIDs: []config.ContextUID{{Fingerprint: "fp-vault", UID: "uid-shop"}}},
		},
	}
	// The vault is on: shop-vault is in the kubeconfig, with an entry seen before; shop is gone.
	moves, _ := planContexts(&st, ctxs("shop-vault", "fp-vault"), nil, now)
	if !slices.Equal(moves, []contextMove{{"shop", "shop-vault"}}) {
		t.Fatalf("moves: %v", moves)
	}
	if !slices.Equal(st.MutedKeys, []string{"shop-vault|pod-crash|buddy-demo/api"}) || st.Contexts["shop"].MovedTo != "shop-vault" {
		t.Fatalf("after the move: %v %+v", st.MutedKeys, st.Contexts["shop"])
	}
	if moves, changed := planContexts(&st, ctxs("shop-vault", "fp-vault"), nil, now.Add(time.Minute)); len(moves) != 0 || changed {
		t.Fatalf("moved twice: %v", moves)
	}
	// The vault is off again: shop is back with its old entry, and everything moves back.
	moves, _ = planContexts(&st, ctxs("shop", "fp-direct"), nil, now.Add(time.Hour))
	if !slices.Equal(moves, []contextMove{{"shop-vault", "shop"}}) || !slices.Equal(st.MutedKeys, []string{"shop|pod-crash|buddy-demo/api"}) {
		t.Fatalf("moving back: %v %v", moves, st.MutedKeys)
	}
}

func TestPlanContextsLeavesTwoNamesForOneClusterAlone(t *testing.T) {
	st := config.Settings{
		MutedKeys: []string{"admin|k"},
		Contexts: map[string]config.ContextRecord{
			"admin":    {UIDs: []config.ContextUID{{Fingerprint: "fp-a", UID: "uid-1"}}},
			"readonly": {UIDs: []config.ContextUID{{Fingerprint: "fp-r", UID: "uid-1"}}},
		},
	}
	// Both in the kubeconfig: two views of one cluster, each with its own settings.
	if moves, _ := planContexts(&st, ctxs("admin", "fp-a", "readonly", "fp-r"), nil, time.Now()); len(moves) != 0 {
		t.Fatalf("moves: %v", moves)
	}
	// A new entry (other credentials) for readonly isn't known yet: nothing moves until its UID is read.
	st.Contexts["admin"] = config.ContextRecord{UIDs: st.Contexts["admin"].UIDs, GoneSince: time.Now()}
	if moves, _ := planContexts(&st, ctxs("readonly", "fp-new"), nil, time.Now()); len(moves) != 0 {
		t.Fatalf("moved on an unknown entry: %v", moves)
	}
}

// A context removed from the kubeconfig stays in the overview for missingGrace, and what the
// user set for it is still there when it comes back.
func TestMissingContextStaysForAWhile(t *testing.T) {
	dir := t.TempDir()
	kc := filepath.Join(dir, "kubeconfig")
	writeKubeconfig(t, kc, "a", "b")
	st, err := config.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(s *config.Settings) {
		s.Kubeconfig = kc
		s.ClusterTags = map[string][]string{"a": {"dev"}}
		s.MutedKeys = []string{"a|pod-crash|buddy-demo/web"}
	}); err != nil {
		t.Fatal(err)
	}
	store := alert.NewStore()
	m := NewManager(st, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	wait, done := context.WithTimeout(ctx, 10*time.Second)
	defer done()
	if _, err := m.ReloadNow(wait); err != nil {
		t.Fatal(err)
	}
	store.Observe(alert.Alert{Key: "pod-crash|buddy-demo/web", Cluster: "a", Severity: alert.Warning})

	writeKubeconfig(t, kc, "b")
	if _, err := m.ReloadNow(wait); err != nil {
		t.Fatal(err)
	}
	var a *ClusterInfo
	for _, c := range m.Overview().Clusters {
		if c.Name == "a" {
			a = &c
		}
	}
	if a == nil || a.GoneSince.IsZero() || a.KeepUntil.Sub(a.GoneSince) != missingGrace {
		t.Fatalf("a should still be shown, marked missing: %+v", a)
	}
	if !hasAlert(store, "a", "pod-crash|buddy-demo/web") {
		t.Fatal("a's alert should stay while it's missing")
	}
	s := st.Get()
	if s.Contexts["a"].GoneSince.IsZero() || !slices.Equal(s.ClusterTags["a"], []string{"dev"}) || len(s.MutedKeys) != 1 {
		t.Fatalf("settings of a missing context: %+v", s)
	}

	// Back in time: the grace is over at the next reload, and a is let go with its alerts.
	m.mu.Lock()
	ca := m.running["a"].c
	m.mu.Unlock()
	ca.mu.Lock()
	ca.goneSince = ca.goneSince.Add(-missingGrace)
	ca.mu.Unlock()
	if _, err := m.ReloadNow(wait); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.Overview().Clusters {
		if c.Name == "a" {
			t.Fatalf("a should be gone after missingGrace: %+v", c)
		}
	}
	if hasAlert(store, "a", "pod-crash|buddy-demo/web") {
		t.Fatal("a's alert should be resolved once it's let go")
	}
	if s := st.Get(); len(s.MutedKeys) != 1 {
		t.Fatal("settings stay after the grace: they're kept for config.ContextKeep")
	}

	writeKubeconfig(t, kc, "a", "b")
	if _, err := m.ReloadNow(wait); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.Overview().Clusters {
		if c.Name == "a" && !c.GoneSince.IsZero() {
			t.Fatalf("a is back but still marked missing: %+v", c)
		}
	}
	if s := st.Get(); !s.Contexts["a"].GoneSince.IsZero() || len(s.MutedKeys) != 1 {
		t.Fatalf("a back: %+v", s.Contexts)
	}
}

// hasAlert reports whether the cluster has the active alert (the test clusters also raise their
// own "can't reach" alert, since nothing listens at their address).
func hasAlert(store *alert.Store, cluster, key string) bool {
	return slices.ContainsFunc(store.List(alert.Query{Clusters: []string{cluster}}), func(a alert.Alert) bool { return a.Key == key })
}

func TestPlanContextsDoesNotGuessBetweenNames(t *testing.T) {
	uid := func(fp string) []config.ContextUID { return []config.ContextUID{{Fingerprint: fp, UID: "uid-1"}} }
	gone := time.Now().Add(-time.Minute)
	st := config.Settings{
		MutedKeys: []string{"admin|k", "readonly|k"},
		Contexts: map[string]config.ContextRecord{
			"admin":    {UIDs: uid("fp-a"), GoneSince: gone},
			"readonly": {UIDs: uid("fp-r"), GoneSince: gone},
			"vault":    {UIDs: uid("fp-v")},
		},
	}
	// Two names for the cluster left and one came: which one it replaces isn't known.
	if moves, _ := planContexts(&st, ctxs("vault", "fp-v"), nil, time.Now()); len(moves) != 0 {
		t.Fatalf("guessed: %v", moves)
	}
	if !slices.Equal(st.MutedKeys, []string{"admin|k", "readonly|k"}) {
		t.Fatalf("settings moved: %v", st.MutedKeys)
	}
}
