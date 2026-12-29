package monitor

import (
	"cmp"
	"slices"
	"time"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// AckedFinding is a Doctor finding the user acknowledged (Settings.DoctorAcks): ignored for good,
// or snoozed until Ack.Until. It no longer shows with the findings or counts anywhere.
type AckedFinding struct {
	Finding
	Ack config.DoctorAck `json:"ack"`
	// Found is false when the latest checkup no longer finds it (the object is gone or fixed);
	// the finding's fields then come from the acknowledgement.
	Found bool `json:"found"`
	// State is "ignored" (for good) or "snoozed" (until Ack.Until).
	State string `json:"state"`
}

// ackState is how a finding was acknowledged: "ignored" or "snoozed".
func ackState(a config.DoctorAck) string {
	if a.Until.IsZero() {
		return "ignored"
	}
	return "snoozed"
}

// AckKey is the Settings.DoctorAcks key of the finding (false when it can't be acknowledged).
func (f Finding) AckKey() (string, bool) {
	return config.DoctorAckKey(f.Cluster, f.Check, f.Kind, f.Namespace, f.Name)
}

// splitAcked takes the acknowledged findings out of findings. Every acknowledgement still in
// effect at now is listed, newest first, also when the latest checkup no longer finds it, so it
// can be reviewed and removed. Clusters the user excluded are left out.
func splitAcked(findings []Finding, acks map[string]config.DoctorAck, now time.Time, excluded func(string) bool) ([]Finding, []AckedFinding) {
	shown := make([]Finding, 0, len(findings))
	acked := []AckedFinding{}
	seen := map[string]bool{}
	for _, f := range findings {
		k, ok := f.AckKey()
		a, has := acks[k]
		if !ok || !has || !a.Active(now) {
			shown = append(shown, f)
			continue
		}
		seen[k] = true
		acked = append(acked, AckedFinding{Finding: f, Ack: a, Found: true, State: ackState(a)})
	}
	for k, a := range acks {
		if seen[k] || !a.Active(now) || excluded(a.Cluster) {
			continue
		}
		acked = append(acked, AckedFinding{Finding: Finding{Cluster: a.Cluster, Check: a.Check, Kind: a.Kind, Namespace: a.Namespace, Name: a.Name, Message: a.Message}, Ack: a, State: ackState(a)})
	}
	slices.SortFunc(acked, func(x, y AckedFinding) int {
		return cmp.Or(y.Ack.At.Compare(x.Ack.At), cmp.Compare(x.Ack.Key(), y.Ack.Key()))
	})
	return shown, acked
}

// withAcks moves the acknowledged findings of r to r.Acknowledged. While a checkup runs, r has no
// findings yet: the acknowledged ones are matched against last, the latest finished checkup.
func (m *Manager) withAcks(r DoctorReport, last []Finding) DoctorReport {
	s := m.settings.Get()
	now := time.Now()
	r.Findings, r.Acknowledged = splitAcked(r.Findings, s.DoctorAcks, now, s.IsExcluded)
	if r.Running {
		_, r.Acknowledged = splitAcked(last, s.DoctorAcks, now, s.IsExcluded)
	}
	return r
}

// FindDoctorFinding is the finding of the latest checkup with this acknowledgement key, if any
// (acknowledged or not).
func (m *Manager) FindDoctorFinding(key string) (Finding, bool) {
	m.doc.mu.Lock()
	defer m.doc.mu.Unlock()
	for _, f := range m.doc.done.Findings {
		if k, ok := f.AckKey(); ok && k == key {
			return f, true
		}
	}
	return Finding{}, false
}

// endSnoozes drops Doctor snoozes and alert mutes that ended from the settings. The change is what
// brings them back everywhere: the buddy, the panel and the Doctor recount when settings change.
func (m *Manager) endSnoozes(now time.Time) {
	s := m.settings.Get()
	ended := s.MuteEnded(now)
	for _, a := range s.DoctorAcks {
		ended = ended || !a.Active(now)
	}
	if !ended {
		return
	}
	if err := m.settings.Update(func(*config.Settings) {}); err != nil { // normalize drops them
		m.log.Warn("end snoozes and mutes", "err", err)
	}
}

// AcknowledgedFindings lists the ignored and snoozed findings, newest first, in the given clusters
// (all when empty) and of the given state ("ignored", "snoozed"; both when empty).
func (m *Manager) AcknowledgedFindings(clusters []string, state string) []AckedFinding {
	list := m.DoctorReport().Acknowledged
	return slices.DeleteFunc(list, func(a AckedFinding) bool {
		return (len(clusters) > 0 && !slices.Contains(clusters, a.Cluster)) || (state != "" && a.State != state)
	})
}
