package monitor

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
)

// Failing requests during an upgrade, from the access logs of nginx ingress controllers. The logs are
// read only while someone watches (each answer reads what was written since the last), and only counts
// and the failing requests are kept, in memory. Client addresses and query strings are never kept: a
// query string can hold a token.

const (
	errorsEvery  = 8 * time.Second // no more often than this
	errorsRecent = 5 * time.Minute // "now", and how far back the first read goes
	errorsKept   = time.Hour
	errorsTail   = 5000 // lines per pod and read: a busier pod is counted from its newest ones
	errorsPods   = 30
	errorsGroups = 300
)

// RequestCount counts requests. Errors are the ones answered with a 5xx.
type RequestCount struct {
	Requests int `json:"requests"`
	Errors   int `json:"errors"`
}

func (c *RequestCount) add(o RequestCount) { c.Requests += o.Requests; c.Errors += o.Errors }

// RequestFailure is one kind of failing request, or with Reason what nginx itself wrote about it.
type RequestFailure struct {
	Status  int       `json:"status,omitempty"`
	Method  string    `json:"method,omitempty"`
	Host    string    `json:"host,omitempty"`
	Path    string    `json:"path,omitempty"`
	Service string    `json:"service,omitempty"` // namespace/name, when the log says it
	Reason  string    `json:"reason,omitempty"`
	Count   int       `json:"count"`
	Last    time.Time `json:"last"`
}

// DoorErrors is what the logs of one ingress controller say.
type DoorErrors struct {
	Namespace string                  `json:"namespace"`
	Name      string                  `json:"name"`
	Readable  bool                    `json:"readable"`          // access log lines were found
	Problem   string                  `json:"problem,omitempty"` // why some or all of it can't be read
	Sampled   bool                    `json:"sampled,omitempty"` // too busy to read every line
	Since     time.Time               `json:"since"`
	Recent    RequestCount            `json:"recent"` // the last 5 minutes
	Total     RequestCount            `json:"total"`
	Services  map[string]RequestCount `json:"services"` // the last 5 minutes, by namespace/name
	Failures  []RequestFailure        `json:"failures"`
	Reasons   []RequestFailure        `json:"reasons"`
}

type failureKey struct {
	status                              int
	method, host, path, service, reason string
}

// loggedRequests is what was read from one controller pod so far. It outlives the pod: an upgrade
// replaces the controllers too.
type loggedRequests struct {
	since, last, seen time.Time
	parsed            int
	sampled           time.Time // when there was last too much to read
	problem           string
	minutes           map[int64]map[string]*RequestCount // by minute, then service ("" when unknown)
	failed            map[failureKey]*RequestFailure
}

type requestLog struct {
	mu    sync.Mutex
	at    time.Time
	pods  map[string]*loggedRequests // by UID
	doors map[string]map[string]bool // namespace/name → UIDs
}

// nginxLine is one line of a controller's log. Status 0 with a Reason is from the error log.
type nginxLine struct {
	status                             int
	method, host, path, upstream, note string
}

var (
	accessLine = regexp.MustCompile(`\] "([^"]*)" (\d{3}) (?:\d+|-) `)
	// what ingress-nginx adds to its access log: length, time, [namespace-service-port]
	upstreamName = regexp.MustCompile(`" \d+ [\d.]+ \[([^\]]*)\]`)
	errorLine    = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d \[(?:error|crit|alert|emerg)\] \S+ (?:\*\d+ )?(.*)`)
	errorHost    = regexp.MustCompile(`, host: "([^"]*)"`)
	errorRequest = regexp.MustCompile(`, request: "([^"]*)"`)
)

// knownReasons are the messages of the error log that say why requests fail. Others are left out: some
// modules, like a web application firewall, write client addresses and what was sent into theirs.
var knownReasons = regexp.MustCompile(`^(?:connect\(\) |recv\(\) |send\(\) |readv\(\) |writev\(\) |upstream |no live upstreams|limiting (?:requests|connections)|delaying request|client intended to send too large body|SSL_do_handshake\(\) |peer closed connection|no resolver |could not be resolved|\S+ could not be resolved|\d+ worker_connections are not enough|accept4?\(\) |socket\(\) )`)

var (
	quoted     = regexp.MustCompile(`"[^"]*"?|'[^']*'?`)
	excessPart = regexp.MustCompile(`excess: [\d.]+`)
)

// nginxReason is a message of the error log without what differs from request to request, or "".
func nginxReason(s string) string {
	if !knownReasons.MatchString(s) {
		return ""
	}
	s, _, _ = strings.Cut(s, ", client: ")
	s = quoted.ReplaceAllString(excessPart.ReplaceAllString(s, "excess"), "…")
	s, _, _ = strings.Cut(s, "?")
	return clip(s, 200)
}

func cutRequest(s string) (method, path string) {
	f := strings.Fields(s)
	if len(f) < 2 {
		return "", ""
	}
	path, _, _ = strings.Cut(f[1], "?")
	return f[0], clip(path, 200)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// parseNginx reads the default access log formats of ingress-nginx and of NGINX's own controller,
// JSON access logs with the usual names, and the error log.
func parseNginx(s string) (l nginxLine, ok bool) {
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) != nil {
			return l, false
		}
		get := func(keys ...string) string {
			for _, k := range keys {
				switch v := m[k].(type) {
				case string:
					if v != "" && v != "-" {
						return v
					}
				case float64:
					return strconv.FormatFloat(v, 'f', -1, 64)
				}
			}
			return ""
		}
		l.status, _ = strconv.Atoi(get("status", "response_code", "status_code"))
		if l.status < 100 || l.status > 599 {
			return nginxLine{}, false
		}
		l.method, l.path = cutRequest(get("request"))
		if l.path == "" {
			l.method = get("method", "request_method")
			l.path, _, _ = strings.Cut(get("path", "uri", "request_uri"), "?")
			l.path = clip(l.path, 200)
		}
		l.host = get("host", "vhost", "http_host", "server_name")
		l.upstream = get("proxy_upstream_name", "upstream_name")
		return l, true
	}
	if m := errorLine.FindStringSubmatch(s); m != nil {
		if l.note = nginxReason(m[1]); l.note == "" {
			return nginxLine{}, false
		}
		if h := errorHost.FindStringSubmatch(s); h != nil {
			l.host = h[1]
		}
		if r := errorRequest.FindStringSubmatch(s); r != nil {
			l.method, l.path = cutRequest(r[1])
		}
		return l, true
	}
	m := accessLine.FindStringSubmatch(s)
	if m == nil {
		return l, false
	}
	l.method, l.path = cutRequest(m[1])
	l.status, _ = strconv.Atoi(m[2])
	if u := upstreamName.FindStringSubmatch(s); u != nil {
		l.upstream = u[1]
	}
	return l, l.status >= 100
}

// serviceOf finds the service an upstream named "namespace-service-port" stands for. Dashes make that
// ambiguous, so it is looked up among the known ones ("namespace/name"): the longest that fits.
func serviceOf(upstream string, known []string) string {
	best := ""
	for _, k := range known {
		if len(k) > len(best) && strings.HasPrefix(upstream, strings.Replace(k, "/", "-", 1)+"-") {
			best = k
		}
	}
	return best
}

func newLoggedRequests(now time.Time) *loggedRequests {
	return &loggedRequests{since: now.Add(-errorsRecent), minutes: map[int64]map[string]*RequestCount{}, failed: map[failureKey]*RequestFailure{}}
}

func (p *loggedRequests) add(at time.Time, l nginxLine, known []string) {
	k := failureKey{status: l.status, method: l.method, host: l.host, path: l.path, reason: l.note}
	if l.note == "" {
		p.parsed++
		k.service = serviceOf(l.upstream, known)
		min := at.Unix() / 60
		if p.minutes[min] == nil {
			p.minutes[min] = map[string]*RequestCount{}
		}
		c := p.minutes[min][k.service]
		if c == nil {
			c = &RequestCount{}
			p.minutes[min][k.service] = c
		}
		c.Requests++
		if l.status < 500 {
			return
		}
		c.Errors++
	} else {
		k.method, k.path = "", "" // one entry per reason and host
	}
	f := p.failed[k]
	if f == nil {
		if len(p.failed) >= errorsGroups { // the one not seen for longest makes room
			var old failureKey
			var when time.Time
			for ok, of := range p.failed {
				if when.IsZero() || of.Last.Before(when) {
					old, when = ok, of.Last
				}
			}
			delete(p.failed, old)
		}
		f = &RequestFailure{Status: k.status, Method: k.method, Host: k.host, Path: k.path, Service: k.service, Reason: k.reason}
		p.failed[k] = f
	}
	f.Count++
	if at.After(f.Last) {
		f.Last = at
	}
}

// forget drops what is older than errorsKept.
func (p *loggedRequests) forget(now time.Time) {
	old := now.Add(-errorsKept)
	if p.since.Before(old) {
		p.since = old
	}
	if p.sampled.Before(old) {
		p.sampled = time.Time{}
	}
	maps.DeleteFunc(p.minutes, func(m int64, _ map[string]*RequestCount) bool { return time.Unix((m+1)*60, 0).Before(old) })
	maps.DeleteFunc(p.failed, func(_ failureKey, f *RequestFailure) bool { return f.Last.Before(old) })
}

// doorErrors adds up what the pods of one controller logged.
func doorErrors(ns, name string, pods []*loggedRequests, now time.Time) DoorErrors {
	d := DoorErrors{Namespace: ns, Name: name, Since: now, Services: map[string]RequestCount{}, Failures: []RequestFailure{}, Reasons: []RequestFailure{}}
	failed := map[failureKey]RequestFailure{}
	recent := now.Add(-errorsRecent).Unix() / 60
	for _, p := range pods {
		if p.since.Before(d.Since) {
			d.Since = p.since
		}
		d.Readable = d.Readable || p.parsed > 0
		d.Sampled = d.Sampled || !p.sampled.IsZero()
		d.Problem = firstNonEmpty(d.Problem, p.problem)
		for m, svcs := range p.minutes {
			for s, c := range svcs {
				d.Total.add(*c)
				if m > recent {
					d.Recent.add(*c)
					if s != "" {
						t := d.Services[s]
						t.add(*c)
						d.Services[s] = t
					}
				}
			}
		}
		for k, f := range p.failed {
			t, ok := failed[k]
			if !ok {
				t = *f
			} else {
				t.Count += f.Count
				if f.Last.After(t.Last) {
					t.Last = f.Last
				}
			}
			failed[k] = t
		}
	}
	for _, f := range failed {
		if f.Reason != "" {
			d.Reasons = append(d.Reasons, f)
		} else {
			d.Failures = append(d.Failures, f)
		}
	}
	for _, l := range []*[]RequestFailure{&d.Failures, &d.Reasons} {
		slices.SortFunc(*l, func(a, b RequestFailure) int {
			return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(b.Count, a.Count), strings.Compare(a.Host+a.Path+a.Reason, b.Host+b.Path+b.Reason))
		})
		*l = (*l)[:min(len(*l), 100)]
	}
	return d
}

// controllerContainer is the container of a pod that runs nginx.
func controllerContainer(p *corev1.Pod) string {
	for _, ct := range p.Spec.Containers {
		if strings.Contains(ct.Image, "ingress-nginx") || strings.Contains(ct.Image, "nginx-ingress") {
			return ct.Name
		}
	}
	return ""
}

// UpgradeErrors reads what the nginx ingress controllers of a cluster logged since the last time.
func (m *Manager) UpgradeErrors(ctx context.Context, name string) ([]DoorErrors, error) {
	c, err := m.cluster(name)
	if err != nil {
		return nil, err
	}
	return c.upgradeErrors(ctx), nil
}

func (c *cluster) upgradeErrors(ctx context.Context) []DoorErrors {
	r := &c.requests
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if r.pods == nil {
		r.pods, r.doors = map[string]*loggedRequests{}, map[string]map[string]bool{}
	}
	entries := c.exposure().Entries
	entries = slices.DeleteFunc(entries, func(e ExposureEntry) bool {
		return e.Kind != "controller" || (e.Controller != "ingress-nginx" && e.Controller != "nginx-ingress")
	})
	if now.Sub(r.at) >= errorsEvery {
		c.readRequests(ctx, entries, now)
		r.at = now
	}
	out := []DoorErrors{}
	for _, e := range entries {
		var pods []*loggedRequests
		for uid := range r.doors[e.Namespace+"/"+e.Name] {
			if p := r.pods[uid]; p != nil {
				pods = append(pods, p)
			}
		}
		out = append(out, doorErrors(e.Namespace, e.Name, pods, now))
	}
	return out
}

func (c *cluster) readRequests(ctx context.Context, entries []ExposureEntry, now time.Time) {
	r := &c.requests
	type job struct {
		pod *corev1.Pod
		req *loggedRequests
	}
	jobs, listed, known := []job{}, map[string]bool{}, []string{}
	all, _ := c.pods.List(labels.Everything())
	byName := map[string]*corev1.Pod{}
	for _, p := range all {
		byName[p.Namespace+"/"+p.Name] = p
	}
	for _, e := range entries {
		door := e.Namespace + "/" + e.Name
		for _, ing := range e.Ingresses {
			for _, s := range ing.Services {
				if k := s.Namespace + "/" + s.Name; !slices.Contains(known, k) {
					known = append(known, k)
				}
			}
		}
		for _, w := range e.Workloads {
			for _, ep := range w.Pods {
				p := byName[e.Namespace+"/"+ep.Name]
				if p == nil || controllerContainer(p) == "" || p.Status.Phase == corev1.PodPending {
					continue
				}
				uid := string(p.UID)
				if r.doors[door] == nil {
					r.doors[door] = map[string]bool{}
				}
				r.doors[door][uid] = true
				if listed[uid] || len(jobs) >= errorsPods {
					continue
				}
				listed[uid] = true
				if r.pods[uid] == nil {
					r.pods[uid] = newLoggedRequests(now)
				}
				jobs = append(jobs, job{p, r.pods[uid]})
			}
		}
	}
	// Not cut short when the page that asked goes away: others get this answer too.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for _, j := range jobs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			c.readPodRequests(ctx, j.pod, j.req, known, now)
		})
	}
	wg.Wait()
	for uid, p := range r.pods {
		p.forget(now)
		if listed[uid] {
			p.seen = now
		} else {
			p.problem = "" // it is gone: what it said last no longer matters
			if now.Sub(p.seen) > errorsKept {
				delete(r.pods, uid)
				for _, uids := range r.doors {
					delete(uids, uid)
				}
			}
		}
	}
}

// readFrom is where the next read starts. After a pause, with nobody watching, it goes on from where it
// stopped, so that nothing is missing from the counts.
func (p *loggedRequests) readFrom(now time.Time) time.Time {
	if p.last.IsZero() {
		return now.Add(-errorsRecent)
	}
	if old := now.Add(-errorsKept); p.last.Before(old) {
		return old
	}
	return p.last
}

func (c *cluster) readPodRequests(ctx context.Context, pod *corev1.Pod, p *loggedRequests, known []string, now time.Time) {
	from, lines := p.readFrom(now), 0
	before := p.last
	err := streamLogs(ctx, c.cs, pod.Namespace, LogStream{Pod: pod.Name, Container: controllerContainer(pod)}, LogOptions{Since: from, Tail: errorsTail, Newest: true}, func(l LogLine) {
		lines++
		at, err := time.Parse(time.RFC3339Nano, l.Time)
		if err != nil || !at.After(before) { // since is in whole seconds: some lines come twice
			return
		}
		if at.After(p.last) {
			p.last = at
		}
		if x, ok := parseNginx(l.Text); ok {
			p.add(at, x, known)
		}
	})
	if lines >= errorsTail {
		p.sampled = now
	}
	switch {
	case err == nil:
		p.problem = ""
	case apierrors.IsForbidden(err):
		p.problem = "You don't have access to its logs."
	default:
		p.problem = "Couldn't read the logs of " + pod.Name + " just now."
	}
}
