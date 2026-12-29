package monitor

import (
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// TrafficDoor is a way in from outside the cluster and what is behind it, for the galaxy. It says where
// a request could go, from addresses and pod readiness: no traffic is sent or measured.
type TrafficDoor struct {
	Kind      string           `json:"kind"` // controller | gateway | lb | nodeport
	Namespace string           `json:"namespace"`
	Name      string           `json:"name"`
	Addresses []string         `json:"addresses"`
	DNS       []string         `json:"dns,omitempty"` // names given to its load balancer
	Internal  bool             `json:"internal,omitempty"`
	Problem   string           `json:"problem,omitempty"` // why nothing gets in
	Ready     int              `json:"ready"`
	Total     int              `json:"total"`
	Pods      []string         `json:"pods"` // UIDs of its ready pods
	Services  []TrafficService `json:"services"`
}

type TrafficService struct {
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Ingresses []string `json:"ingresses"` // the ingresses or routes that lead to it
	URLs      []string `json:"urls"`      // where its ingresses answer
	Missing   bool     `json:"missing,omitempty"`
	Total     int      `json:"total"` // 0: scaled to nothing, or its pods aren't in this cluster
	Pods      []string `json:"pods"`  // UIDs of its ready pods
}

// lbNames are the DNS names a load balancer service asks for: from external-dns, and the label Azure
// puts in front of its own domain for the region. They come from annotations; nothing is looked up.
func lbNames(s *corev1.Service, region string) []string {
	if s.Spec.Type != corev1.ServiceTypeLoadBalancer {
		return nil
	}
	var names []string
	for _, n := range strings.Split(s.Annotations["external-dns.alpha.kubernetes.io/hostname"], ",") {
		if n = strings.TrimSuffix(strings.TrimSpace(n), "."); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	label := strings.TrimSpace(s.Annotations["service.beta.kubernetes.io/azure-dns-label-name"])
	if label != "" && region != "" && !isInternalLB(s) { // it belongs to a public address
		domain := "cloudapp.azure.com"
		switch {
		case strings.HasPrefix(region, "china"):
			domain = "cloudapp.chinacloudapi.cn"
		case strings.HasPrefix(region, "usgov"), strings.HasPrefix(region, "usdod"):
			domain = "cloudapp.usgovcloudapi.net"
		}
		names = append(names, label+"."+region+"."+domain)
	}
	return names
}

// nameDoors gives the doors that are load balancer services their DNS names.
func nameDoors(doors []TrafficDoor, svcs []*corev1.Service, nodes []*corev1.Node) {
	region := ""
	for _, n := range nodes {
		region = firstNonEmpty(region, strings.ToLower(n.Labels["topology.kubernetes.io/region"]))
	}
	at := map[string]*corev1.Service{}
	for _, s := range svcs {
		at[s.Namespace+"/"+s.Name] = s
	}
	for i, d := range doors {
		if s := at[d.Namespace+"/"+d.Name]; s != nil && d.Kind != "gateway" {
			doors[i].DNS = lbNames(s, region)
		}
	}
}

// trafficDoors turns the exposure map into doors. used holds the UIDs of all the pods it goes through.
func trafficDoors(entries []ExposureEntry, pods []*corev1.Pod) (doors []TrafficDoor, used map[string]bool) {
	doors, used = []TrafficDoor{}, map[string]bool{}
	byName := map[string][]*corev1.Pod{}
	for _, p := range pods {
		byName[p.Name] = append(byName[p.Name], p)
	}
	resolve := func(ns string, ws []ExposureWorkload) (ready []string, total int) {
		ready = []string{}
		for _, w := range ws {
			total += w.Total
			for _, p := range w.Pods {
				list := byName[p.Name]
				i := slices.IndexFunc(list, func(x *corev1.Pod) bool { return x.Namespace == ns })
				if i < 0 && len(list) == 1 { // a gateway's pods can run in another namespace
					i = 0
				}
				if i < 0 {
					continue
				}
				id := string(list[i].UID)
				used[id] = true
				if p.Ready && list[i].DeletionTimestamp == nil && !slices.Contains(ready, id) {
					ready = append(ready, id)
				}
			}
		}
		return ready, total
	}
	for _, e := range entries {
		if e.Kind == "class" {
			continue // nothing outside reaches it
		}
		d := TrafficDoor{Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, Addresses: e.Addresses, Internal: e.Internal, Problem: e.Problem, Services: []TrafficService{}}
		d.Pods, d.Total = resolve(e.Namespace, e.Workloads)
		d.Ready = len(d.Pods)
		switch {
		case d.Problem != "":
		case len(e.Addresses) == 0 && e.Type != string(corev1.ServiceTypeNodePort):
			d.Problem = "It has no address."
		case d.Ready == 0 && (d.Total > 0 || e.Kind != "gateway"): // a gateway may be run from elsewhere
			d.Problem = "None of its pods is ready."
		}
		at := map[string]int{}
		for _, ing := range e.Ingresses {
			for _, s := range ing.Services {
				k := s.Namespace + "/" + s.Name
				i, ok := at[k]
				if !ok {
					i = len(d.Services)
					at[k] = i
					t := TrafficService{Namespace: s.Namespace, Name: s.Name, Ingresses: []string{}, URLs: []string{}, Missing: s.Missing}
					t.Pods, t.Total = resolve(s.Namespace, s.Workloads)
					d.Services = append(d.Services, t)
				}
				if !slices.Contains(d.Services[i].Ingresses, ing.Name) {
					d.Services[i].Ingresses = append(d.Services[i].Ingresses, ing.Name)
				}
				for _, h := range ing.Hosts {
					if h == "" || h == "*" {
						continue // any name: there is no URL to show
					}
					u := "http://" + h
					if ing.TLS {
						u = "https://" + h
					}
					if !slices.Contains(d.Services[i].URLs, u) {
						d.Services[i].URLs = append(d.Services[i].URLs, u)
					}
				}
			}
		}
		doors = append(doors, d)
	}
	return doors, used
}
