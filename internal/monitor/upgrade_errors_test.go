package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseNginx(t *testing.T) {
	const head = `192.0.2.7 - - [02/Jan/2026:10:00:00 +0000] `
	for name, c := range map[string]struct {
		line string
		want nginxLine
		ok   bool
	}{
		"ingress-nginx": {head + `"GET /cart?token=abc HTTP/1.1" 502 157 "-" "curl/8.0" 90 0.004 [shop-api-80] [] 10.0.0.9:80 0 0.004 502 0f0f`,
			nginxLine{status: 502, method: "GET", path: "/cart", upstream: "shop-api-80"}, true},
		"NGINX's own controller": {head + `"POST /pay HTTP/2.0" 200 12 "-" "curl/8.0" "-"`, nginxLine{status: 200, method: "POST", path: "/pay"}, true},
		"broken request":         {head + `"" 400 0 "-" "-" 0 0.000 [] [] - - - - 0f0f`, nginxLine{status: 400}, true},
		"JSON": {`{"status":"503","request_method":"GET","request_uri":"/a?b=c","host":"shop.example.com","remote_addr":"192.0.2.7"}`,
			nginxLine{status: 503, method: "GET", path: "/a", host: "shop.example.com"}, true},
		"JSON, number": {`{"status":504,"request":"GET /x?y HTTP/1.1"}`, nginxLine{status: 504, method: "GET", path: "/x"}, true},
		"JSON, other":  {`{"level":"info","msg":"reloaded"}`, nginxLine{}, false},
		"error log": {`2026/01/02 10:00:00 [error] 35#35: *1 connect() failed (111: Connection refused) while connecting to upstream, client: 192.0.2.7, server: shop.example.com, request: "GET /cart?token=abc HTTP/1.1", upstream: "http://10.0.0.9:80/cart?token=abc", host: "shop.example.com"`,
			nginxLine{note: "connect() failed (111: Connection refused) while connecting to upstream", method: "GET", path: "/cart", host: "shop.example.com"}, true},
		"rate limit": {`2026/01/02 10:00:00 [error] 35#35: *7 limiting requests, excess: 20.340 by zone "shop", client: 192.0.2.7, server: shop.example.com, request: "GET / HTTP/1.1", host: "shop.example.com"`,
			nginxLine{note: "limiting requests, excess by zone …", method: "GET", path: "/", host: "shop.example.com"}, true},
		"quoted header": {`2026/01/02 10:00:00 [error] 35#35: *7 upstream sent invalid header: "X-Token: made-up\x00..." while reading response header from upstream, client: 192.0.2.7, host: "shop.example.com"`,
			nginxLine{note: "upstream sent invalid header: … while reading response header from upstream", host: "shop.example.com"}, true},
		"firewall":   {`2026/01/02 10:00:00 [error] 35#35: *7 [client 192.0.2.7] ModSecurity: Access denied with code 403 (phase 2). Matched "Operator" against variable "ARGS:password" (Value: "made-up"), client: 192.0.2.7, host: "shop.example.com"`, nginxLine{}, false},
		"controller": {`I0102 10:00:00.000000       7 controller.go:190] "Configuration changes detected, backend reload required"`, nginxLine{}, false},
	} {
		if got, ok := parseNginx(c.line); ok != c.ok || (ok && got != c.want) {
			t.Errorf("%s: got %+v %v, want %+v", name, got, ok, c.want)
		}
	}
}

func TestServiceOf(t *testing.T) {
	known := []string{"shop/api", "shop/api-v2", "shop-api/v2"}
	for up, want := range map[string]string{"shop-api-80": "shop/api", "shop-api-v2-http": "shop/api-v2", "upstream-default-backend": "", "": ""} {
		if got := serviceOf(up, known); got != want {
			t.Errorf("%s: got %q, want %q", up, got, want)
		}
	}
}

func TestDoorErrors(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	known := []string{"shop/api"}
	old, a := newLoggedRequests(now.Add(-20*time.Minute)), newLoggedRequests(now) // old: a controller pod that was replaced
	fail := nginxLine{status: 502, method: "GET", path: "/cart", upstream: "shop-api-80"}
	old.add(now.Add(-20*time.Minute), fail, known)
	for range 3 {
		a.add(now.Add(-time.Minute), nginxLine{status: 200, method: "GET", path: "/", upstream: "shop-api-80"}, known)
	}
	a.add(now.Add(-time.Minute), nginxLine{status: 404, method: "GET", path: "/no"}, known) // not the cluster's fault
	a.add(now.Add(-time.Minute), fail, known)
	a.add(now.Add(-time.Minute), nginxLine{note: "connect() failed", method: "GET", path: "/cart", host: "shop.example.com"}, known)
	d := doorErrors("edge", "nginx", []*loggedRequests{old, a}, now)
	if d.Recent != (RequestCount{5, 1}) || d.Total != (RequestCount{6, 2}) || d.Services["shop/api"] != (RequestCount{4, 1}) || !d.Readable {
		t.Errorf("counts: %+v", d)
	}
	if len(d.Failures) != 1 || d.Failures[0].Count != 2 || d.Failures[0].Service != "shop/api" || !d.Failures[0].Last.Equal(now.Add(-time.Minute)) {
		t.Errorf("failures: %+v", d.Failures)
	}
	if len(d.Reasons) != 1 || d.Reasons[0].Reason != "connect() failed" {
		t.Errorf("reasons: %+v", d.Reasons)
	}
	if e := doorErrors("edge", "nginx", []*loggedRequests{newLoggedRequests(now)}, now); e.Readable {
		t.Error("a controller without access log lines must not look like one without errors")
	}
	for i := range errorsGroups + 50 {
		a.add(now, nginxLine{status: 500, method: "GET", path: fmt.Sprintf("/%d", i)}, known)
	}
	if len(a.failed) != errorsGroups {
		t.Errorf("%d failures kept, want %d", len(a.failed), errorsGroups)
	}
	a.forget(now.Add(2 * errorsKept))
	if len(a.failed)+len(a.minutes) != 0 {
		t.Errorf("old entries are kept: %d, %d", len(a.failed), len(a.minutes))
	}
	if s := clip(strings.Repeat("é", 300), 200); len([]rune(s)) != 201 {
		t.Errorf("clip: %d", len([]rune(s)))
	}
}

func TestReadFrom(t *testing.T) {
	now := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	p := newLoggedRequests(now)
	for name, c := range map[string]struct{ last, want time.Time }{
		"first read":           {time.Time{}, now.Add(-errorsRecent)},
		"right after":          {now.Add(-10 * time.Second), now.Add(-10 * time.Second)},
		"after a 20 min pause": {now.Add(-20 * time.Minute), now.Add(-20 * time.Minute)},
		"after a long pause":   {now.Add(-5 * time.Hour), now.Add(-errorsKept)},
	} {
		if p.last = c.last; !p.readFrom(now).Equal(c.want) {
			t.Errorf("%s: from %v, want %v", name, p.readFrom(now), c.want)
		}
	}
	p.sampled = now
	if p.forget(now.Add(2 * errorsKept)); !p.sampled.IsZero() {
		t.Error("a pod that was busy once must not count as sampled for ever")
	}
}
