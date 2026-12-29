package config

import (
	"slices"
	"testing"
	"time"
)

func TestMoveContextCarriesSettingsToTheNewName(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ack := DoctorAck{Cluster: "shop", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "buddy-demo", Name: "data", At: at}
	keep := DoctorAck{Cluster: "shop-vault", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "buddy-demo", Name: "data", Note: "the new name's own", At: at}
	s := Settings{
		ExcludedContexts: []string{"shop", "web"},
		MutedKeys:        []string{"shop|pod-crash|buddy-demo/api", "web|pod-crash|buddy-demo/api"},
		MutedOOMs:        map[string]time.Time{"shop|buddy-demo|Deployment/api": at},
		DoctorAcks:       map[string]DoctorAck{ack.Key(): ack, keep.Key(): keep},
		ClusterTags:      map[string][]string{"shop": {"prod", "eastus"}, "shop-vault": {"prod"}},
		LogCollection:    LogCollection{Namespaces: map[string][]string{"shop": {"buddy-demo"}}},
		Contexts:         map[string]ContextRecord{"shop": {UIDs: []ContextUID{{"fp1", "uid-1"}}, GoneSince: at}},
	}
	s.MoveContext("shop", "shop-vault")

	if !slices.Equal(s.ExcludedContexts, []string{"web", "shop-vault"}) {
		t.Errorf("excluded: %v", s.ExcludedContexts)
	}
	if !slices.Equal(s.MutedKeys, []string{"shop-vault|pod-crash|buddy-demo/api", "web|pod-crash|buddy-demo/api"}) {
		t.Errorf("muted: %v", s.MutedKeys)
	}
	if _, ok := s.MutedOOMs["shop-vault|buddy-demo|Deployment/api"]; !ok || len(s.MutedOOMs) != 1 {
		t.Errorf("OOM mutes: %v", s.MutedOOMs)
	}
	if len(s.DoctorAcks) != 1 || s.DoctorAcks[keep.Key()].Note != "the new name's own" {
		t.Errorf("Doctor acks: what the new name has must win: %v", s.DoctorAcks)
	}
	if !slices.Equal(s.ClusterTags["shop-vault"], []string{"prod", "eastus"}) || s.ClusterTags["shop"] != nil {
		t.Errorf("tags: %v", s.ClusterTags)
	}
	if !slices.Equal(s.LogCollection.Namespaces["shop-vault"], []string{"buddy-demo"}) || s.LogCollection.Namespaces["shop"] != nil {
		t.Errorf("log namespaces: %v", s.LogCollection.Namespaces)
	}
	if r := s.Contexts["shop"]; r.MovedTo != "shop-vault" || r.UID() != "uid-1" || !r.GoneSince.Equal(at) {
		t.Errorf("the old name keeps its record, so the cluster is known if it comes back: %+v", r)
	}
	if s.HasContextSettings("shop") {
		t.Error("nothing should be left under the old name")
	}
}

func TestForgetContextDropsEverything(t *testing.T) {
	s := Settings{
		ExcludedContexts: []string{"a"},
		MutedKeys:        []string{"a|k"},
		MutedOOMs:        map[string]time.Time{"a|ns|Deployment/web": {}},
		ClusterTags:      map[string][]string{"a": {"dev"}},
		LogCollection:    LogCollection{Namespaces: map[string][]string{"a": {"buddy-demo"}}},
		Contexts:         map[string]ContextRecord{"a": {GoneSince: time.Now()}},
	}
	if !slices.Equal(s.ContextNames(), []string{"a"}) {
		t.Fatalf("names: %v", s.ContextNames())
	}
	s.ForgetContext("a")
	if s.HasContextSettings("a") || len(s.Contexts) != 0 || len(s.ContextNames()) != 0 {
		t.Fatalf("left behind: %+v", s)
	}
}

func TestContextRecordLearnKeepsNewestFirstAndCaps(t *testing.T) {
	var r ContextRecord
	if !r.Learn("fp-a", "uid-1") || r.Learn("fp-a", "uid-1") {
		t.Fatal("learning the same pair twice should report a change once")
	}
	for i := range maxContextUIDs + 3 {
		r.Learn(string(rune('b'+i)), "uid-2")
	}
	if len(r.UIDs) != maxContextUIDs || r.UID() != "uid-2" {
		t.Fatalf("uids: %+v", r.UIDs)
	}
	if r.UIDFor("fp-a") != "" {
		t.Fatal("the oldest fingerprint should have been dropped")
	}
	r.Learn("c", "uid-3")
	if r.UIDs[0] != (ContextUID{"c", "uid-3"}) || r.UIDFor("c") != "uid-3" {
		t.Fatalf("a fingerprint seen again moves to the front with its new UID: %+v", r.UIDs)
	}
}

func TestNormalizeContextsDropsEmptyRecords(t *testing.T) {
	got := normalizeContexts(map[string]ContextRecord{
		"":      {GoneSince: time.Now()},
		"empty": {},
		"bad":   {UIDs: []ContextUID{{"", "uid"}}},
		"ok":    {UIDs: []ContextUID{{"fp", "uid"}}},
	})
	if len(got) != 1 || got["ok"].UID() != "uid" {
		t.Fatalf("got %+v", got)
	}
}

func TestCloneCopiesContextsAndTags(t *testing.T) {
	s := Settings{
		Contexts:    map[string]ContextRecord{"a": {UIDs: []ContextUID{{"fp", "uid"}}}},
		ClusterTags: map[string][]string{"a": {"dev"}},
	}
	c := s.clone()
	c.Contexts["a"].UIDs[0] = ContextUID{"x", "y"}
	c.ClusterTags["a"][0] = "prod"
	if s.Contexts["a"].UIDs[0].UID != "uid" || s.ClusterTags["a"][0] != "dev" {
		t.Fatal("changing a copy changed the settings")
	}
}

func TestMutesForAPeriod(t *testing.T) {
	now := time.Now()
	s := Defaults()
	s.Mute("shop|k", now.Add(time.Hour), " fixed in the next release ")
	s.Mute("shop|old", now.Add(-time.Minute), "over")
	s.Mute("shop|good", now.Add(time.Hour), "first reason")
	s.Mute("shop|good", time.Time{}, "") // for good after all
	if !s.MuteEnded(now) {
		t.Error("one mute has ended")
	}
	s.normalize()
	if !slices.Equal(s.MutedKeys, []string{"shop|good", "shop|k"}) || len(s.MutedUntil) != 1 || s.MuteEnded(now) {
		t.Fatalf("after one ended: %v %v", s.MutedKeys, s.MutedUntil)
	}
	if len(s.MutedNotes) != 1 || s.MutedNotes["shop|k"] != "fixed in the next release" {
		t.Fatalf("notes: %v", s.MutedNotes)
	}
	s.MoveContext("shop", "store")
	if len(s.MutedNotes) != 1 || s.MutedNotes["store|k"] != "fixed in the next release" {
		t.Fatalf("the note doesn't follow the cluster: %v", s.MutedNotes)
	}
	if _, ok := s.MutedUntil["store|k"]; !ok || len(s.MutedUntil) != 1 {
		t.Fatalf("the end doesn't follow the cluster: %v", s.MutedUntil)
	}
	s.Mute("web|k", time.Time{}, "its own")
	s.MoveContext("store", "web")
	if len(s.MutedUntil) != 0 || !slices.Contains(s.MutedKeys, "web|k") || s.MutedNotes["web|k"] != "its own" {
		t.Fatalf("the mute the new name already has should win: %v %v", s.MutedKeys, s.MutedUntil)
	}
	s.Mute("web|k", now.Add(time.Hour), "x")
	s.ForgetContext("web")
	if len(s.MutedKeys) != 0 || len(s.MutedUntil) != 0 || len(s.MutedNotes) != 0 {
		t.Fatalf("left after forgetting: %v %v", s.MutedKeys, s.MutedUntil)
	}
}
