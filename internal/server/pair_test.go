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
)

// fakeUser stands in for the user looking at the pages: it answers each waiting pairing request as
// told (reply), or not at all, and records which apps it saw asking.
type fakeUser struct {
	mu    sync.Mutex
	asked []string
	reply func(app string, answer func(bool))
}

func watchPairs(t *testing.T, s *Server, reply func(app string, answer func(bool))) *fakeUser {
	u := &fakeUser{reply: reply}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		seen := ""
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			s.pairs.mu.Lock()
			p := s.pairs.pending
			s.pairs.mu.Unlock()
			if p == nil || p.ID == seen {
				continue
			}
			seen = p.ID
			u.mu.Lock()
			u.asked = append(u.asked, p.App)
			u.mu.Unlock()
			if u.reply != nil {
				go u.reply(p.App, p.give)
			}
		}
	}()
	return u
}

func (u *fakeUser) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.asked)
}

func keyURL(mcpURL string) string { return mcpURL + "/pair" }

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

func TestPairGuard(t *testing.T) {
	s, u := startMCP(t)
	asker := watchPairs(t, s, func(_ string, answer func(bool)) { answer(true) })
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
		if code, body := askKey(t, ctx, url, c.body, c.hdr...); code != c.code || strings.Contains(body, "kbp_") {
			t.Errorf("%s: got %d %q, want %d", c.name, code, body, c.code)
		}
	}
	if asker.count() != 0 {
		t.Errorf("refused requests reached the user: %v", asker.asked)
	}
	resp, err := http.Get(url)
	if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %v %v", resp.StatusCode, err)
	}
}

func TestPairAllowAndDeny(t *testing.T) {
	s, u := startMCP(t)
	allow := true
	asker := watchPairs(t, s, func(_ string, answer func(bool)) { answer(allow) })
	ctx := context.Background()

	code, body := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`)
	var got struct{ Key, App string }
	if code != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || !strings.HasPrefix(got.Key, "kbp_") || got.Key == testMCPKey || got.App != "Shop Helper" {
		t.Fatalf("allowed: %d %q", code, body)
	}
	p := s.settings.Get().MCP.Pairs
	if len(p) != 1 || p[0].App != "Shop Helper" || p[0].PairedAt.IsZero() || p[0].KeyHash == "" || strings.Contains(p[0].KeyHash, got.Key) {
		t.Fatalf("pair not recorded: %+v", p)
	}
	// The app's own key works on the MCP endpoint, and its use is recorded.
	if code, _ := mcpPost(t, u, "Bearer "+got.Key, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusOK {
		t.Errorf("paired key on /mcp: %d", code)
	}
	if p := s.settings.Get().MCP.Pairs; p[0].LastUsed.IsZero() {
		t.Error("last use not recorded")
	}
	if code, _ := mcpPost(t, u, "Bearer kbp_"+strings.Repeat("0", 64), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusUnauthorized {
		t.Errorf("made-up paired key: %d", code)
	}

	allow = false
	for i := 1; i <= pairDenied; i++ {
		if code, body := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`); code != http.StatusForbidden || strings.Contains(body, "kbp_") {
			t.Fatalf("denial %d: %d %q", i, code, body)
		}
	}
	// After a few denials in a row, requests are refused without asking.
	n := asker.count()
	if code, _ := askKey(t, ctx, keyURL(u), `{"app":"Shop Helper"}`); code != http.StatusTooManyRequests {
		t.Errorf("after %d denials: %d", pairDenied, code)
	}
	if asker.count() != n {
		t.Error("a paused request still asked the user")
	}
	if p := s.settings.Get().MCP.Pairs; len(p) != 1 {
		t.Errorf("denials changed the paired apps: %+v", p)
	}
}

func TestPairOneAtATime(t *testing.T) {
	s, u := startMCP(t)
	release := make(chan func(bool), 1)
	watchPairs(t, s, func(_ string, answer func(bool)) { release <- answer })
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

func TestPairAppGivesUp(t *testing.T) {
	s, u := startMCP(t)
	watchPairs(t, s, nil) // never answers
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if code, _ := askKey(t, ctx, keyURL(u), `{"app":"a"}`); code != 0 {
		t.Fatalf("expected the client to give up, got %d", code)
	}
	// The request leaves the pages and the counts, the next one may ask, and giving up isn't a denial.
	deadline := time.Now().Add(2 * time.Second)
	for s.PairPending() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s.pairRequestForPage() != nil {
		t.Fatal("still shown after the app gave up")
	}
	s.pairs.mu.Lock()
	denials := s.pairs.denials
	s.pairs.mu.Unlock()
	if denials != 0 {
		t.Errorf("giving up counted as a denial: %d", denials)
	}
}

func TestPairOnThePage(t *testing.T) {
	s, u := startMCP(t) // no native app: the overview page asks
	h := s.Handler()
	done := make(chan string, 1)
	go func() { _, body := askKey(t, context.Background(), keyURL(u), `{"app":"Shop Helper"}`); done <- body }()
	var kr *PairRequest
	for deadline := time.Now().Add(2 * time.Second); kr == nil && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		kr = s.pairRequestForPage()
	}
	if kr == nil || kr.App != "Shop Helper" {
		t.Fatalf("the page has nothing to ask: %+v", kr)
	}
	answer := func(id, body, token string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/mcp/pair-request/"+id, strings.NewReader(body))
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
	if body := <-done; !strings.Contains(body, `"key":"kbp_`) {
		t.Errorf("allowed on the page, got %q", body)
	}
	if s.pairRequestForPage() != nil {
		t.Error("still asking after the answer")
	}
}

func TestPairUnpairAndManualKey(t *testing.T) {
	s, u := startMCP(t)
	watchPairs(t, s, func(_ string, answer func(bool)) { answer(true) })
	var a, b struct{ Key string }
	for _, x := range []*struct{ Key string }{&a, &b} {
		code, body := askKey(t, context.Background(), keyURL(u), `{"app":"Shop Helper"}`)
		if code != http.StatusOK || json.Unmarshal([]byte(body), x) != nil {
			t.Fatalf("pair: %d %q", code, body)
		}
	}
	if a.Key == b.Key {
		t.Fatal("two pairings got the same key")
	}
	h := s.Handler()
	call := func(method, path, body string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = s.addr
		r.Header.Set("X-Buddy-Token", s.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	tools := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	// Saving Settings, even with a new manual key, keeps the paired apps and their keys working.
	st := s.settings.Get()
	st.MCP.Pairs = nil // a page doesn't send them back
	st.MCP.Key = "another-key-0123456789"
	body, _ := json.Marshal(st)
	if c := call(http.MethodPut, "/api/settings", string(body)); c != http.StatusOK && c != http.StatusNoContent {
		t.Fatalf("PUT settings: %d", c)
	}
	if n := len(s.settings.Get().MCP.Pairs); n != 2 {
		t.Fatalf("saving Settings changed the paired apps: %d", n)
	}
	if code, _ := mcpPost(t, u, "Bearer "+a.Key, tools); code != http.StatusOK {
		t.Errorf("paired key after a new manual key: %d", code)
	}
	if code, _ := mcpPost(t, u, "Bearer "+testMCPKey, tools); code != http.StatusUnauthorized {
		t.Errorf("the old manual key still works: %d", code)
	}
	// Unpair removes that app only.
	first := s.settings.Get().MCP.Pairs[0].ID
	if c := call(http.MethodDelete, "/api/mcp/pairs/"+first, ""); c != http.StatusNoContent {
		t.Fatalf("unpair: %d", c)
	}
	if c := call(http.MethodDelete, "/api/mcp/pairs/"+first, ""); c != http.StatusNotFound {
		t.Errorf("unpair twice: %d", c)
	}
	if code, _ := mcpPost(t, u, "Bearer "+a.Key, tools); code != http.StatusUnauthorized {
		t.Errorf("unpaired key still works: %d", code)
	}
	if code, _ := mcpPost(t, u, "Bearer "+b.Key, tools); code != http.StatusOK {
		t.Errorf("the other app's key: %d", code)
	}
	// With the MCP server off, nothing answers.
	st = s.settings.Get()
	st.MCP.Enabled = false
	body, _ = json.Marshal(st)
	call(http.MethodPut, "/api/settings", string(body))
	if _, err := http.Post(keyURL(u), "application/json", strings.NewReader(`{"app":"a"}`)); err == nil {
		t.Error("the MCP server still answers when off")
	}
}

func TestPairCountsAsPending(t *testing.T) {
	s, u := startMCP(t)
	release := make(chan func(bool), 1)
	watchPairs(t, s, func(_ string, answer func(bool)) { release <- answer })
	before := s.alertSummary()
	done := make(chan int, 1)
	go func() { code, _ := askKey(t, context.Background(), keyURL(u), `{"app":"Shop Helper"}`); done <- code }()
	answer := <-release
	if got := s.alertSummary(); got.Pending != before.Pending+1 || got.Nudgeable != before.Nudgeable+1 {
		t.Errorf("waiting request not counted: %+v (before %+v)", got, before)
	}
	answer(false)
	<-done
	if got := s.alertSummary(); got.Pending != before.Pending || got.Nudgeable != before.Nudgeable {
		t.Errorf("still counted after the answer: %+v", got)
	}
}
