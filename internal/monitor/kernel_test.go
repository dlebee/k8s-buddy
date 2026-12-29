package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func kernelNode(name, os, kernel string) *corev1.Node {
	n := upNode(name, "z1", "v1.33.5")
	n.Status.NodeInfo.OSImage, n.Status.NodeInfo.KernelVersion = os, kernel
	return n
}

func TestKernelFixedIn(t *testing.T) {
	f := kernelFlaw{CVE: "CVE-2099-0001", Fixes: []kernelFix{
		{OS: "Ubuntu 22.04", Package: "linux", Version: "5.15.0-101.111"},
		{OS: "Ubuntu 22.04", Package: "linux-hwe-6.8", Version: "6.8.0-124.124~22.04.1"},
		{OS: "Ubuntu 22.04", Package: "linux-azure", Version: "5.15.0-1059.67"},
		{OS: "Ubuntu 22.04", Package: "linux-azure-fde", Version: "5.15.0-1200.1"},
		{OS: "Ubuntu 22.04", Package: "linux-azure-6.8", Version: "6.8.0-1070.78~22.04.1"},
		{OS: "Ubuntu 24.04", Package: "linux-azure", Version: "6.8.0-1056.62"},
		{OS: "Debian 12", Package: "linux", Version: "6.1.176-1"},
		{OS: "Debian 13", Package: "linux", Version: "6.12.94-1"},
	}}
	for _, c := range [][3]string{
		{"Ubuntu 22.04.5 LTS", "5.15.0-1058-azure", "5.15.0-1059-azure"},
		{"Ubuntu 22.04.5 LTS", "5.15.0-1059-azure", ""},
		{"Ubuntu 22.04.5 LTS", "5.15.0-1100-azure", ""}, // not compared with the fde package
		{"Ubuntu 22.04.5 LTS", "6.8.0-1069-azure", "6.8.0-1070-azure"},
		{"Ubuntu 24.04.5 LTS", "6.8.0-1069-azure", ""}, // same kernel line, other release
		{"Ubuntu 24.04.5 LTS", "6.8.0-1055-azure", "6.8.0-1056-azure"},
		{"Ubuntu 22.04.5 LTS", "5.15.0-99-generic", "5.15.0-101-generic"}, // numbers, not text
		{"Ubuntu 22.04.5 LTS", "6.8.0-60-generic", "6.8.0-124-generic"},
		{"Ubuntu 22.04.5 LTS", "6.5.0-60-generic", ""}, // no fix known for this line
		{"Ubuntu 22.04.5 LTS", "5.15.0-1000-aws", ""},  // nothing known about this package
		{"Ubuntu 22.04.5 LTS", "5.15.0-1000-azure-fde", ""},
		{"Debian GNU/Linux 13 (trixie)", "6.12.41+deb13-amd64", "6.12.94"},
		{"Debian GNU/Linux 13 (trixie)", "6.12.94+deb13-cloud-amd64", ""},
		{"Debian GNU/Linux 12 (bookworm)", "6.1.0-25-amd64", ""}, // the name doesn't tell the version
		{"Example Linux 1", "6.1.0-25-amd64", ""},
	} {
		i := kernelNode("n", c[0], c[1]).Status.NodeInfo
		if got, _ := f.fixedIn(kernelOS(i), c[1]); got != c[2] {
			t.Errorf("%s %s: fixed in %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestKernelProblems(t *testing.T) {
	k := &kernelFlaws{Flaws: []kernelFlaw{
		{CVE: "CVE-2099-0001", Added: "2099-01-01", Fixes: []kernelFix{{OS: "Ubuntu 24.04", Package: "linux-azure", Version: "6.8.0-999.1"}}},
		{CVE: "CVE-2099-0002", Added: "2099-02-01", Fixes: []kernelFix{{OS: "Ubuntu 24.04", Package: "linux-azure", Version: "6.8.0-1070.78"}}},
	}}
	os := "Ubuntu 24.04.5 LTS"
	got := kernelProblems([]*corev1.Node{kernelNode("n2", os, "6.8.0-900-azure"), kernelNode("n1", os, "6.8.0-900-azure"),
		kernelNode("n3", os, "6.8.0-1000-azure"), kernelNode("n4", os, "6.8.0-1070-azure")}, k)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].kernel != "6.8.0-1000-azure" || !strings.Contains(got[0].message, "1 node runs a kernel with a flaw") || strings.Contains(got[0].message, "0001") {
		t.Errorf("one flaw: %+v", got[0])
	}
	for _, want := range []string{"2 nodes run", "2 flaws", "CVE-2099-0002, CVE-2099-0001", "fixed them all in 6.8.0-1070-azure", "On n1, n2."} {
		if !strings.Contains(got[1].message, want) {
			t.Errorf("two flaws: %q lacks %q", got[1].message, want)
		}
	}
	if kernelProblems([]*corev1.Node{kernelNode("n1", os, "6.8.0-900-azure")}, nil) != nil {
		t.Error("nothing can be said without the lists")
	}
}

func TestFetchKernelFlaws(t *testing.T) {
	broken := false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kev":
			w.Write([]byte(`{"vulnerabilities":[{"cveID":"CVE-2099-0001","vendorProject":"Linux","product":"Kernel","dateAdded":"2099-01-01"},{"cveID":"CVE-2099-0009","vendorProject":"Example","product":"Router"}]}`))
		case "/osv/UBUNTU-CVE-2099-0001":
			w.Write([]byte(`{"affected":[
				{"package":{"ecosystem":"Ubuntu:24.04:LTS","name":"linux-azure"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"6.8.0-1070.78"}]}]},
				{"package":{"ecosystem":"Ubuntu:Pro:20.04:LTS","name":"linux"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"5.4.0-300.1"}]}]},
				{"package":{"ecosystem":"Ubuntu:Pro:FIPS:20.04:LTS","name":"linux"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"5.4.0-999.1"}]}]},
				{"package":{"ecosystem":"Ubuntu:22.04:LTS","name":"linux-azure-6.5"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"}]}]}]}`))
		default:
			if broken {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	k, err := fetchKernelFlaws(context.Background(), s.URL+"/kev", s.URL+"/osv/")
	if err != nil || len(k.Flaws) != 1 || len(k.Flaws[0].Fixes) != 2 {
		t.Fatalf("got %+v %v", k, err)
	}
	if k.Flaws[0].Fixes[1] != (kernelFix{OS: "Ubuntu 20.04", Package: "linux", Version: "5.4.0-300.1", Pro: true}) {
		t.Errorf("fixes %+v", k.Flaws[0].Fixes)
	}
	broken = true // half a list would pass for a clean bill of health
	if _, err := fetchKernelFlaws(context.Background(), s.URL+"/kev", s.URL+"/osv/"); err == nil {
		t.Error("a failed request must fail the whole download")
	}
}

func TestKernelFixNeedsPro(t *testing.T) {
	pro := kernelFix{OS: "Ubuntu 20.04", Package: "linux", Version: "5.4.0-300.1", Pro: true}
	node := []*corev1.Node{kernelNode("n1", "Ubuntu 20.04.6 LTS", "5.4.0-100-generic")}
	both := kernelFlaw{Fixes: []kernelFix{pro, {OS: "Ubuntu 20.04", Package: "linux", Version: "5.4.0-200.1"}}}
	if v, _ := both.fixedIn("Ubuntu 20.04", "5.4.0-250-generic"); v != "" {
		t.Errorf("has the fix for everybody, but is told %s", v)
	}
	for want, fixes := range map[string][]kernelFix{
		"in 5.4.0-300-generic (needs Ubuntu Pro):": {pro},
		"in 5.4.0-200-generic:":                    {pro, {OS: "Ubuntu 20.04", Package: "linux", Version: "5.4.0-200.1"}},
	} {
		got := kernelProblems(node, &kernelFlaws{Flaws: []kernelFlaw{{CVE: "CVE-2099-0001", Fixes: fixes}}})
		if len(got) != 1 || !strings.Contains(got[0].message, want) {
			t.Errorf("got %+v, want %q", got, want)
		}
	}
}

func TestKeptKernelFindings(t *testing.T) {
	last := []Finding{{Cluster: "a", Check: "kernel-flaws", Name: "k"}, {Cluster: "gone", Check: "kernel-flaws"}, {Cluster: "a", Check: "unused-pvc"}}
	if got := keptKernelFindings(last, []string{"a", "b"}); len(got) != 1 || got[0].Name != "k" {
		t.Errorf("got %+v", got)
	}
}
