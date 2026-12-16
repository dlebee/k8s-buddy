package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dlebee/k8s-buddy/internal/alert"
	"github.com/dlebee/k8s-buddy/internal/config"
)

// Pairing lets an app on this computer get its own MCP key, with the user's OK: POST /mcp/pair on
// the MCP server, {"app": "<its name>"}. k8s-buddy asks the user ("Pair <app>? …", Allow / Deny)
// and answers only after they choose:
//
//   - Allow: 200 {"key": "<a new key for this app>", "app": "<name>"}. The MCP endpoint accepts it
//     like the manual key (same read-only tools) until the user unpairs the app in Settings → MCP.
//     Only a hash of it is kept, so it's shown this once.
//   - Deny, or no answer within pairWait: 403. A few in a row pause pairing for a while.
//
// The request needs no key, so it is guarded differently from the tools: it must be addressed to
// 127.0.0.1 by name, come from a program rather than a web page (no Origin header, and a JSON body,
// which a page on another site can't send without a preflight that is never answered), and only
// one may wait at a time. Nothing is handed out without the user's click.

const (
	pairWait   = 2 * time.Minute
	pairDenied = 3                // denials (or timeouts) in a row before the pause
	pairPause  = 10 * time.Minute // how long requests are refused after that
	pairAppMax = 60               // characters in the app's name
)

// PairRequest is a request waiting for the user, as the overview page shows it.
type PairRequest struct {
	ID        string    `json:"id"`
	App       string    `json:"app"`
	ExpiresAt time.Time `json:"expiresAt"` // when it's turned down unless answered
}

type pairRequests struct {
	mu          sync.Mutex
	pending     *pairRequest
	denials     int
	pausedUntil time.Time
}

type pairRequest struct {
	PairRequest
	answer chan bool // receives the user's choice once
	once   sync.Once
}

func (k *pairRequest) give(allow bool) { k.once.Do(func() { k.answer <- allow }) }

// pairRequestForPage is the waiting request, which the pages list with the other notifications
// ("Needs a look", Alerts, the panel, the counts) to approve or deny.
func (s *Server) pairRequestForPage() *PairRequest {
	s.pairs.mu.Lock()
	defer s.pairs.mu.Unlock()
	if p := s.pairs.pending; p != nil {
		r := p.PairRequest
		return &r
	}
	return nil
}

// answerPairRequest records the page's answer (POST /api/mcp/pair-request/{id}).
func (s *Server) answerPairRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Allow bool `json:"allow"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.pairs.mu.Lock()
	p := s.pairs.pending
	s.pairs.mu.Unlock()
	if p == nil || p.ID != r.PathValue("id") {
		http.Error(w, "that request is no longer waiting", http.StatusNotFound)
		return
	}
	p.give(in.Allow)
	w.WriteHeader(http.StatusNoContent)
}

// pairApp checks the name an app sent: shown to the user as is, so it must be short plain text.
func pairApp(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > pairAppMax {
		return "", false
	}
	for _, c := range name {
		if !unicode.IsPrint(c) {
			return "", false
		}
	}
	return name, true
}

// pairGuard admits a key request only from a program on this computer: addressed to
// 127.0.0.1 or localhost by name with the MCP port, without an Origin header (browsers always
// send one on a POST), as a JSON POST.
func pairGuard(port int, next http.Handler) http.Handler {
	p := strconv.Itoa(port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != "127.0.0.1:"+p && r.Host != "localhost:"+p {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "web pages can't pair", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			http.Error(w, "send a JSON body: {\"app\": \"<your app's name>\"}", http.StatusUnsupportedMediaType)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *mcpServer) pair(w http.ResponseWriter, r *http.Request) {
	s := m.s
	if !s.settings.Get().MCP.Enabled {
		http.NotFound(w, r)
		return
	}
	var in struct {
		App string `json:"app"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		http.Error(w, "send a JSON body: {\"app\": \"<your app's name>\"}", http.StatusBadRequest)
		return
	}
	app, ok := pairApp(in.App)
	if !ok {
		http.Error(w, "\"app\" must be your app's name: 1 to 60 printable characters", http.StatusBadRequest)
		return
	}

	k := &s.pairs
	k.mu.Lock()
	if wait := time.Until(k.pausedUntil); wait > 0 {
		k.mu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "pairing was turned down too many times: try again later", http.StatusTooManyRequests)
		return
	}
	if k.pending != nil {
		k.mu.Unlock()
		http.Error(w, "another app is waiting to pair: try again in a moment", http.StatusConflict)
		return
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	req := &pairRequest{PairRequest: PairRequest{ID: hex.EncodeToString(b[:]), App: app, ExpiresAt: time.Now().Add(pairWait).UTC()}, answer: make(chan bool, 1)}
	k.pending = req
	k.mu.Unlock()

	s.touch() // the pages show the request with the other notifications
	ctx, cancel := context.WithTimeout(r.Context(), pairWait)
	defer cancel()
	var allow, answered bool
	select {
	case allow = <-req.answer:
		answered = true
	case <-ctx.Done():
	}

	k.mu.Lock()
	k.pending = nil
	gaveUp := !answered && r.Context().Err() != nil // the app stopped waiting: not a denial
	switch {
	case allow:
		k.denials = 0
	case !gaveUp:
		if k.denials++; k.denials >= pairDenied {
			k.denials, k.pausedUntil = 0, time.Now().Add(pairPause)
		}
	}
	k.mu.Unlock()
	s.touch() // answered or not, it leaves the pages' notifications

	if !allow {
		http.Error(w, "pairing was turned down", http.StatusForbidden)
		return
	}
	key := pairKey()
	var paired bool
	_ = s.settings.Update(func(st *config.Settings) {
		if !st.MCP.Enabled {
			return // turned off while the user was being asked
		}
		var b [8]byte
		_, _ = rand.Read(b[:])
		st.MCP.Pairs = append(st.MCP.Pairs, config.MCPPair{ID: hex.EncodeToString(b[:]), App: app, KeyHash: keyHash(key), PairedAt: time.Now().UTC()})
		paired = true
	})
	if !paired {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]string{"key": key, "app": app})
}

// pairKey makes a paired app's key: 32 random bytes, hex, after a prefix that tells it apart from
// the manual key when someone sees one.
func pairKey() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // no randomness: nothing safe to do
	}
	return "kbp_" + hex.EncodeToString(b[:])
}

func keyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// pairedApp returns the paired app whose key this is, if any. Comparing hashes in constant time
// keeps the check's timing from saying anything about the keys.
func pairedApp(pairs []config.MCPPair, key string) (config.MCPPair, bool) {
	got := sha256.Sum256([]byte(key))
	for _, p := range pairs {
		want, err := hex.DecodeString(p.KeyHash)
		if err == nil && len(want) == len(got) && subtle.ConstantTimeCompare(got[:], want) == 1 {
			return p, true
		}
	}
	return config.MCPPair{}, false
}

// pairUsed records when a paired app last used its key, at most once a minute (it's shown in
// Settings, and writing the settings file on every request isn't worth it).
func (s *Server) pairUsed(id string) {
	now := time.Now().UTC()
	for _, p := range s.settings.Get().MCP.Pairs {
		if p.ID == id && now.Sub(p.LastUsed) < time.Minute {
			return
		}
	}
	_ = s.settings.Update(func(st *config.Settings) {
		for i := range st.MCP.Pairs {
			if st.MCP.Pairs[i].ID == id {
				st.MCP.Pairs[i].LastUsed = now
			}
		}
	})
}

// unpair removes a paired app and with it its key (DELETE /api/mcp/pairs/{id}).
func (s *Server) unpair(w http.ResponseWriter, r *http.Request) {
	id, found := r.PathValue("id"), false
	if err := s.settings.Update(func(st *config.Settings) {
		for i, p := range st.MCP.Pairs {
			if p.ID == id {
				st.MCP.Pairs = append(st.MCP.Pairs[:i:i], st.MCP.Pairs[i+1:]...)
				found = true
				return
			}
		}
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "that app isn't paired", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// touch tells the pages something changed, so they fetch the summary (and its key request) again.
func (s *Server) touch() {
	if s.store != nil {
		s.store.Touch()
	}
}

// alertSummary is the alert counts, with a waiting pairing request counted as one more thing that
// needs a look, so it shows in the same counts (sidebar, panel, buddy, menu bar) as the alerts.
func (s *Server) alertSummary() alert.Summary {
	var sum alert.Summary
	if s.store != nil {
		sum = s.store.Summary()
	}
	if s.PairPending() {
		sum.Pending++
		sum.Nudgeable++
	}
	return sum
}

// PairPending reports whether an app is waiting for the user to approve or deny pairing.
func (s *Server) PairPending() bool {
	s.pairs.mu.Lock()
	defer s.pairs.mu.Unlock()
	return s.pairs.pending != nil
}
