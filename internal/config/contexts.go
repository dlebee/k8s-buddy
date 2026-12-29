package config

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// A kubeconfig doesn't stay the same: another file is picked in Settings, a tool rewrites it with
// fresh credentials, or a context is renamed. What the user set for a context (exclusions, mutes,
// Doctor acknowledgements, tags) is keyed by its name. So k8s-buddy remembers each context it saw,
// keeps its settings while it is away, and follows a cluster that comes back under another name.

// ContextRecord is what k8s-buddy remembers about one kubeconfig context.
type ContextRecord struct {
	// UIDs are the clusters this context led to, newest first: the fingerprint of its kubeconfig
	// entry (server, CA, user) and the UID of the cluster's kube-system namespace. With them a
	// context whose entry was seen before is recognised before it connects, and when its account
	// can't read kube-system.
	UIDs []ContextUID `json:"uids,omitempty"`
	// GoneSince is when the context went missing from the kubeconfig; zero while it's there.
	GoneSince time.Time `json:"goneSince,omitzero"`
	// MovedTo is the context its settings moved to: the same cluster, now under that name.
	MovedTo string `json:"movedTo,omitempty"`
}

// ContextUID ties the fingerprint of a context's kubeconfig entry to its cluster's UID.
type ContextUID struct {
	Fingerprint string `json:"fp"`
	UID         string `json:"uid"`
}

const (
	// ContextKeep is how long the settings of a context missing from the kubeconfig are kept.
	ContextKeep = 90 * 24 * time.Hour
	// maxContextUIDs caps the fingerprints remembered per context (each new set of credentials
	// adds one).
	maxContextUIDs = 8
	maxContexts    = 2000
)

// UID is the UID of the cluster the context last led to, or "".
func (r ContextRecord) UID() string {
	if len(r.UIDs) == 0 {
		return ""
	}
	return r.UIDs[0].UID
}

// UIDFor is the UID of the cluster seen behind the kubeconfig entry with this fingerprint, or "".
func (r ContextRecord) UIDFor(fingerprint string) string {
	for _, u := range r.UIDs {
		if u.Fingerprint == fingerprint {
			return u.UID
		}
	}
	return ""
}

// Learn records that the entry with this fingerprint leads to the cluster with this UID, and
// reports whether that's new.
func (r *ContextRecord) Learn(fingerprint, uid string) bool {
	if fingerprint == "" || uid == "" || (len(r.UIDs) > 0 && r.UIDs[0] == ContextUID{fingerprint, uid}) {
		return false
	}
	r.UIDs = slices.DeleteFunc(r.UIDs, func(u ContextUID) bool { return u.Fingerprint == fingerprint })
	r.UIDs = append([]ContextUID{{fingerprint, uid}}, r.UIDs...)
	if len(r.UIDs) > maxContextUIDs {
		r.UIDs = r.UIDs[:maxContextUIDs]
	}
	return true
}

func cloneContexts(in map[string]ContextRecord) map[string]ContextRecord {
	if in == nil {
		return nil
	}
	out := make(map[string]ContextRecord, len(in))
	for k, r := range in {
		r.UIDs = slices.Clone(r.UIDs)
		out[k] = r
	}
	return out
}

func normalizeContexts(in map[string]ContextRecord) map[string]ContextRecord {
	out := map[string]ContextRecord{}
	for k, r := range in {
		r.UIDs = slices.DeleteFunc(slices.Clone(r.UIDs), func(u ContextUID) bool { return u.Fingerprint == "" || u.UID == "" })
		if len(r.UIDs) > maxContextUIDs {
			r.UIDs = r.UIDs[:maxContextUIDs]
		}
		if len(r.UIDs) == 0 {
			r.UIDs = nil
		}
		if k == "" || (r.UIDs == nil && r.GoneSince.IsZero() && r.MovedTo == "") {
			continue
		}
		out[k] = r
	}
	if len(out) > maxContexts {
		// A hand-edited or runaway file: keep the contexts that are present, then the most
		// recently gone.
		names := slices.Collect(maps.Keys(out))
		slices.SortFunc(names, func(a, b string) int {
			ga, gb := out[a].GoneSince, out[b].GoneSince
			switch {
			case ga.IsZero() != gb.IsZero():
				if ga.IsZero() {
					return -1
				}
				return 1
			default:
				return gb.Compare(ga)
			}
		})
		for _, n := range names[maxContexts:] {
			delete(out, n)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// clusterOf is the context a settings key ("context|…") belongs to.
func clusterOf(key string) string { return strings.SplitN(key, "|", 2)[0] }

func renameKey(key, from, to string) string { return to + strings.TrimPrefix(key, from) }

// HasContextSettings reports whether the user set anything for this context: excluded it, muted
// one of its alerts or OOM kills, acknowledged a Doctor finding, tagged it, or picked namespaces
// to collect logs from.
func (s Settings) HasContextSettings(name string) bool {
	if slices.Contains(s.ExcludedContexts, name) || len(s.ClusterTags[name]) > 0 || len(s.LogCollection.Namespaces[name]) > 0 ||
		slices.ContainsFunc(s.MutedKeys, func(k string) bool { return clusterOf(k) == name }) {
		return true
	}
	for k := range s.MutedOOMs {
		if clusterOf(k) == name {
			return true
		}
	}
	for _, a := range s.DoctorAcks {
		if a.Cluster == name {
			return true
		}
	}
	return false
}

// ContextNames lists every context the settings mention, in a record or a setting.
func (s Settings) ContextNames() []string {
	seen := map[string]bool{}
	add := func(n string) {
		if n != "" {
			seen[n] = true
		}
	}
	for n := range s.Contexts {
		add(n)
	}
	for _, n := range s.ExcludedContexts {
		add(n)
	}
	for n := range s.ClusterTags {
		add(n)
	}
	for n := range s.LogCollection.Namespaces {
		add(n)
	}
	for _, k := range s.MutedKeys {
		add(clusterOf(k))
	}
	for k := range s.MutedOOMs {
		add(clusterOf(k))
	}
	for _, a := range s.DoctorAcks {
		add(a.Cluster)
	}
	out := slices.Collect(maps.Keys(seen))
	slices.Sort(out)
	return out
}

// ForgetContext drops every setting of a context and what was remembered about it.
func (s *Settings) ForgetContext(name string) {
	s.ExcludedContexts = slices.DeleteFunc(s.ExcludedContexts, func(n string) bool { return n == name })
	s.MutedKeys = slices.DeleteFunc(s.MutedKeys, func(k string) bool { return clusterOf(k) == name })
	maps.DeleteFunc(s.MutedUntil, func(k string, _ time.Time) bool { return clusterOf(k) == name })
	maps.DeleteFunc(s.MutedNotes, func(k, _ string) bool { return clusterOf(k) == name })
	maps.DeleteFunc(s.MutedOOMs, func(k string, _ time.Time) bool { return clusterOf(k) == name })
	maps.DeleteFunc(s.DoctorAcks, func(_ string, a DoctorAck) bool { return a.Cluster == name })
	delete(s.ClusterTags, name)
	delete(s.LogCollection.Namespaces, name)
	delete(s.Contexts, name)
}

// MoveContext moves the settings of context from to context to: the same cluster, now under
// another name. What to already has wins where both have one. from keeps its record (with
// MovedTo set) so the cluster is recognised if it comes back under the old name.
func (s *Settings) MoveContext(from, to string) {
	if from == to || from == "" || to == "" {
		return
	}
	if slices.Contains(s.ExcludedContexts, from) {
		s.ExcludedContexts = slices.DeleteFunc(s.ExcludedContexts, func(n string) bool { return n == from })
		if !slices.Contains(s.ExcludedContexts, to) {
			s.ExcludedContexts = append(s.ExcludedContexts, to)
		}
	}
	var muted []string
	for _, k := range s.MutedKeys {
		if clusterOf(k) == from {
			old := k
			k = renameKey(k, from, to)
			if t, ok := s.MutedUntil[old]; ok {
				delete(s.MutedUntil, old)
				if !slices.Contains(s.MutedKeys, k) {
					s.MutedUntil[k] = t
				}
			}
			if n, ok := s.MutedNotes[old]; ok {
				delete(s.MutedNotes, old)
				if !slices.Contains(s.MutedKeys, k) {
					s.MutedNotes[k] = n
				}
			}
		}
		if !slices.Contains(muted, k) {
			muted = append(muted, k)
		}
	}
	s.MutedKeys = muted
	for k, at := range s.MutedOOMs {
		if clusterOf(k) != from {
			continue
		}
		delete(s.MutedOOMs, k)
		nk := renameKey(k, from, to)
		if _, ok := s.MutedOOMs[nk]; !ok {
			s.MutedOOMs[nk] = at
		}
	}
	for k, a := range s.DoctorAcks {
		if a.Cluster != from {
			continue
		}
		delete(s.DoctorAcks, k)
		a.Cluster = to
		if nk := a.Key(); nk != "" {
			if _, ok := s.DoctorAcks[nk]; !ok {
				s.DoctorAcks[nk] = a
			}
		}
	}
	if tags := s.ClusterTags[from]; len(tags) > 0 {
		for _, t := range tags {
			if !slices.Contains(s.ClusterTags[to], t) {
				s.ClusterTags[to] = append(s.ClusterTags[to], t)
			}
		}
		delete(s.ClusterTags, from)
	}
	if ns := s.LogCollection.Namespaces[from]; len(ns) > 0 {
		for _, n := range ns {
			if !slices.Contains(s.LogCollection.Namespaces[to], n) {
				s.LogCollection.Namespaces[to] = append(s.LogCollection.Namespaces[to], n)
			}
		}
		delete(s.LogCollection.Namespaces, from)
	}
	if s.Contexts == nil {
		s.Contexts = map[string]ContextRecord{}
	}
	r := s.Contexts[from]
	r.MovedTo = to
	if r.GoneSince.IsZero() {
		r.GoneSince = time.Now()
	}
	s.Contexts[from] = r
}
