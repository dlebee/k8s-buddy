package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/config"
)

// fakeAsker stands in for the Mac app's dialog: it answers each question as told, or not at all.
type fakeAsker struct {
	mu        sync.Mutex
	asked     []string // app names, in order
	dismissed []string // request ids taken away unanswered
	reply     func(app string, answer func(bool))
}

func (f *fakeAsker) ShowOverview(string) {}
func (f *fakeAsker) TogglePanel()        {}
func (f *fakeAsker) HidePanel()          {}
func (f *fakeAsker) AskMCPKey(id, app string, answer func(bool)) {
	f.mu.Lock()
	f.asked = append(f.asked, app)
	reply := f.reply
	f.mu.Unlock()
	if reply != nil {
		go reply(app, answer)
	}
}
func (f *fakeAsker) DismissMCPKey(id string) {
	f.mu.Lock()
	f.dismissed = append(f.dismissed, id)
	f.mu.Unlock()
}

func keyURL(mcpURL string) string { return mcpURL + "/key-request" }

// askKey posts a key request and returns the status and body.
func askKey(t *testing.T, ctx context.Context, url, body string, hdr ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestKeyRequestGuard(t *testing.T) {
	s, u := startMCP(t)
	asker := &fakeAsker{reply: func(_ string, answer func(bool)) { answer(true) }}
	s.SetActions(asker)
	ctx := context.Background()
	url := keyURL(u)
	port := strings.TrimPrefix(u[strings.LastIndex(u, ":"):], ":")
	port = strings.TrimSuffix(port, "/mcp")
	cases := []struct {
		name string
		code int
		body string
		hdr  []string
	}{
		{"a web page (Origin)", http.StatusForbidden, `{"app":"web"}`, []string{"Origin", "http://127.0.0.1:" + port}},
		{"another site", http.StatusForbidden, `{"app":"web"}`, []string{"Origin", "https://shop.example.com"}},
		{"a DNS name of its own", http.StatusForbidden, `{"app":"web"}`, []string{"Host", "buddy.test:" + port}},
		{"not JSON", http.StatusUnsupportedMediaType, `{"app":"web"}`, []string{"Content-Type", "text/plain"}},
		{"no name", http.StatusBadRequest, `{"app":"  "}`, nil},
		{"a name too long", http.StatusBadRequest, `{"app":"` + strings.Repeat("a", 61) + `"}`, nil},
		{"a control character", http.StatusBadRequest, `{"app":"shop\u0007"}`, nil},
		{"not JSON at all", http.StatusBadRequest, `app=web`, nil},
	}
	for _, c := range cases {
		if code, body := askKey(t, ctx, url, c.body, c.hdr...); code != c.code || strings.Contains(body, testMCPKey) {
			t.Errorf("%s: got %d %q, want %d", c.name, code, body, c.code)
		}
	}
	if len(asker.asked) != 0 {
		t.Errorf("refused requests reached the user: %v", asker.asked)
	}
	resp, err := http.Get(url)
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %v %v", resp.StatusCode, err)
	}
}

func TestKeyRequestAllowAndDeny(t *testing.T) {
	s, u := startMCP(t)
	allow := true
	asker := &fakeAsker{reply: func(_ string, answer func(bool)) { answer(allow) }}
	s.SetActions(asker)
	ctx := context.Background()

	code, body := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`)
	var got struct{ Key string }
	if code != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || got.Key != testMCPKey {
		t.Fatalf("allowed: %d %q", code, body)
	}
	if g := s.settings.Get().MCP.Grants; len(g) != 1 || g[0].App != "Shop Helper" || g[0].At.IsZero() {
		t.Errorf("grant not recorded: %+v", g)
	}

	allow = false
	for i := 1; i <= keyRequestDenied; i++ {
		if code, body := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`); code != http.StatusForbidden || strings.Contains(body, testMCPKey) {
			t.Fatalf("denial %d: %d %q", i, code, body)
		}
	}
	// After a few denials in a row, requests are refused without asking.
	n := len(asker.asked)
	if code, _ := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`); code != http.StatusTooManyRequests {
		t.Errorf("after %d denials: %d", keyRequestDenied, code)
	}
	if len(asker.asked) != n {
		t.Error("a paused request still asked the user")
	}
	if g := s.settings.Get().MCP.Grants; len(g) != 1 {
		t.Errorf("denials changed the grants: %+v", g)
	}
}

func TestKeyRequestOneAtATime(t *testing.T) {
	s, u := startMCP(t)
	release := make(chan func(bool), 1)
	s.SetActions(&fakeAsker{reply: func(_ string, answer func(bool)) { release <- answer }})
	ctx := context.Background()
	first := make(chan int, 1)
	go func() { code, _ := askKey(t, ctx, keyURL(u), `{"app":"a"}`); first <- code }()
	answer := <-release // the first request is waiting for the user
	if code, _ := askKey(t, ctx, keyURL(u), `{"app":"b"}`); code != http.StatusConflict {
		t.Errorf("second while one waits: %d", code)
	}
	answer(true)
	if code := <-first; code != http.StatusOK {
		t.Errorf("first: %d", code)
	}
}

func TestKeyRequestAppGivesUp(t *testing.T) {
	s, u := startMCP(t)
	asker := &fakeAsker{} // never answers
	s.SetActions(asker)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if code, _ := askKey(t, ctx, keyURL(u), `{"app":"a"}`); code != 0 {
		t.Fatalf("expected the client to give up, got %d", code)
	}
	// The question is taken away, the next request may ask, and giving up isn't a denial.
	deadline := time.Now().Add(2 * time.Second)
	for {
		asker.mu.Lock()
		n := len(asker.dismissed)
		asker.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(asker.dismissed) != 1 {
		t.Fatalf("question not taken away: %v", asker.dismissed)
	}
	s.keys.mu.Lock()
	pending, denials := s.keys.pending, s.keys.denials
	s.keys.mu.Unlock()
	if pending != nil || denials != 0 {
		t.Errorf("pending %v, denials %d", pending, denials)
	}
}

func TestKeyRequestOnThePage(t *testing.T) {
	s, u := startMCP(t) // no native app: the overview page asks
	h := s.Handler()
	done := make(chan string, 1)
	go func() { _, body := askKey(t, context.Background(), keyURL(u), `{"app":"Shop Helper"}`); done <- body }()
	var kr *KeyRequest
	for deadline := time.Now().Add(2 * time.Second); kr == nil && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		kr = s.keyRequestForPage()
	}
	if kr == nil || kr.App != "Shop Helper" {
		t.Fatalf("the page has nothing to ask: %+v", kr)
	}
	answer := func(id, body, token string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/mcp/key-request/"+id, strings.NewReader(body))
		r.Host = s.addr
		r.Header.Set("X-Buddy-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := answer(kr.ID, `{"allow":true}`, "wrong"); c != http.StatusForbidden {
		t.Errorf("answer without the app's token: %d", c)
	}
	if c := answer("nope", `{"allow":true}`, s.token); c != http.StatusNotFound {
		t.Errorf("answer to another request: %d", c)
	}
	if c := answer(kr.ID, `{"allow":true}`, s.token); c != http.StatusNoContent {
		t.Errorf("answer: %d", c)
	}
	if body := <-done; !strings.Contains(body, testMCPKey) {
		t.Errorf("allowed on the page, got %q", body)
	}
	if s.keyRequestForPage() != nil {
		t.Error("still asking after the answer")
	}
}

func TestKeyRequestOffAndNewKey(t *testing.T) {
	s, u := startMCP(t)
	s.SetActions(&fakeAsker{reply: func(_ string, answer func(bool)) { answer(true) }})
	if code, _ := askKey(t, context.Background(), keyURL(u), `{"app":"a"}`); code != http.StatusOK {
		t.Fatalf("allowed: %d", code)
	}
	// Saving Settings with the same key keeps the grants; a new key revokes them.
	h := s.Handler()
	put := func(st config.Settings) {
		b, _ := json.Marshal(st)
		r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(string(b)))
		r.Host = s.addr
		r.Header.Set("X-Buddy-Token", s.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK && w.Code != http.StatusNoContent {
			t.Fatalf("PUT settings: %d %s", w.Code, w.Body)
		}
	}
	st := s.settings.Get()
	st.MCP.Grants = nil // a page doesn't send them back
	put(st)
	if len(s.settings.Get().MCP.Grants) != 1 {
		t.Error("saving Settings lost the grants")
	}
	st.MCP.Key = "another-key-0123456789"
	put(st)
	if g := s.settings.Get().MCP.Grants; len(g) != 0 {
		t.Errorf("a new key kept the grants: %+v", g)
	}
	// With the MCP server off, there's nothing to ask.
	st.MCP.Enabled = false
	put(st)
	if _, err := http.Post(keyURL(u), "application/json", strings.NewReader(`{"app":"a"}`)); err == nil {
		t.Error("the MCP server still answers when off")
	}
}
