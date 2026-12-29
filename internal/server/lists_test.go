package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putList(l *listViews, body string) int {
	w := httptest.NewRecorder()
	l.handlePut(w, httptest.NewRequest(http.MethodPut, "/api/lists", strings.NewReader(body)))
	return w.Code
}

func getLists(l *listViews) string {
	w := httptest.NewRecorder()
	l.handleGet(w, httptest.NewRequest(http.MethodGet, "/api/lists", nil))
	return w.Body.String()
}

func TestListViewsSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	l := newListViews(dir)
	if c := putList(l, `{"kind":"pods","patch":{"hidden":[],"order":["name","age"],"widths":{"name":200},"sort":"age","reverse":true,"hideStatus":["Completed"]}}`); c != http.StatusNoContent {
		t.Fatal(c)
	}
	got := getLists(newListViews(dir))
	// "hidden": [] (every column shows) is not the same as leaving it out (the defaults).
	for _, want := range []string{`"hidden":[]`, `"order":["name","age"]`, `"name":200`, `"sort":"age"`, `"reverse":true`, `"Completed"`} {
		if !strings.Contains(strings.Join(strings.Fields(got), ""), want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	if c := putList(l, `{"kind":"pods","patch":{"hidden":null,"order":null,"widths":null,"sort":null,"reverse":null,"hideStatus":null}}`); c != http.StatusNoContent {
		t.Fatal(c)
	}
	if got := getLists(newListViews(dir)); strings.Contains(got, "pods") {
		t.Errorf("defaults are still stored: %s", got)
	}
	if c := putList(l, `{"patch":{}}`); c != http.StatusBadRequest {
		t.Errorf("no kind: %d", c)
	}
}

func TestListViewsDamagedFileAndFailedSave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lists.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(getLists(newListViews(dir))); got != "{}" {
		t.Errorf("damaged file: %s", got)
	}
	gone := newListViews(filepath.Join(dir, "missing"))
	if c := putList(gone, `{"kind":"pods","patch":{"sort":"age"}}`); c != http.StatusInternalServerError {
		t.Errorf("save into a missing folder: %d", c)
	}
	if got := getLists(gone); strings.Contains(got, "pods") {
		t.Errorf("kept what wasn't saved: %s", got)
	}
}

// Two windows each send only what they changed, so neither undoes the other.
func TestListViewsKeepAnotherWindowsChange(t *testing.T) {
	l := newListViews(t.TempDir())
	putList(l, `{"kind":"pods","patch":{"hidden":["c:Node"],"widths":{"name":200,"age":90}}}`)
	putList(l, `{"kind":"pods","patch":{"sort":"age"}}`)
	putList(l, `{"kind":"pods","patch":{"widths":{"name":150}}}`)
	got := strings.Join(strings.Fields(getLists(l)), "")
	if want := `{"pods":{"hidden":["c:Node"],"widths":{"name":150},"sort":"age"}}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if c := putList(l, `{"kind":"pods","patch":{"sort":5}}`); c != http.StatusBadRequest {
		t.Errorf("a sort that isn't text: %d", c)
	}
}

// "Show all statuses" on a list that leaves some out at first must last, too.
func TestListViewsKeepShowingEveryStatus(t *testing.T) {
	dir := t.TempDir()
	if c := putList(newListViews(dir), `{"kind":"replicasets","patch":{"hideStatus":[]}}`); c != http.StatusNoContent {
		t.Fatal(c)
	}
	if got := strings.Join(strings.Fields(getLists(newListViews(dir))), ""); !strings.Contains(got, `"hideStatus":[]`) {
		t.Errorf("not kept: %s", got)
	}
}
