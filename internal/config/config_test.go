package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeTags(t *testing.T) {
	got := normalizeTags(map[string][]string{"a": {" Prod ", "prod", "East US", "", "x<y>"}, "b": {"  "}})
	if len(got) != 1 || len(got["a"]) != 3 || got["a"][0] != "east-us" || got["a"][1] != "prod" || got["a"][2] != "x-y" {
		t.Fatalf("got %v", got)
	}
}

func TestBetaFeaturesNormalized(t *testing.T) {
	s := Settings{Beta: []string{"cost", "nope", "cost"}}
	s.normalize()
	if len(s.Beta) != 1 || !s.BetaOn("cost") || s.BetaOn("nope") {
		t.Fatalf("beta: %v", s.Beta)
	}
	if d := Defaults(); d.BetaOn("cost") {
		t.Fatal("cost must be off by default")
	}
}

func TestRetentionMovesToFourteenDays(t *testing.T) {
	old := Settings{UsageRetentionDays: 7, UsageHistorySet: true}
	old.normalize()
	if old.UsageRetentionDays != 14 || !old.UsageRetention14 {
		t.Fatalf("old default: %+v", old.UsageRetentionDays)
	}
	chose := Settings{UsageRetentionDays: 7, UsageHistorySet: true, UsageRetention14: true}
	chose.normalize()
	if chose.UsageRetentionDays != 7 {
		t.Fatalf("explicit 7 days changed to %d", chose.UsageRetentionDays)
	}
	custom := Settings{UsageRetentionDays: 30, UsageHistorySet: true}
	custom.normalize()
	if custom.UsageRetentionDays != 30 {
		t.Fatalf("custom retention changed to %d", custom.UsageRetentionDays)
	}
}

func TestOpenMigratesOldRetention(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"usageRetentionDays": 7, "usageHistory": true, "usageHistorySet": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d := st.Get().UsageRetentionDays; d != 14 {
		t.Fatalf("old 7-day default not moved: %d", d)
	}
	// Saved with the flag, an explicit 7 stays.
	if err := st.Update(func(s *Settings) { s.UsageRetentionDays = 7 }); err != nil {
		t.Fatal(err)
	}
	st2, _ := Open(dir)
	if d := st2.Get().UsageRetentionDays; d != 7 {
		t.Fatalf("explicit 7 days not kept: %d", d)
	}
}

func TestDoctorEvery(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 6 * time.Hour, "6h": 6 * time.Hour, "3h": 3 * time.Hour, "24h": 24 * time.Hour, "off": 0, "5m": 6 * time.Hour} {
		s := Settings{DoctorEvery: in}
		s.normalize()
		if got := s.DoctorInterval(); got != want {
			t.Errorf("DoctorEvery %q: %v, want %v", in, got, want)
		}
	}
}

func TestOOMMuteKey(t *testing.T) {
	if k, ok := OOMMuteKey("c", "shop", "StatefulSet", "db"); !ok || k != "c|shop|StatefulSet/db" {
		t.Fatalf("%q %v", k, ok)
	}
	for _, bad := range [][4]string{{"", "shop", "Deployment", "web"}, {"c", "shop", "Deployment", "a/b"}, {"c|d", "shop", "Deployment", "web"}} {
		if _, ok := OOMMuteKey(bad[0], bad[1], bad[2], bad[3]); ok {
			t.Errorf("%v should be refused", bad)
		}
	}
}

func TestLogCollectionDefaultsOff(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := st.Get()
	if s.LogCollection.Enabled || s.LogCollection.RetentionDays != DefaultLogRetentionDays {
		t.Fatalf("got %+v", s.LogCollection)
	}
	if s.CollectFrom("shop-cluster") != nil {
		t.Fatal("nothing is collected while it's off")
	}
}

func TestLogCollectionValidate(t *testing.T) {
	ok := LogCollection{Enabled: true, RetentionDays: 7, Namespaces: map[string][]string{"a": {"shop", "buddy-demo"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []LogCollection{
		{RetentionDays: 91},
		{RetentionDays: -1},
		{Namespaces: map[string][]string{"a": {"Shop"}}},
		{Namespaces: map[string][]string{"a": {"shop_1"}}},
		{Namespaces: map[string][]string{"a": {"-shop"}}},
		{Namespaces: map[string][]string{"a": {strings.Repeat("a", 64)}}},
		{Namespaces: map[string][]string{"a": make([]string, MaxLogNamespaces+1)}},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v should be refused", bad)
		}
	}
}

func TestLogCollectionNormalized(t *testing.T) {
	s := Defaults()
	s.ExcludedContexts = []string{"b"}
	s.LogCollection = LogCollection{Enabled: true, RetentionDays: 500,
		Namespaces: map[string][]string{"a": {" shop ", "shop", "BAD!", "api"}, "b": {"shop"}, "c": {}, "": {"web"}}}
	s.normalize()
	l := s.LogCollection
	if l.RetentionDays != MaxLogRetentionDays {
		t.Fatalf("retention %d", l.RetentionDays)
	}
	if got := strings.Join(l.Namespaces["a"], ","); got != "api,shop" {
		t.Fatalf("a: %q", got)
	}
	if _, ok := l.Namespaces["c"]; ok || len(l.Namespaces) != 2 {
		t.Fatalf("empty clusters dropped: %v", l.Namespaces)
	}
	if s.CollectFrom("b") != nil {
		t.Fatal("excluded clusters aren't collected")
	}
	if len(s.CollectFrom("a")) != 2 {
		t.Fatal("a is collected")
	}
}

func TestBuddySizeNormalized(t *testing.T) {
	for in, want := range map[string]string{"": "large", "large": "large", "medium": "medium", "small": "small", "tiny": "large", "Small": "large"} {
		s := Settings{BuddySize: in}
		s.normalize()
		if s.BuddySize != want {
			t.Errorf("BuddySize %q: got %q, want %q", in, s.BuddySize, want)
		}
	}
}

func TestDisplaySizeNormalized(t *testing.T) {
	for in, want := range map[int]int{0: 0, 100: 0, 67: 67, 80: 80, 200: 200, 85: 0, 300: 0, -5: 0} {
		s := Settings{DisplaySize: in}
		s.normalize()
		if s.DisplaySize != want {
			t.Errorf("DisplaySize %d: got %d, want %d", in, s.DisplaySize, want)
		}
	}
}
