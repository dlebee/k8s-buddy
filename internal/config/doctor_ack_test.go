package config

import (
	"fmt"
	"testing"
	"time"
)

func TestDoctorAckKey(t *testing.T) {
	if k, ok := DoctorAckKey("a", "unused-pvc", "PersistentVolumeClaim", "shop", "data"); !ok || k != "a|unused-pvc|PersistentVolumeClaim|shop|data" {
		t.Fatalf("key %q %v", k, ok)
	}
	// Cluster-scoped objects have no namespace.
	if _, ok := DoctorAckKey("a", "orphaned-pv", "PersistentVolume", "", "pv-1"); !ok {
		t.Fatal("cluster-scoped finding refused")
	}
	for _, bad := range [][5]string{
		{"", "c", "K", "ns", "n"}, {"a", "", "K", "ns", "n"}, {"a", "c", "", "ns", "n"}, {"a", "c", "K", "ns", ""},
		{"a|b", "c", "K", "ns", "n"}, {"a", "c", "K", "ns", "n\nx"},
	} {
		if _, ok := DoctorAckKey(bad[0], bad[1], bad[2], bad[3], bad[4]); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func ack(cluster, name string, at, until time.Time) (string, DoctorAck) {
	a := DoctorAck{Cluster: cluster, Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: name, At: at, Until: until}
	return a.Key(), a
}

func TestNormalizeDoctorAcks(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	in := map[string]DoctorAck{}
	k1, forGood := ack("a", "data", now.Add(-time.Hour), time.Time{})
	forGood.Note = "  kept for fast scale-up  "
	in[k1] = forGood
	k2, snoozed := ack("a", "cache", now.Add(-time.Hour), now.Add(time.Hour))
	in[k2] = snoozed
	k3, ended := ack("a", "old", now.Add(-48*time.Hour), now.Add(-time.Minute))
	in[k3] = ended
	_, wrongKey := ack("a", "x", now, time.Time{})
	in["a|unused-pvc|PersistentVolumeClaim|shop|y"] = wrongKey

	out := normalizeDoctorAcks(in, now)
	if len(out) != 2 || out[k1].Note != "kept for fast scale-up" {
		t.Fatalf("got %+v", out)
	}
	if _, ok := out[k2]; !ok {
		t.Fatal("running snooze dropped")
	}
	if !snoozed.Active(now) || ended.Active(now) || !forGood.Active(now.AddDate(10, 0, 0)) {
		t.Fatal("Active")
	}

	// Over the cap, the oldest go.
	many := map[string]DoctorAck{}
	for i := range MaxDoctorAcks + 3 {
		k, a := ack("a", fmt.Sprintf("pvc-%d", i), now.Add(time.Duration(i)*time.Second), time.Time{})
		many[k] = a
	}
	out = normalizeDoctorAcks(many, now)
	if len(out) != MaxDoctorAcks {
		t.Fatalf("kept %d", len(out))
	}
	if _, ok := out[DoctorAck{Cluster: "a", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "pvc-0"}.Key()]; ok {
		t.Fatal("oldest kept over the cap")
	}
}

// Acknowledgements are kept with the settings, across a restart.
func TestDoctorAcksSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	k, a := ack("a", "data", time.Now().Truncate(time.Second), time.Time{})
	a.Note, a.By = "kept for fast scale-up", "someone"
	if err := st.Update(func(s *Settings) { s.DoctorAcks = map[string]DoctorAck{k: a} }); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := st2.Get().DoctorAcks[k]
	if got.Note != a.Note || got.By != a.By || !got.At.Equal(a.At) || !got.Until.IsZero() {
		t.Fatalf("after restart: %+v", got)
	}
	// Get hands out a copy: changing it doesn't change the store.
	st2.Get().DoctorAcks[k] = DoctorAck{}
	if st2.Get().DoctorAcks[k].Note != a.Note {
		t.Fatal("Get shares the map")
	}
}
