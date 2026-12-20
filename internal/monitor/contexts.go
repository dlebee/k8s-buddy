package monitor

import (
	"maps"
	"slices"
	"time"

	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/kube"
)

// missingGrace is how long a context missing from the kubeconfig is still shown and watched, with
// its alerts kept: long enough for a tool that rewrites the kubeconfig, or a quick switch to
// another file and back.
const missingGrace = 30 * time.Minute

// contextMove is a cluster that came back under another context name: from's data moves to to.
type contextMove struct{ from, to string }

// planContexts updates what the settings remember about contexts for the kubeconfig's current
// contexts, and reports the moves it made and whether anything changed:
//   - a context that came back is no longer marked missing;
//   - a context that went missing (one with settings, a record, or in known: monitored or with
//     alerts) is marked missing from now;
//   - one missing for config.ContextKeep is forgotten, settings and all;
//   - a missing context whose cluster (by kube-system UID) is back under another name has its
//     settings moved to that name, when that's the only missing and the only present name for
//     the cluster.
func planContexts(st *config.Settings, contexts []kube.Context, known []string, now time.Time) ([]contextMove, bool) {
	present := make(map[string]kube.Context, len(contexts))
	for _, c := range contexts {
		present[c.Name] = c
	}
	if st.Contexts == nil {
		st.Contexts = map[string]config.ContextRecord{}
	}
	changed := false
	for name := range present {
		if r, ok := st.Contexts[name]; ok && (!r.GoneSince.IsZero() || r.MovedTo != "") {
			r.GoneSince, r.MovedTo = time.Time{}, ""
			st.Contexts[name] = r
			changed = true
		}
	}
	names := append(st.ContextNames(), known...)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if _, ok := present[name]; ok || name == "" || name == AzureCluster {
			continue
		}
		r := st.Contexts[name]
		switch {
		case r.GoneSince.IsZero():
			r.GoneSince = now
			st.Contexts[name] = r
			changed = true
		case now.Sub(r.GoneSince) >= config.ContextKeep:
			st.ForgetContext(name)
			changed = true
		}
	}
	// Move only when it's clear which name became which: exactly one missing context and one
	// in the kubeconfig lead to the cluster. Two names for one cluster (an admin and a read-only
	// context) that leave together keep their own settings.
	type side struct{ gone, back []string }
	byUID := map[string]*side{}
	at := func(uid string) *side {
		if byUID[uid] == nil {
			byUID[uid] = &side{}
		}
		return byUID[uid]
	}
	for _, name := range slices.Sorted(maps.Keys(present)) {
		if uid := st.Contexts[name].UIDFor(present[name].Fingerprint); uid != "" {
			at(uid).back = append(at(uid).back, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(st.Contexts)) {
		r := st.Contexts[name]
		if _, back := present[name]; !back && r.MovedTo == "" && r.UID() != "" {
			at(r.UID()).gone = append(at(r.UID()).gone, name)
		}
	}
	var moves []contextMove
	for _, uid := range slices.Sorted(maps.Keys(byUID)) {
		if sd := byUID[uid]; len(sd.gone) == 1 && len(sd.back) == 1 {
			st.MoveContext(sd.gone[0], sd.back[0])
			moves = append(moves, contextMove{sd.gone[0], sd.back[0]})
			changed = true
		}
	}
	return moves, changed
}

// rememberContexts applies planContexts to the settings, then moves the alerts, usage history
// and collected logs of every cluster that came back under another name.
func (m *Manager) rememberContexts(contexts []kube.Context) {
	now := time.Now()
	m.mu.Lock()
	known := slices.Collect(maps.Keys(m.running))
	hist, logs := m.hist, m.logs
	m.mu.Unlock()
	known = append(known, m.store.Clusters()...)

	probe := m.settings.Get()
	if _, changed := planContexts(&probe, contexts, known, now); !changed {
		return
	}
	var moves []contextMove
	if err := m.settings.Update(func(st *config.Settings) { moves, _ = planContexts(st, contexts, known, now) }); err != nil {
		m.log.Warn("remember contexts", "err", err)
		return
	}
	for _, mv := range moves {
		m.store.RenameCluster(mv.from, mv.to)
		if hist != nil {
			if err := hist.RenameCluster(mv.from, mv.to); err != nil {
				m.log.Warn("move usage history", "from", mv.from, "to", mv.to, "err", err)
			}
		}
		if logs != nil {
			if err := logs.RenameCluster(mv.from, mv.to); err != nil {
				m.log.Warn("move collected logs", "from", mv.from, "to", mv.to, "err", err)
			}
		}
		m.log.Info("same cluster under another context name: moved its settings and data", "from", mv.from, "to", mv.to)
	}
}

// onClusterUID remembers which cluster a context's kubeconfig entry leads to. The settings
// change that follows runs a reconcile, which moves the data of a context that was this cluster
// under another name.
func (m *Manager) onClusterUID(c *cluster, uid string) {
	if r := m.settings.Get().Contexts[c.name]; r.UIDFor(c.fingerprint) == uid && r.UID() == uid {
		return
	}
	err := m.settings.Update(func(st *config.Settings) {
		if st.Contexts == nil {
			st.Contexts = map[string]config.ContextRecord{}
		}
		r := st.Contexts[c.name]
		if r.Learn(c.fingerprint, uid) {
			st.Contexts[c.name] = r
		}
	})
	if err != nil {
		m.log.Warn("remember cluster id", "context", c.name, "err", err)
	}
}
