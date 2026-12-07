package monitor

import "testing"

func TestSplitResourceID(t *testing.T) {
	ok := map[string][2]string{
		"cr:example.com/widgets":    {"example.com", "widgets"},
		"example.com/widgets":       {"example.com", "widgets"},
		"example.com/v1/widgets":    {"example.com", "widgets"},
		"widgets.example.com":       {"example.com", "widgets"},
		"cr:apps/replicasets":       {"apps", "replicasets"},
		"crds":                      {"apiextensions.k8s.io", "customresourcedefinitions"},
		"customresourcedefinitions": {"apiextensions.k8s.io", "customresourcedefinitions"},
	}
	for in, want := range ok {
		g, r, found := splitResourceID(in)
		if !found || g != want[0] || r != want[1] {
			t.Errorf("%q: got %q %q %v, want %v", in, g, r, found, want)
		}
	}
	for _, in := range []string{"pods", "secrets", "/secrets", "cr:/secrets", "example.com/", "a.b", ""} {
		if _, _, found := splitResourceID(in); found {
			t.Errorf("%q was accepted", in)
		}
	}
}
