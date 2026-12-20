package logstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "logs.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func line(pod, container string, at time.Duration, text string) Line {
	return Line{Cluster: "a", Namespace: "shop", Pod: pod, Container: container, Time: t0.Add(at), Text: text}
}

// texts lists the lines' text oldest first.
func texts(ls []Line) string {
	var out []string
	for i := len(ls) - 1; i >= 0; i-- {
		out = append(out, ls[i].Text)
	}
	return strings.Join(out, ",")
}

func TestFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	s, path := open(t)
	if err := s.Add([]Line{line("web-1", "app", 0, "x")}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v", filepath.Base(p), fi.Mode().Perm())
		}
	}
}

func TestSearch(t *testing.T) {
	s, _ := open(t)
	err := s.Add([]Line{
		line("web-1", "app", 1*time.Second, "GET /cart 200"),
		line("web-1", "app", 2*time.Second, "GET /checkout 500 ERROR"),
		line("web-2", "app", 3*time.Second, "error: db timeout"),
		line("web-2", "proxy", 4*time.Second, "upstream reset"),
		line("api-1", "app", 5*time.Second, "100% done_ok"),
		{Cluster: "b", Namespace: "shop", Pod: "web-1", Container: "app", Time: t0.Add(6 * time.Second), Text: "other cluster error"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		q    Query
		want string
	}{
		{Query{Cluster: "a", Text: "error"}, "GET /checkout 500 ERROR,error: db timeout"},
		{Query{Pod: "web-"}, "GET /cart 200,GET /checkout 500 ERROR,error: db timeout,upstream reset,other cluster error"},
		{Query{Pod: "web-2", Container: "proxy"}, "upstream reset"},
		{Query{Since: t0.Add(2 * time.Second), Until: t0.Add(4 * time.Second)}, "GET /checkout 500 ERROR,error: db timeout"},
		{Query{Text: "100%"}, "100% done_ok"},
		{Query{Text: "%"}, "100% done_ok"}, // wildcards match literally
		{Query{Text: "t_m"}, ""},           // would match "timeout" if _ were a wildcard
		{Query{Pod: "%"}, ""},
		{Query{Pod: "web"}, ""},                                    // a name, not a start…
		{Query{Pod: "web*", Container: "proxy"}, "upstream reset"}, // …unless it ends with * or -
		{Query{Namespace: "api"}, ""},
	} {
		got, _, err := s.Search(ctx, c.q)
		if err != nil {
			t.Fatal(err)
		}
		if texts(got) != c.want {
			t.Errorf("%+v: got %q, want %q", c.q, texts(got), c.want)
		}
	}
	got, more, _ := s.Search(ctx, Query{Cluster: "a", Limit: 2})
	if texts(got) != "upstream reset,100% done_ok" || !more {
		t.Errorf("limit keeps the newest: %q more=%v", texts(got), more)
	}
	if _, more, _ = s.Search(ctx, Query{Cluster: "a", Limit: 5}); more {
		t.Error("nothing more")
	}
	last, err := s.Last("a", "shop", "web-2", "app")
	if err != nil || !last.Equal(t0.Add(3*time.Second)) {
		t.Errorf("last %v %v", last, err)
	}
	if last, _ := s.Last("a", "shop", "web-9", "app"); !last.IsZero() {
		t.Error("no lines: zero")
	}
	st, err := s.Streams(ctx, Query{Cluster: "a", Pod: "web-"})
	if err != nil || len(st) != 3 || st[0].Container != "proxy" || !st[2].First.Equal(t0.Add(time.Second)) {
		t.Errorf("streams %+v %v", st, err)
	}
}

func TestPruneRetention(t *testing.T) {
	s, _ := open(t)
	var batch []Line
	for h := range 48 {
		batch = append(batch, line("web-old", "app", time.Duration(h)*time.Hour, fmt.Sprint("h", h)))
	}
	batch = append(batch, line("web-gone", "app", 0, "only old"))
	if err := s.Add(batch); err != nil {
		t.Fatal(err)
	}
	now := t0.Add(48 * time.Hour)
	if err := s.Prune(now, 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Search(ctx, Query{Limit: 100})
	if len(got) != 24 || got[23].Text != "h24" {
		t.Fatalf("kept %d, oldest %q", len(got), got[23].Text)
	}
	st, _ := s.Streams(ctx, Query{})
	if len(st) != 1 || st[0].Pod != "web-old" {
		t.Fatalf("pods without lines left go: %+v", st)
	}
	// Lines still come in for the stream after a prune dropped its cached id.
	if err := s.Add([]Line{line("web-gone", "app", 49*time.Hour, "back")}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Search(ctx, Query{Pod: "web-gone"}); texts(got) != "back" {
		t.Fatalf("got %q", texts(got))
	}
}

func TestPruneSizeCap(t *testing.T) {
	s, _ := open(t)
	big := strings.Repeat("x", 4000)
	var batch []Line
	for i := range 2000 {
		batch = append(batch, line("web-1", "app", time.Duration(i)*time.Second, big))
	}
	if err := s.Add(batch); err != nil {
		t.Fatal(err)
	}
	before := s.used()
	if err := s.prune(0, before/2); err != nil {
		t.Fatal(err)
	}
	if s.used() > before/2 {
		t.Fatalf("used %d, cap %d", s.used(), before/2)
	}
	got, _, _ := s.Search(ctx, Query{Limit: 1})
	if len(got) != 1 || !got[0].Time.Equal(t0.Add(1999*time.Second)) {
		t.Fatal("the newest lines stay")
	}
	st, _ := s.Streams(ctx, Query{})
	if len(st) != 1 || !st[0].First.After(t0) {
		t.Fatalf("the oldest lines go first: %+v", st)
	}
}

func TestPruneAll(t *testing.T) {
	s, path := open(t)
	var batch []Line
	for i := range 500 {
		batch = append(batch, line("web-1", "app", time.Duration(i)*time.Second, "secret=hunter2 "+strings.Repeat("y", 200)))
	}
	if err := s.Add(batch); err != nil {
		t.Fatal(err)
	}
	if !s.ClearedAt().IsZero() {
		t.Fatal("never cleared")
	}
	if err := s.PruneAll(); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Search(ctx, Query{}); len(got) != 0 {
		t.Fatalf("%d lines left", len(got))
	}
	if st, _ := s.Streams(ctx, Query{}); len(st) != 0 {
		t.Fatal("streams left")
	}
	if s.ClearedAt().IsZero() || time.Since(s.ClearedAt()) > time.Minute {
		t.Fatal("cleared time recorded")
	}
	for _, p := range []string{path, path + "-wal"} {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "hunter2") {
			t.Errorf("%s still holds a deleted line", filepath.Base(p))
		}
	}
	// A line from before the prune that was still on its way isn't stored; a new one is.
	if err := s.Add([]Line{line("web-1", "app", 0, "late"), {Cluster: "a", Namespace: "shop", Pod: "web-1", Container: "app", Time: time.Now(), Text: "new"}}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Search(ctx, Query{}); texts(got) != "new" {
		t.Fatal("collects again after a prune")
	}
}

func TestRenameClusterMovesLines(t *testing.T) {
	s, _ := open(t)
	if err := s.Add([]Line{line("web-1", "app", time.Second, "before the move")}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameCluster("a", "a2"); err != nil {
		t.Fatal(err)
	}
	// A line after the move, under the new name, joins the same stream.
	if err := s.Add([]Line{{Cluster: "a2", Namespace: "shop", Pod: "web-1", Container: "app", Time: t0.Add(2 * time.Second), Text: "after the move"}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.Search(context.Background(), Query{Cluster: "a2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("lines under the new name: %+v", got)
	}
	if old, _, _ := s.Search(context.Background(), Query{Cluster: "a"}); len(old) != 0 {
		t.Fatalf("lines left under the old name: %+v", old)
	}
	streams, err := s.Streams(context.Background(), Query{})
	if err != nil || len(streams) != 1 {
		t.Fatalf("streams: %+v %v", streams, err)
	}
}
