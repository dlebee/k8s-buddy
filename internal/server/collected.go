package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dlebee/k8s-buddy/internal/logstore"
	"github.com/dlebee/k8s-buddy/internal/monitor"
)

// Collected logs: what local log collection (Settings → Log collection) stored on this computer.
// The read routes are also MCP tools; deleting everything is for the app's own page only.

// maxCollectedText caps one line in an answer, so a few huge lines don't crowd out the rest.
const maxCollectedText = 4 << 10

func (s *Server) logStore() *logstore.Store {
	if s.logs != nil {
		return s.logs
	}
	if s.mgr == nil {
		return nil
	}
	return s.mgr.LogStore()
}

// parseWhen reads a time: RFC 3339 ("2026-01-02T15:04:05Z"), or how long ago ("90m", "6h", "2d").
func parseWhen(v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t, nil
	}
	if n, ok := strings.CutSuffix(v, "d"); ok {
		if d, err := strconv.Atoi(n); err == nil && d >= 0 {
			return now.Add(-time.Duration(d) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%q is neither a time like 2026-01-02T15:04:05Z nor a duration like 30m, 6h or 2d", v)
}

func collectedQuery(r *http.Request) (logstore.Query, error) {
	q := r.URL.Query()
	now := time.Now()
	since, err := parseWhen(q.Get("since"), now)
	if err != nil {
		return logstore.Query{}, fmt.Errorf("since: %w", err)
	}
	until, err := parseWhen(q.Get("until"), now)
	if err != nil {
		return logstore.Query{}, fmt.Errorf("until: %w", err)
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	return logstore.Query{Cluster: q.Get("cluster"), Namespace: q.Get("namespace"), Pod: q.Get("pod"),
		Container: q.Get("container"), Text: q.Get("q"), Since: since, Until: until, Limit: limit}, nil
}

func (s *Server) collectedRoutes(mux *http.ServeMux) {
	unavailable := func(w http.ResponseWriter) {
		http.Error(w, "Collected logs aren't available: their local file couldn't be opened.", http.StatusServiceUnavailable)
	}
	mux.HandleFunc("GET /api/collected-logs", func(w http.ResponseWriter, r *http.Request) {
		st := s.logStore()
		if st == nil {
			unavailable(w)
			return
		}
		q, err := collectedQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lines, more, err := st.Search(r.Context(), q)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for i := range lines {
			if t := lines[i].Text; len(t) > maxCollectedText {
				lines[i].Text = strings.ToValidUTF8(t[:maxCollectedText], "") + " …[cut]"
			}
		}
		out := map[string]any{"collecting": s.settings.Get().LogCollection.Enabled, "lines": lines, "more": more}
		if more {
			out["moreHint"] = "Older lines match too: pass until set to the last (oldest) line's time, or narrow the search."
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/collected-logs/containers", func(w http.ResponseWriter, r *http.Request) {
		st := s.logStore()
		if st == nil {
			unavailable(w)
			return
		}
		q := r.URL.Query()
		list, err := st.Streams(r.Context(), logstore.Query{Cluster: q.Get("cluster"), Namespace: q.Get("namespace"), Pod: q.Get("pod"), Container: q.Get("container")})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// Say which pods are gone and how often live containers restarted: earlier runs and
		// deleted pods are what collected logs are for. Unknown while a cluster isn't connected.
		type container struct {
			logstore.Stream
			Gone     *bool  `json:"gone,omitempty"`
			Restarts *int32 `json:"restarts,omitempty"`
		}
		out := make([]container, len(list))
		live := map[[2]string]map[string]monitor.LivePod{}
		for i, c := range list {
			out[i].Stream = c
			if s.mgr == nil {
				continue
			}
			k := [2]string{c.Cluster, c.Namespace}
			pods, seen := live[k]
			if !seen {
				var ok bool
				if pods, ok = s.mgr.LivePods(c.Cluster, c.Namespace); !ok {
					pods = nil
				}
				live[k] = pods
			}
			if pods == nil {
				continue
			}
			p, alive := pods[c.Pod]
			gone := !alive
			out[i].Gone = &gone
			if r, ok := p.Restarts[c.Container]; ok && alive {
				out[i].Restarts = &r
			}
		}
		lc := s.settings.Get().LogCollection
		writeJSON(w, map[string]any{"collecting": lc.Enabled, "retentionDays": lc.RetentionDays, "containers": out})
	})
	// The namespaces with pods in a cluster, for Settings → Log collection.
	mux.HandleFunc("GET /api/collected-logs/namespaces", func(w http.ResponseWriter, r *http.Request) {
		if s.mgr == nil {
			writeJSON(w, map[string]any{"namespaces": []any{}})
			return
		}
		list, err := s.mgr.PodNamespaces(r.URL.Query().Get("cluster"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"namespaces": list})
	})
	mux.HandleFunc("GET /api/collected-logs/stats", func(w http.ResponseWriter, r *http.Request) {
		st := s.logStore()
		if st == nil {
			writeJSON(w, map[string]any{"available": false})
			return
		}
		bytes, oldest, err := st.Stats()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"available": true, "bytes": bytes, "oldest": oldest})
	})
	mux.HandleFunc("POST /api/collected-logs/prune", func(w http.ResponseWriter, r *http.Request) {
		st := s.logStore()
		if st == nil {
			unavailable(w)
			return
		}
		if err := st.PruneAll(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
