package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
)

// Kernel flaws that matter: the ones attackers are known to use (CISA's list), with the version each
// Linux distribution fixed them in (OSV). Distributions fix flaws without changing the kernel's main
// version, so only their own version numbers can tell. Both lists are downloaded whole: nothing about
// the clusters is sent.

const (
	kevURL         = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
	osvURL         = "https://api.osv.dev/v1/vulns/"
	kernelFreshFor = 24 * time.Hour
	kernelRetry    = 10 * time.Minute
)

// kernelFix is the first fixed version of one kernel package in one distribution release.
type kernelFix struct {
	OS      string `json:"os"`            // "Ubuntu 24.04", "Debian 13"
	Package string `json:"package"`       // "linux-azure"
	Version string `json:"version"`       // "6.8.0-1070.78"
	Pro     bool   `json:"pro,omitempty"` // only with an Ubuntu Pro subscription
}

type kernelFlaw struct {
	CVE   string      `json:"cve"`
	Added string      `json:"added"` // when CISA listed it
	Fixes []kernelFix `json:"fixes"`
}

type kernelFlaws struct {
	FetchedAt time.Time    `json:"fetchedAt"`
	Flaws     []kernelFlaw `json:"flaws"`
}

var (
	kernelMu      sync.Mutex
	kernelData    *kernelFlaws
	kernelLastTry time.Time
)

// loadKernelFlaws returns the lists, downloading them when they are over a day old. When that fails
// the older ones are used; only with none at all is it an error.
func loadKernelFlaws(ctx context.Context) (*kernelFlaws, error) {
	kernelMu.Lock()
	defer kernelMu.Unlock()
	path := ""
	if d, err := cacheDir(); err == nil {
		path = filepath.Join(d, "kernel-flaws.json")
	}
	if kernelData == nil && path != "" {
		var k kernelFlaws
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &k) == nil && len(k.Flaws) > 0 {
			kernelData = &k
		}
	}
	if kernelData != nil && (time.Since(kernelData.FetchedAt) < kernelFreshFor || time.Since(kernelLastTry) < kernelRetry) {
		return kernelData, nil
	}
	kernelLastTry = time.Now()
	k, err := fetchKernelFlaws(ctx, kevURL, osvURL)
	if err != nil {
		if kernelData != nil {
			return kernelData, nil
		}
		return nil, err
	}
	kernelData = k
	if b, err := json.Marshal(k); err == nil && path != "" {
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		if os.WriteFile(path+".tmp", b, 0o600) == nil { // a crash half way must not leave half a list
			_ = os.Rename(path+".tmp", path)
		}
	}
	return k, nil
}

var errNotListed = errors.New("not listed")

func downloadJSON(ctx context.Context, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(into)
	case http.StatusNotFound:
		return errNotListed
	}
	return fmt.Errorf("%s: status %d", req.URL.Host, resp.StatusCode)
}

func fetchKernelFlaws(ctx context.Context, kev, osv string) (*kernelFlaws, error) {
	var list struct {
		Vulnerabilities []struct{ CveID, VendorProject, Product, DateAdded string }
	}
	if err := downloadJSON(ctx, kev, &list); err != nil {
		return nil, err
	}
	k := &kernelFlaws{FetchedAt: time.Now()}
	for _, v := range list.Vulnerabilities {
		if v.VendorProject == "Linux" && strings.Contains(v.Product, "Kernel") {
			k.Flaws = append(k.Flaws, kernelFlaw{CVE: v.CveID, Added: v.DateAdded})
		}
	}
	if len(k.Flaws) == 0 {
		return nil, errors.New("the list of exploited flaws names no Linux kernel ones")
	}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for i := range k.Flaws {
		g.Go(func() error {
			f := &k.Flaws[i]
			for _, distro := range []string{"UBUNTU-", "DEBIAN-"} {
				var r osvRecord
				err := downloadJSON(ctx, osv+distro+f.CVE, &r)
				if err != nil && !errors.Is(err, errNotListed) { // one the distribution never had isn't listed
					return err
				}
				f.Fixes = append(f.Fixes, r.kernelFixes()...)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return k, nil
}

type osvRecord struct {
	Affected []struct {
		Package struct{ Ecosystem, Name string }
		Ranges  []struct {
			Type   string
			Events []struct{ Fixed string }
		}
	}
}

// Ubuntu Pro continues the version numbers of the same packages once a release is out of support.
// Its FIPS and realtime kernels are different packages, and left out.
var osvRelease = regexp.MustCompile(`^(Ubuntu|Debian)(:Pro)?:(\d+(?:\.\d+)?)(?::LTS)?$`)

func (r osvRecord) kernelFixes() []kernelFix {
	var out []kernelFix
	for _, a := range r.Affected {
		m := osvRelease.FindStringSubmatch(a.Package.Ecosystem)
		if m == nil || !strings.HasPrefix(a.Package.Name, "linux") {
			continue
		}
		for _, rg := range a.Ranges {
			for _, e := range rg.Events {
				if rg.Type == "ECOSYSTEM" && e.Fixed != "" {
					out = append(out, kernelFix{Pro: m[2] != "", OS: m[1] + " " + m[3], Package: a.Package.Name, Version: e.Fixed})
				}
			}
		}
	}
	return out
}

var (
	ubuntuImage  = regexp.MustCompile(`^Ubuntu (\d+\.\d+)`)
	debianImage  = regexp.MustCompile(`^Debian GNU/Linux (\d+)`)
	ubuntuKernel = regexp.MustCompile(`^(\d+\.\d+\.\d+)-(\d+)-([a-z]+)$`) // 6.8.0-1050-azure
	ubuntuFixed  = regexp.MustCompile(`^(\d+\.\d+\.\d+)-(\d+)\.`)         // 6.8.0-1070.78~22.04.1
	debianKernel = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)\+deb\d+-`)    // 6.12.41+deb13-amd64
	debianFixed  = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)-`)            // 6.12.94-1
)

// kernelOS names the distribution release of a node whose kernel can be judged, or "". Debian before 13
// doesn't put the package's version in the kernel's name.
func kernelOS(i corev1.NodeSystemInfo) string {
	if m := ubuntuImage.FindStringSubmatch(i.OSImage); m != nil && ubuntuKernel.MatchString(i.KernelVersion) {
		return "Ubuntu " + m[1]
	}
	if m := debianImage.FindStringSubmatch(i.OSImage); m != nil && debianKernel.MatchString(i.KernelVersion) {
		return "Debian " + m[1]
	}
	return ""
}

// ubuntuPackage says whether a package builds the kernels of a flavor ("azure", "generic").
func ubuntuPackage(pkg, flavor string) bool {
	base := "linux-" + flavor
	if flavor == "generic" {
		if pkg == "linux" {
			return true
		}
		base = "linux-hwe"
	}
	rest, ok := strings.CutPrefix(pkg, base)
	return ok && (rest == "" || len(rest) > 1 && rest[0] == '-' && rest[1] >= '0' && rest[1] <= '9')
}

// numbers reads the captured version parts.
func numbers(parts []string) []int {
	out := make([]int, len(parts))
	for i, p := range parts {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

// fixedIn returns the version a flaw was fixed in when the kernel is older than that, or "", and
// whether that version needs Ubuntu Pro. Only a version of the very same package line counts, so what
// isn't certain is left out.
func (f kernelFlaw) fixedIn(os, kernel string) (version string, pro bool) {
	for _, x := range f.Fixes {
		if version != "" && x.Pro {
			continue // there is one for everybody
		}
		if x.OS != os {
			continue
		}
		if strings.HasPrefix(os, "Ubuntu") {
			run, fix := ubuntuKernel.FindStringSubmatch(kernel), ubuntuFixed.FindStringSubmatch(x.Version)
			if run != nil && fix != nil && ubuntuPackage(x.Package, run[3]) && run[1] == fix[1] {
				if numbers(run[2:3])[0] >= numbers(fix[2:3])[0] {
					return "", false
				}
				version, pro = fix[1]+"-"+fix[2]+"-"+run[3], x.Pro
			}
			continue
		}
		run, fix := debianKernel.FindStringSubmatch(kernel), debianFixed.FindStringSubmatch(x.Version)
		if run != nil && fix != nil && x.Package == "linux" && slices.Compare(numbers(run[1:]), numbers(fix[1:])) < 0 {
			return strings.Join(fix[1:], "."), false
		}
	}
	return version, pro
}

type kernelProblem struct{ kernel, message string }

// kernelProblems finds the kernels among the nodes that have flaws a newer kernel of the same
// distribution fixes, one entry per kernel.
func kernelProblems(nodes []*corev1.Node, k *kernelFlaws) []kernelProblem {
	if k == nil {
		return nil
	}
	on := map[[2]string][]string{}
	for _, n := range nodes {
		if os := kernelOS(n.Status.NodeInfo); os != "" {
			key := [2]string{os, n.Status.NodeInfo.KernelVersion}
			on[key] = append(on[key], n.Name)
		}
	}
	flaws := slices.Clone(k.Flaws)
	slices.SortStableFunc(flaws, func(a, b kernelFlaw) int { return strings.Compare(b.Added, a.Added) })
	var out []kernelProblem
	for key, names := range on {
		var cves []string
		newest, needsPro := "", false
		for _, f := range flaws {
			if v, pro := f.fixedIn(key[0], key[1]); v != "" {
				cves = append(cves, f.CVE)
				needsPro = needsPro || pro
				if newest == "" || compareNumbers(v, newest) > 0 {
					newest = v
				}
			}
		}
		if len(cves) == 0 {
			continue
		}
		slices.Sort(names)
		if needsPro {
			newest += " (needs Ubuntu Pro)"
		}
		flaw, them := "a flaw", "it"
		if len(cves) > 1 {
			flaw, them = fmt.Sprintf("%d flaws", len(cves)), "them all"
		}
		node := "1 node runs"
		if len(names) > 1 {
			node = fmt.Sprintf("%d nodes run", len(names))
		}
		out = append(out, kernelProblem{key[1], fmt.Sprintf("%s a kernel with %s attackers are known to use (%s). %s fixed %s in %s: upgrade the node image. On %s.",
			node, flaw, someOf(cves, 5), key[0], them, newest, someOf(names, 5))})
	}
	slices.SortFunc(out, func(a, b kernelProblem) int { return strings.Compare(a.kernel, b.kernel) })
	return out
}

func someOf(l []string, n int) string {
	if len(l) > n {
		return fmt.Sprintf("%s and %d more", strings.Join(l[:n], ", "), len(l)-n)
	}
	return strings.Join(l, ", ")
}
