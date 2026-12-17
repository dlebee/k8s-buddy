package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os/user"
	"sync"
	"time"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// doctorAckReq names a Doctor finding by its parts (see config.DoctorAckKey).
type doctorAckReq struct {
	Cluster, Check, Kind, Namespace, Name string
	Note                                  string
	// Days snoozes the finding for that many days; 0 ignores it for good.
	Days int
}

// handleDoctorAck acknowledges a finding of the latest checkup: ignored for good, or snoozed for
// some days. Only what's stored here changes; nothing is sent to the cluster.
func (s *Server) handleDoctorAck(w http.ResponseWriter, r *http.Request) {
	var in doctorAckReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key, ok := config.DoctorAckKey(in.Cluster, in.Check, in.Kind, in.Namespace, in.Name)
	if !ok {
		http.Error(w, "bad finding", http.StatusBadRequest)
		return
	}
	if in.Days < 0 || in.Days > config.MaxDoctorSnoozeDays {
		http.Error(w, fmt.Sprintf("Snooze for 1 to %d days.", config.MaxDoctorSnoozeDays), http.StatusBadRequest)
		return
	}
	if len([]rune(in.Note)) > config.MaxDoctorAckNote {
		http.Error(w, fmt.Sprintf("Keep the note under %d characters.", config.MaxDoctorAckNote), http.StatusBadRequest)
		return
	}
	f, found := s.mgr.FindDoctorFinding(key)
	if !found {
		http.Error(w, "The latest checkup doesn't have this finding any more: run the Doctor again.", http.StatusNotFound)
		return
	}
	now := time.Now().Truncate(time.Second)
	a := config.DoctorAck{
		Cluster: f.Cluster, Check: f.Check, Kind: f.Kind, Namespace: f.Namespace, Name: f.Name,
		Message: f.Message, Note: in.Note, By: localUser(), At: now,
	}
	if in.Days > 0 {
		a.Until = now.AddDate(0, 0, in.Days)
	}
	full := false
	err := s.settings.Update(func(st *config.Settings) {
		if _, again := st.DoctorAcks[key]; !again && len(st.DoctorAcks) >= config.MaxDoctorAcks {
			full = true
			return
		}
		if st.DoctorAcks == nil {
			st.DoctorAcks = map[string]config.DoctorAck{}
		}
		st.DoctorAcks[key] = a
	})
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case full:
		http.Error(w, fmt.Sprintf("At most %d findings can be ignored or snoozed: un-ignore some first.", config.MaxDoctorAcks), http.StatusConflict)
	default:
		writeJSON(w, a)
	}
}

// handleDoctorUnack un-ignores a finding or ends its snooze: it shows and counts again.
func (s *Server) handleDoctorUnack(w http.ResponseWriter, r *http.Request) {
	var in doctorAckReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key, ok := config.DoctorAckKey(in.Cluster, in.Check, in.Kind, in.Namespace, in.Name)
	if !ok {
		http.Error(w, "bad finding", http.StatusBadRequest)
		return
	}
	if err := s.settings.Update(func(st *config.Settings) { delete(st.DoctorAcks, key) }); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// localUser is who is using k8s-buddy on this computer, shown as who acknowledged a finding.
var localUser = sync.OnceValue(func() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	if u.Name != "" {
		return u.Name
	}
	return u.Username
})
