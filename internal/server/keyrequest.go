package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// The MCP key request lets an app on this computer ask for the MCP key instead of the user pasting
// it: POST /mcp/key-request on the MCP server, {"app": "<its name>"}. k8s-buddy asks the user
// ("<app> is asking for the MCP key…", Allow / Deny) and answers only after they choose:
//
//   - Allow: 200 {"key": "<the current key>"}, and the app is listed in Settings → MCP.
//   - Deny, or no answer within keyRequestWait: 403. A few in a row pause requests for a while.
//
// The request needs no key, so it is guarded differently from the tools: it must be addressed to
// 127.0.0.1 by name, come from a program rather than a web page (no Origin header, and a JSON body,
// which a page on another site can't send without a preflight that is never answered), and only
// one may wait at a time. Nothing is returned without the user's click.

const (
	keyRequestWait   = 2 * time.Minute
	keyRequestDenied = 3                // denials (or timeouts) in a row before the pause
	keyRequestPause  = 10 * time.Minute // how long requests are refused after that
	keyRequestAppMax = 60               // characters in the app's name
)

// KeyRequest is a request waiting for the user, as the overview page shows it.
type KeyRequest struct {
	ID  string `json:"id"`
	App string `json:"app"`
}

type keyRequests struct {
	mu          sync.Mutex
	pending     *keyRequest
	denials     int
	pausedUntil time.Time
}

type keyRequest struct {
	KeyRequest
	native bool      // asked in a native dialog rather than on the page
	answer chan bool // receives the user's choice once
	once   sync.Once
}

func (k *keyRequest) give(allow bool) { k.once.Do(func() { k.answer <- allow }) }

// keyRequestForPage is the waiting request for the overview page to ask about, when there's no
// native app to ask in.
func (s *Server) keyRequestForPage() *KeyRequest {
	s.keys.mu.Lock()
	defer s.keys.mu.Unlock()
	if p := s.keys.pending; p != nil && !p.native {
		r := p.KeyRequest
		return &r
	}
	return nil
}

// answerKeyRequest records the page's answer (POST /api/mcp/key-request/{id}).
func (s *Server) answerKeyRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Allow bool `json:"allow"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.keys.mu.Lock()
	p := s.keys.pending
	s.keys.mu.Unlock()
	if p == nil || p.ID != r.PathValue("id") {
		http.Error(w, "that request is no longer waiting", http.StatusNotFound)
		return
	}
	p.give(in.Allow)
	w.WriteHeader(http.StatusNoContent)
}

// keyRequestApp checks the name an app sent: shown to the user as is, so it must be short plain text.
func keyRequestApp(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > keyRequestAppMax {
		return "", false
	}
	for _, c := range name {
		if !unicode.IsPrint(c) {
			return "", false
		}
	}
	return name, true
}

// keyRequestGuard admits a key request only from a program on this computer: addressed to
// 127.0.0.1 or localhost by name with the MCP port, without an Origin header (browsers always
// send one on a POST), as a JSON POST.
func keyRequestGuard(port int, next http.Handler) http.Handler {
	p := strconv.Itoa(port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != "127.0.0.1:"+p && r.Host != "localhost:"+p {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "web pages can't ask for the key", http.StatusForbidden)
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

func (m *mcpServer) keyRequest(w http.ResponseWriter, r *http.Request) {
	s := m.s
	if st := s.settings.Get().MCP; !st.Enabled || !config.ValidMCPKey(st.Key) {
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
	app, ok := keyRequestApp(in.App)
	if !ok {
		http.Error(w, "\"app\" must be your app's name: 1 to 60 printable characters", http.StatusBadRequest)
		return
	}

	k := &s.keys
	k.mu.Lock()
	if wait := time.Until(k.pausedUntil); wait > 0 {
		k.mu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "too many requests were turned down: try again later", http.StatusTooManyRequests)
		return
	}
	if k.pending != nil {
		k.mu.Unlock()
		http.Error(w, "another app's request is waiting for an answer: try again in a moment", http.StatusConflict)
		return
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	req := &keyRequest{KeyRequest: KeyRequest{ID: hex.EncodeToString(b[:]), App: app}, answer: make(chan bool, 1)}
	asker, native := s.actions.(KeyAsker)
	req.native = native
	k.pending = req
	k.mu.Unlock()

	if native {
		asker.AskMCPKey(req.ID, app, req.give)
	} else {
		s.touch() // the overview page asks
	}
	ctx, cancel := context.WithTimeout(r.Context(), keyRequestWait)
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
		if k.denials++; k.denials >= keyRequestDenied {
			k.denials, k.pausedUntil = 0, time.Now().Add(keyRequestPause)
		}
	}
	k.mu.Unlock()
	if !answered {
		if native {
			asker.DismissMCPKey(req.ID)
		}
	}
	if !native {
		s.touch() // the page takes its question away
	}

	if !allow {
		http.Error(w, "the request for the MCP key was turned down", http.StatusForbidden)
		return
	}
	var key string
	_ = s.settings.Update(func(st *config.Settings) {
		if !st.MCP.Enabled || !config.ValidMCPKey(st.MCP.Key) {
			return // turned off while the user was being asked
		}
		key = st.MCP.Key
		st.MCP.Grants = append(st.MCP.Grants, config.MCPGrant{App: app, At: time.Now().UTC()})
		if n := len(st.MCP.Grants); n > 50 {
			st.MCP.Grants = st.MCP.Grants[n-50:]
		}
	})
	if key == "" {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]string{"key": key})
}

// touch tells the pages something changed, so they fetch the summary (and its key request) again.
func (s *Server) touch() {
	if s.store != nil {
		s.store.Touch()
	}
}
