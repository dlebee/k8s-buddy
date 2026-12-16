package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dlebee/k8s-buddy/internal/logstore"
)

func callTool(t *testing.T, url, name string, args map[string]any) (string, bool) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	code, out := mcpPost(t, url, "Bearer "+testMCPKey, string(b))
	if code != http.StatusOK || out["result"] == nil {
		t.Fatalf("%s: %d %v", name, code, out)
	}
	res := out["result"].(map[string]any)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"] == true
}

func withLogs(t *testing.T, s *Server, lines []logstore.Line) {
	t.Helper()
	st, err := logstore.Open(filepath.Join(t.TempDir(), "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Add(lines); err != nil {
		t.Fatal(err)
	}
	s.logs = st
}

func TestMCPSearchCollectedLogs(t *testing.T) {
	s, url := startMCP(t)
	now := time.Now()
	withLogs(t, s, []logstore.Line{
		{Cluster: "a", Namespace: "shop", Pod: "web-7d9f-x1", Container: "app", Time: now.Add(-3 * time.Hour), Text: "GET /cart 200"},
		{Cluster: "a", Namespace: "shop", Pod: "web-7d9f-x1", Container: "app", Time: now.Add(-2 * time.Hour), Text: "payment ERROR timeout"},
		{Cluster: "a", Namespace: "shop", Pod: "web-7d9f-x2", Container: "proxy", Time: now.Add(-time.Hour), Text: "upstream error"},
		{Cluster: "a", Namespace: "shop", Pod: "db-0", Container: "db", Time: now.Add(-30 * time.Hour), Text: "old error"},
	})
	text, failed := callTool(t, url, "search_collected_logs", map[string]any{"pod": "web-", "q": "error"})
	var ans struct {
		Lines []logstore.Line `json:"lines"`
		More  bool            `json:"more"`
	}
	if failed || json.Unmarshal([]byte(text), &ans) != nil {
		t.Fatalf("answer: %s", text)
	}
	if len(ans.Lines) != 2 || ans.Lines[0].Text != "upstream error" || ans.Lines[1].Pod != "web-7d9f-x1" || ans.More {
		t.Fatalf("got %+v", ans)
	}
	// The default window is the last 24 hours; since reaches further back.
	text, _ = callTool(t, url, "search_collected_logs", map[string]any{"q": "old"})
	if strings.Contains(text, "old error") {
		t.Fatal("older than 24h by default")
	}
	text, _ = callTool(t, url, "search_collected_logs", map[string]any{"q": "old", "since": "2d"})
	if !strings.Contains(text, "old error") {
		t.Fatalf("since 2d: %s", text)
	}
	text, _ = callTool(t, url, "search_collected_logs", map[string]any{"since": now.Add(-150 * time.Minute).UTC().Format(time.RFC3339), "until": "90m", "container": "app"})
	if !strings.Contains(text, "payment ERROR") || strings.Contains(text, "/cart") || strings.Contains(text, "upstream") {
		t.Fatalf("time range: %s", text)
	}
	if text, failed = callTool(t, url, "search_collected_logs", map[string]any{"since": "yesterday"}); !failed || !strings.Contains(text, "since") {
		t.Fatalf("a bad time is an error: %s", text)
	}
	text, _ = callTool(t, url, "list_collected_logs", map[string]any{"namespace": "shop"})
	var list struct {
		Containers []logstore.Stream `json:"containers"`
	}
	if json.Unmarshal([]byte(text), &list) != nil || len(list.Containers) != 3 || list.Containers[0].Container != "proxy" {
		t.Fatalf("list: %s", text)
	}
}

// A search with many long lines stays under the cap as valid JSON, keeping the newest lines.
func TestMCPCollectedLogsCapped(t *testing.T) {
	s, url := startMCP(t)
	now := time.Now()
	var lines []logstore.Line
	for i := range 2000 {
		lines = append(lines, logstore.Line{Cluster: "a", Namespace: "shop", Pod: "web-1", Container: "app",
			Time: now.Add(time.Duration(i-2000) * time.Second), Text: fmt.Sprintf("line %d %s", i, strings.Repeat("x", 9000))})
	}
	withLogs(t, s, lines)
	text, failed := callTool(t, url, "search_collected_logs", map[string]any{"limit": 2000})
	var ans struct {
		Lines     []logstore.Line `json:"lines"`
		Truncated bool            `json:"truncated"`
		Omitted   int             `json:"omitted"`
	}
	if failed || len(text) > mcpMaxResult || json.Unmarshal([]byte(text), &ans) != nil {
		t.Fatalf("%d bytes, failed %v", len(text), failed)
	}
	if !ans.Truncated || len(ans.Lines) == 0 || !strings.HasPrefix(ans.Lines[0].Text, "line 1999 ") || ans.Omitted+len(ans.Lines) != 2000 {
		t.Fatalf("kept %d, omitted %d, first %.12q", len(ans.Lines), ans.Omitted, ans.Lines[0].Text)
	}
	if l := ans.Lines[0].Text; len(l) > maxCollectedText+20 || !strings.HasSuffix(l, "…[cut]") {
		t.Fatalf("long lines are cut: %d", len(l))
	}
}

func TestCollectedLogsPrune(t *testing.T) {
	s := newSettingsServer(t)
	withLogs(t, s, []logstore.Line{{Cluster: "a", Namespace: "shop", Pod: "web-1", Container: "app", Time: time.Now(), Text: "x"}})
	h := s.api
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/collected-logs/prune", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("prune: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/collected-logs", nil))
	if !strings.Contains(rec.Body.String(), `"lines":[]`) {
		t.Fatalf("after prune: %s", rec.Body)
	}
}

func TestCollectedLogsSettingsValidated(t *testing.T) {
	s := newSettingsServer(t)
	for body, want := range map[string]int{
		`{"logCollection":{"enabled":true,"retentionDays":7,"namespaces":{"a":["shop"]}}}`: http.StatusOK,
		`{"logCollection":{"enabled":true,"retentionDays":400}}`:                           http.StatusBadRequest,
		`{"logCollection":{"enabled":true,"namespaces":{"a":["Shop Front"]}}}`:             http.StatusBadRequest,
	} {
		rec := httptest.NewRecorder()
		s.api.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
		if rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	lc := s.settings.Get().LogCollection
	if !lc.Enabled || len(lc.Namespaces["a"]) != 1 {
		t.Fatalf("saved %+v", lc)
	}
}

func TestDisplaySizeSettingValidated(t *testing.T) {
	s := newSettingsServer(t)
	for body, want := range map[string]int{
		`{"displaySize":85}`:  http.StatusBadRequest,
		`{"displaySize":300}`: http.StatusBadRequest,
		`{"displaySize":150}`: http.StatusOK,
	} {
		rec := httptest.NewRecorder()
		s.api.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
		if rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if got := s.settings.Get().DisplaySize; got != 150 {
		t.Fatalf("saved display size %d, want 150", got)
	}
}
