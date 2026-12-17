package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
	"github.com/dlebee/k8s-buddy/internal/monitor"
)

// newDoctorServer is a server whose latest Doctor checkup (as saved before a restart) found an
// unused claim and a pod without a controller.
func newDoctorServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()
	saved := map[string]any{"version": 1, "report": monitor.DoctorReport{
		StartedAt: now.Add(-time.Minute), FinishedAt: now, Clusters: []string{"a"},
		Findings: []monitor.Finding{
			{Cluster: "a", Check: "unused-pvc", Severity: alert.Notice, Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data", Message: "No pod mounts it."},
			{Cluster: "a", Check: "naked-pods", Severity: alert.Warning, Kind: "Pod", Namespace: "shop", Name: "web", Message: "No controller."},
		},
	}}
	b, _ := json.Marshal(saved)
	if err := os.WriteFile(filepath.Join(dir, "doctor.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	monitor.SetDataDir(dir)
	t.Cleanup(func() { monitor.SetDataDir("") })
	st, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := monitor.NewManager(st, alert.NewStore(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := New(alert.NewStore(), st, mgr)
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	return s, s.Handler()
}

func call(t *testing.T, s *Server, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = s.addr
	r.Header.Set("X-Buddy-Token", s.token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDoctorAckEndpoints(t *testing.T) {
	s, h := newDoctorServer(t)
	report := func() monitor.DoctorReport {
		var r monitor.DoctorReport
		if err := json.Unmarshal(call(t, s, h, "GET", "/api/doctor", "").Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := report(); len(r.Findings) != 2 || len(r.Acknowledged) != 0 {
		t.Fatalf("before: %+v", r)
	}
	pvc := `"cluster":"a","check":"unused-pvc","kind":"PersistentVolumeClaim","namespace":"shop","name":"data"`
	pod := `"cluster":"a","check":"naked-pods","kind":"Pod","namespace":"shop","name":"web"`

	// Refused: a finding the checkup doesn't have, a bad name, a snooze too long or negative, a long note.
	for body, want := range map[string]int{
		`{"cluster":"a","check":"unused-pvc","kind":"PersistentVolumeClaim","namespace":"shop","name":"other"}`:  http.StatusNotFound,
		`{"cluster":"a|b","check":"unused-pvc","kind":"PersistentVolumeClaim","namespace":"shop","name":"data"}`: http.StatusBadRequest,
		`{` + pvc + `,"days":400}`: http.StatusBadRequest,
		`{` + pvc + `,"days":-1}`:  http.StatusBadRequest,
		`{` + pvc + `,"note":"` + strings.Repeat("x", config.MaxDoctorAckNote+1) + `"}`: http.StatusBadRequest,
	} {
		if w := call(t, s, h, "POST", "/api/doctor/ack", body); w.Code != want {
			t.Errorf("%.60s…: %d %s", body, w.Code, w.Body)
		}
	}

	// Ignore the claim for good, with a note; snooze the pod for 7 days.
	if w := call(t, s, h, "POST", "/api/doctor/ack", `{`+pvc+`,"note":"kept for fast scale-up"}`); w.Code != http.StatusOK {
		t.Fatalf("ignore: %d %s", w.Code, w.Body)
	}
	if w := call(t, s, h, "POST", "/api/doctor/ack", `{`+pod+`,"days":7}`); w.Code != http.StatusOK {
		t.Fatalf("snooze: %d %s", w.Code, w.Body)
	}
	r := report()
	if len(r.Findings) != 0 || len(r.Acknowledged) != 2 {
		t.Fatalf("after: %+v", r)
	}
	byName := map[string]monitor.AckedFinding{}
	for _, a := range r.Acknowledged {
		byName[a.Name] = a
	}
	if a := byName["data"]; a.Ack.Note != "kept for fast scale-up" || !a.Ack.Until.IsZero() || a.Ack.At.IsZero() || !a.Found {
		t.Fatalf("ignored: %+v", a)
	}
	if u := byName["web"].Ack.Until; u.Sub(time.Now()) < 6*24*time.Hour || u.Sub(time.Now()) > 7*24*time.Hour+time.Minute {
		t.Fatalf("snoozed until %v", u)
	}
	// Counts for the buddy, the panel and get_summary leave them out.
	if d := s.doctorSummary(); d.Findings != 0 || d.Warning != 0 || d.Acknowledged != 2 {
		t.Fatalf("summary: %+v", d)
	}

	if byName["data"].State != "ignored" || byName["web"].State != "snoozed" {
		t.Fatalf("states: %q %q", byName["data"].State, byName["web"].State)
	}

	// The list on its own (the MCP list_acknowledged_findings tool), filtered by state and cluster.
	list := func(q string) []monitor.AckedFinding {
		var out struct{ Acknowledged []monitor.AckedFinding }
		w := call(t, s, h, "GET", "/api/doctor/ignored"+q, "")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return out.Acknowledged
	}
	if l := list(""); len(l) != 2 {
		t.Fatalf("all: %+v", l)
	}
	if l := list("?state=snoozed"); len(l) != 1 || l[0].Name != "web" || l[0].Ack.Until.IsZero() {
		t.Fatalf("snoozed: %+v", l)
	}
	if l := list("?state=ignored&cluster=a"); len(l) != 1 || l[0].Ack.Note != "kept for fast scale-up" {
		t.Fatalf("ignored: %+v", l)
	}
	if l := list("?cluster=b"); len(l) != 0 {
		t.Fatalf("other cluster: %+v", l)
	}
	if w := call(t, s, h, "GET", "/api/doctor/ignored?state=muted", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad state: %d", w.Code)
	}

	// Saving the Settings page (with what it loaded before) doesn't drop them.
	set := call(t, s, h, "GET", "/api/settings", "").Body.String()
	var in map[string]any
	_ = json.Unmarshal([]byte(set), &in)
	delete(in, "doctorAcks")
	b, _ := json.Marshal(in)
	if w := call(t, s, h, "PUT", "/api/settings", string(b)); w.Code != http.StatusOK {
		t.Fatalf("save settings: %d %s", w.Code, w.Body)
	}
	if n := len(s.settings.Get().DoctorAcks); n != 2 {
		t.Fatalf("settings save dropped acks: %d left", n)
	}

	// End the snooze: the pod is back, the claim stays ignored.
	if w := call(t, s, h, "POST", "/api/doctor/unack", `{`+pod+`}`); w.Code != http.StatusNoContent {
		t.Fatalf("unack: %d %s", w.Code, w.Body)
	}
	if r := report(); len(r.Findings) != 1 || r.Findings[0].Name != "web" || len(r.Acknowledged) != 1 {
		t.Fatalf("after unack: %+v", r)
	}
	if d := s.doctorSummary(); d.Findings != 1 || d.Warning != 1 || d.Acknowledged != 1 {
		t.Fatalf("summary after unack: %+v", d)
	}
}
