package monitor

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
)

func ackOf(f Finding, at, until time.Time, note string) (string, config.DoctorAck) {
	a := config.DoctorAck{Cluster: f.Cluster, Check: f.Check, Kind: f.Kind, Namespace: f.Namespace, Name: f.Name, Message: f.Message, Note: note, At: at, Until: until}
	return a.Key(), a
}

func TestSplitAcked(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	kept := Finding{Cluster: "a", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data", Severity: alert.Notice, Message: "no pod mounts it"}
	snoozed := Finding{Cluster: "a", Check: "naked-pods", Kind: "Pod", Namespace: "shop", Name: "web"}
	other := Finding{Cluster: "b", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data"}
	// The same object found by another check is a different finding: not covered by kept's ack.
	sameObjectOtherCheck := kept
	sameObjectOtherCheck.Check = "orphaned-pv"

	acks := map[string]config.DoctorAck{}
	k, a := ackOf(kept, now.Add(-2*time.Hour), time.Time{}, "kept for fast scale-up")
	acks[k] = a
	k, a = ackOf(snoozed, now.Add(-time.Hour), now.Add(24*time.Hour), "")
	acks[k] = a
	gone := Finding{Cluster: "a", Check: "leftover-pods", Kind: "Pod", Namespace: "api", Name: "old", Message: "Evicted"}
	k, a = ackOf(gone, now.Add(-3*time.Hour), time.Time{}, "")
	acks[k] = a
	excluded := Finding{Cluster: "off", Check: "naked-pods", Kind: "Pod", Namespace: "x", Name: "y"}
	k, a = ackOf(excluded, now, time.Time{}, "")
	acks[k] = a
	noExclusions := func(c string) bool { return c == "off" }

	shown, acked := splitAcked([]Finding{kept, snoozed, other, sameObjectOtherCheck}, acks, now, noExclusions)
	if len(shown) != 2 || shown[0] != other || shown[1] != sameObjectOtherCheck {
		t.Fatalf("shown: %+v", shown)
	}
	// Newest acknowledgement first; the one the checkup no longer finds is listed too.
	if len(acked) != 3 || acked[0].Name != "web" || acked[1].Name != "data" || acked[2].Name != "old" {
		t.Fatalf("acked: %+v", acked)
	}
	if !acked[1].Found || acked[1].Ack.Note != "kept for fast scale-up" || acked[1].Severity != alert.Notice {
		t.Fatalf("kept: %+v", acked[1])
	}
	if acked[2].Found || acked[2].Message != "Evicted" || acked[2].Check != "leftover-pods" {
		t.Fatalf("gone: %+v", acked[2])
	}

	// A day later the snooze is over: the finding is back on its own; the ignored one stays hidden.
	shown, acked = splitAcked([]Finding{kept, snoozed}, acks, now.Add(25*time.Hour), noExclusions)
	if len(shown) != 1 || shown[0] != snoozed || len(acked) != 2 {
		t.Fatalf("after snooze: %+v %+v", shown, acked)
	}
}

func TestDoctorReportLeavesAcknowledgedOut(t *testing.T) {
	st, err := config.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, alert.NewStore(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	kept := Finding{Cluster: "a", Check: "unused-pvc", Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data", Severity: alert.Warning}
	web := Finding{Cluster: "a", Check: "naked-pods", Kind: "Pod", Namespace: "shop", Name: "web", Severity: alert.Warning}
	m.doc.done = DoctorReport{StartedAt: now, FinishedAt: now, Clusters: []string{"a"}, Findings: []Finding{kept, web}}
	m.doc.report = m.doc.done

	key, a := ackOf(kept, now, time.Time{}, "kept for fast scale-up")
	if err := st.Update(func(s *config.Settings) { s.DoctorAcks = map[string]config.DoctorAck{key: a} }); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]DoctorReport{"report": m.DoctorReport(), "last": m.LastDoctor()} {
		if len(r.Findings) != 1 || r.Findings[0].Name != "web" || len(r.Acknowledged) != 1 || !r.Acknowledged[0].Found {
			t.Fatalf("%s: %+v / %+v", name, r.Findings, r.Acknowledged)
		}
	}
	// The latest checkup still has it, acknowledged or not.
	if f, ok := m.FindDoctorFinding(key); !ok || f.Name != "data" {
		t.Fatal("FindDoctorFinding")
	}

	// While a new checkup runs, the acknowledged one still shows as found in the last one.
	m.doc.report = DoctorReport{Running: true, StartedAt: now}
	if r := m.DoctorReport(); len(r.Acknowledged) != 1 || !r.Acknowledged[0].Found {
		t.Fatalf("running: %+v", r.Acknowledged)
	}

	// Excluding the cluster hides the acknowledgement too.
	if err := st.Update(func(s *config.Settings) { s.ExcludedContexts = []string{"a"} }); err != nil {
		t.Fatal(err)
	}
	m.doc.report = m.doc.done
	if r := m.DoctorReport(); len(r.Acknowledged) != 1 {
		t.Fatalf("found ones stay with their finding: %+v", r.Acknowledged)
	}
}

func TestExpireDoctorSnoozes(t *testing.T) {
	st, err := config.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, alert.NewStore(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	f := Finding{Cluster: "a", Check: "naked-pods", Kind: "Pod", Namespace: "shop", Name: "web"}
	key, a := ackOf(f, now, now.Add(time.Hour), "")
	if err := st.Update(func(s *config.Settings) { s.DoctorAcks = map[string]config.DoctorAck{key: a} }); err != nil {
		t.Fatal(err)
	}
	changed := 0
	st.OnChange(func(config.Settings) { changed++ })
	m.expireDoctorSnoozes(now)
	if changed != 0 {
		t.Fatal("rewrote settings with nothing to expire")
	}
	m.expireDoctorSnoozes(now.Add(2 * time.Hour))
	if changed != 1 {
		t.Fatal("no settings change when a snooze ended")
	}
}
