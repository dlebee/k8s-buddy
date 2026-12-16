package ui

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestTrayTip(t *testing.T) {
	cases := []struct{ title, tip, want string }{
		{"⎈", "k8s-buddy · 0 open alert(s) on 2 cluster(s)", "k8s-buddy · 0 open alert(s) on 2 cluster(s)"},
		{"⎈ 3", "k8s-buddy · 5 open alert(s) on 2 cluster(s)", "3 to look at · k8s-buddy · 5 open alert(s) on 2 cluster(s)"},
		{"⎈ sign in", "k8s-buddy · Azure sign-in expired, 2 cluster(s) waiting", "k8s-buddy · Azure sign-in expired, 2 cluster(s) waiting"},
		{"", "", "k8s-buddy"},
	}
	for _, c := range cases {
		if got := trayTip(c.title, c.tip); got != c.want {
			t.Errorf("trayTip(%q, %q) = %q, want %q", c.title, c.tip, got, c.want)
		}
	}
}

func TestTrayTipFitsWindows(t *testing.T) {
	long := "k8s-buddy · " + strings.Repeat("😀", 100) // surrogate pairs: never cut one in half
	got := trayTip("⎈ 12", long)
	u := utf16.Encode([]rune(got))
	if len(u) > 127 {
		t.Fatalf("tooltip is %d UTF-16 units, Windows keeps 127", len(u))
	}
	if !strings.HasSuffix(got, "…") || strings.ContainsRune(got, '�') {
		t.Fatalf("cut badly: %q", got)
	}
}
