package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
)

func TestMuteForAPeriod(t *testing.T) {
	s, h := newDoctorServer(t)
	s.store.Observe(alert.Alert{Key: "k", Source: "pods", Cluster: "a", Severity: alert.Warning, Title: "web keeps crashing"})
	id := s.store.List(alert.Query{})[0].ID
	for q, want := range map[string]int{"?days=0": 400, "?days=-1": 400, "?days=366": 400, "?days=x": 400} {
		if w := call(t, s, h, "POST", "/api/alerts/"+id+"/mute"+q, ""); w.Code != want {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	for _, body := range []string{`{"note":"` + strings.Repeat("x", config.MaxMuteNote+1) + `"}`, `{"note":`} {
		if w := call(t, s, h, "POST", "/api/alerts/"+id+"/mute", body); w.Code != http.StatusBadRequest {
			t.Errorf("%.20s…: %d", body, w.Code)
		}
	}
	if n := len(s.settings.Get().MutedKeys); n != 0 {
		t.Fatalf("refused, but muted %d", n)
	}
	if w := call(t, s, h, "POST", "/api/alerts/"+id+"/mute?days=7", `{"note":"fixed in the next release"}`); w.Code != http.StatusNoContent {
		t.Fatalf("mute: %d %s", w.Code, w.Body)
	}
	var list []alert.Alert
	st := s.settings.Get()
	if d := time.Until(st.MutedUntil["a|k"]); d < 6*24*time.Hour || d > 8*24*time.Hour {
		t.Fatalf("ends in %v", d)
	}

	s.store.Configure([]alert.Filter{alert.Mute(st.MutedKeys)}, 100, time.Hour, alert.Notice) // the app does this when settings change
	if err := json.Unmarshal(call(t, s, h, "GET", "/api/alerts?scope=active&muted=1", "").Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].MutedNote != "fixed in the next release" || list[0].MutedUntil.IsZero() {
		t.Fatalf("listed: %+v %v", list, err)
	}

	// The Settings page was open while the mute ended: saving it doesn't mute the alert for good.
	old, _ := json.Marshal(st)
	if err := s.settings.Update(func(x *config.Settings) { x.MutedUntil["a|k"] = time.Now().Add(-time.Second) }); err != nil {
		t.Fatal(err)
	}
	if w := call(t, s, h, "PUT", "/api/settings", string(old)); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if st := s.settings.Get(); len(st.MutedKeys) != 0 || len(st.MutedUntil) != 0 {
		t.Fatalf("muted again: %v %v", st.MutedKeys, st.MutedUntil)
	}

	// Saving keeps the end of a mute that is still on, and can unmute.
	call(t, s, h, "POST", "/api/alerts/"+id+"/mute?days=1", `{"note":"why"}`)
	st = s.settings.Get()
	st.MutedUntil, st.MutedNotes = nil, nil
	b, _ := json.Marshal(st)
	call(t, s, h, "PUT", "/api/settings", string(b))
	if st := s.settings.Get(); len(st.MutedKeys) != 1 || st.MutedUntil["a|k"].IsZero() || st.MutedNotes["a|k"] != "why" {
		t.Fatalf("saving lost the end or the reason: %v %v %v", st.MutedKeys, st.MutedUntil, st.MutedNotes)
	}
	st.MutedKeys = nil
	b, _ = json.Marshal(st)
	call(t, s, h, "PUT", "/api/settings", string(b))
	if st := s.settings.Get(); len(st.MutedKeys) != 0 || len(st.MutedUntil) != 0 {
		t.Fatalf("not unmuted: %v %v", st.MutedKeys, st.MutedUntil)
	}
}
