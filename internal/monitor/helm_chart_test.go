package monitor

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"testing"
	"time"
)

func TestSplitChartLabel(t *testing.T) {
	for _, c := range []struct{ in, name, version string }{
		{"api-1.2.3", "api", "1.2.3"},
		{"ingress-nginx-4.11.2", "ingress-nginx", "4.11.2"},
		{"web-v2.0.1", "web", "v2.0.1"},
		{"shop-1.0.0-rc.1", "shop", "1.0.0-rc.1"},
		{"db-1.2.3_build.5", "db", "1.2.3+build.5"},
		{"k8s-tools-0.3.0", "k8s-tools", "0.3.0"},
		{"store", "store", ""},
	} {
		if n, v := splitChartLabel(c.in); n != c.name || v != c.version {
			t.Errorf("splitChartLabel(%q) = %q, %q; want %q, %q", c.in, n, v, c.name, c.version)
		}
	}
}

func TestMainChartPrefersReleaseNameThenMostUsed(t *testing.T) {
	if got := mainChart("shop", map[string]int{"redis-17.0.0": 4, "shop-2.1.0": 1}); got != "shop-2.1.0" {
		t.Fatalf("chart named like the release should win, got %q", got)
	}
	if got := mainChart("store", map[string]int{"redis-17.0.0": 1, "web-1.0.0": 3}); got != "web-1.0.0" {
		t.Fatalf("most used chart should win, got %q", got)
	}
	if got := mainChart("store", map[string]int{"b-1.0.0": 2, "a-1.0.0": 2}); got != "a-1.0.0" {
		t.Fatalf("ties should pick alphabetically, got %q", got)
	}
}

// With Helm's records readable (metadata only), the chart still comes from the resources' labels,
// and the list shows its name and version.
func TestHelmReleaseChartFromLabelsWithSecrets(t *testing.T) {
	now := time.Now()
	c := &cluster{name: "c",
		helm: lister(t, helmSecret("api", "deployed", 3, now.Add(-time.Minute))),
		deploys: deployLister(t,
			withImages(helmDeploy("api", "ns", "api-1.2.3", "api", now.Add(-time.Hour)), "registry.example.com/shop/api:1.2.3"),
			withImages(helmDeploy("api", "ns", "redis-17.0.0", "api-redis", now.Add(-time.Hour)), "redis:7.2", "registry.example.com/shop/api:1.2.3"),
		),
	}
	rows := listHelm(c)
	if len(rows) != 1 || rows[0].Cols[0] != "api" || rows[0].Cols[1] != "1.2.3" || rows[0].Cols[2] != "3" {
		t.Fatalf("row: %+v", rows)
	}
	if rows[0].Cols[4] != "api:1.2.3, redis:7.2" {
		t.Fatalf("images column: %q", rows[0].Cols[4])
	}
	y := chartYAML(c.helmReleases()[0])
	if y != "chart: api\nchartVersion: 1.2.3\nsubcharts:\n  - redis 17.0.0\nimages:\n  - registry.example.com/shop/api:1.2.3\n  - redis:7.2\n" {
		t.Fatalf("detail: %q", y)
	}
}

func withImages(d *appsv1.Deployment, imgs ...string) *appsv1.Deployment {
	for i, img := range imgs {
		d.Spec.Template.Spec.Containers = append(d.Spec.Template.Spec.Containers, corev1.Container{Name: "c" + string(rune('0'+i)), Image: img})
	}
	return d
}

// An object in another namespace that names a release in its annotations doesn't get to set that
// release's chart or images.
func TestHelmChartIgnoresObjectsFromOtherNamespaces(t *testing.T) {
	now := time.Now()
	spoof := withImages(helmDeploy("api", "other", "api-9.9.9", "fake", now), "example.com/fake:1")
	spoof.Annotations["meta.helm.sh/release-namespace"] = "ns"
	c := &cluster{name: "c",
		helm: lister(t, helmSecret("api", "deployed", 3, now.Add(-time.Minute))),
		deploys: deployLister(t,
			withImages(helmDeploy("api", "ns", "api-1.2.3", "api", now.Add(-time.Hour)), "registry.example.com/shop/api:1.2.3"),
			spoof,
		),
	}
	r := c.helmReleases()[0]
	if r.chart != "api-1.2.3" || len(r.images) != 1 || r.images[0] != "registry.example.com/shop/api:1.2.3" {
		t.Fatalf("spoofed object leaked in: chart %q images %v", r.chart, r.images)
	}
}
