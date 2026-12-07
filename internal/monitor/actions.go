package monitor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
)

// ObjectEvent is one Kubernetes event about an object, Normal or Warning.
type ObjectEvent struct {
	Type    string    `json:"type"`
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Object  string    `json:"object"` // e.g. "pod/api-7d9f-x2k4"
	Count   int32     `json:"count"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
	Source  string    `json:"source,omitempty"`
}

var workloadKinds = map[string]string{"deployments": "Deployment", "statefulsets": "StatefulSet", "daemonsets": "DaemonSet", "jobs": "Job"}

const maxObjectEvents = 500

// ObjectEvents reads, right now, every event about a pod, or about a workload and the ReplicaSets
// and pods it runs. The background watch only keeps warnings; this one includes Normal events
// (scheduled, pulled, started, killed...) so a pod's story reads in order.
func (m *Manager) ObjectEvents(clusterName, kind, ns, name string) ([]ObjectEvent, error) {
	k8sKind, ok := workloadKinds[kind]
	if kind == "pods" {
		k8sKind, ok = "Pod", true
	}
	if !ok {
		return nil, fmt.Errorf("events are only available for pods and workloads")
	}
	if !validObjectName(ns) || !validObjectName(name) {
		return nil, fmt.Errorf("invalid object reference")
	}
	c, err := m.cluster(clusterName)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	opts := metav1.ListOptions{Limit: 2000}
	if k8sKind == "Pod" {
		opts.FieldSelector = fields.Set{"involvedObject.kind": "Pod", "involvedObject.name": name}.String()
	}
	list, err := c.cs.CoreV1().Events(ns).List(ctx, opts)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{k8sKind + "/" + name: true}
	if k8sKind != "Pod" {
		pods, _ := c.pods.Pods(ns).List(labels.Everything())
		for _, p := range pods {
			if podBelongsTo(p, k8sKind, name) {
				mine["Pod/"+p.Name] = true
			}
		}
	}
	out := []ObjectEvent{}
	for i := range list.Items {
		e := &list.Items[i]
		io := e.InvolvedObject
		if !mine[io.Kind+"/"+io.Name] && !(k8sKind == "Deployment" && io.Kind == "ReplicaSet" && strings.HasPrefix(io.Name, name+"-")) {
			continue
		}
		count := e.Count
		if e.Series != nil && e.Series.Count > count {
			count = e.Series.Count
		}
		first := e.FirstTimestamp.Time
		if first.IsZero() {
			first = firstNonZero(e.EventTime.Time, e.CreationTimestamp.Time)
		}
		out = append(out, ObjectEvent{
			Type: e.Type, Reason: e.Reason, Message: truncate(e.Message, 1000),
			Object: strings.ToLower(io.Kind) + "/" + io.Name, Count: max(count, 1),
			First: first, Last: eventTime(e), Source: firstNonEmpty(e.Source.Component, e.ReportingController),
		})
	}
	slices.SortFunc(out, func(a, b ObjectEvent) int { return b.Last.Compare(a.Last) })
	if len(out) > maxObjectEvents {
		out = out[:maxObjectEvents]
	}
	return out, nil
}

func firstNonZero(ts ...time.Time) time.Time {
	for _, t := range ts {
		if !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// podBelongsTo reports whether a pod is run by the given workload.
func podBelongsTo(p *corev1.Pod, kind, name string) bool {
	for _, o := range p.OwnerReferences {
		if o.Controller == nil || !*o.Controller {
			continue
		}
		if kind == "Deployment" {
			h := p.Labels["pod-template-hash"]
			return o.Kind == "ReplicaSet" && h != "" && o.Name == name+"-"+h
		}
		return o.Kind == kind && o.Name == name
	}
	return false
}

// DeletePod deletes one pod, as `kubectl delete pod` does: its controller, if any, starts a new one.
func (m *Manager) DeletePod(clusterName, ns, name string) error {
	if !validObjectName(ns) || !validObjectName(name) {
		return fmt.Errorf("invalid pod reference")
	}
	c, err := m.cluster(clusterName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return c.cs.CoreV1().Pods(ns).Delete(ctx, name, metav1.DeleteOptions{})
}

const maxScaleReplicas = 1000

// Scale sets a Deployment's or StatefulSet's replica count through its scale subresource and
// returns the count it had before.
func (m *Manager) Scale(clusterName, kind, ns, name string, replicas int32) (int32, error) {
	if kind != "deployments" && kind != "statefulsets" {
		return 0, fmt.Errorf("only deployments and statefulsets can be scaled here")
	}
	if replicas < 0 || replicas > maxScaleReplicas {
		return 0, fmt.Errorf("replicas must be between 0 and %d", maxScaleReplicas)
	}
	if !validObjectName(ns) || !validObjectName(name) {
		return 0, fmt.Errorf("invalid object reference")
	}
	c, err := m.cluster(clusterName)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	apps := c.cs.AppsV1()
	if kind == "deployments" {
		s, err := apps.Deployments(ns).GetScale(ctx, name, metav1.GetOptions{})
		if err != nil {
			return 0, err
		}
		prev := s.Spec.Replicas
		s.Spec.Replicas = replicas
		_, err = apps.Deployments(ns).UpdateScale(ctx, name, s, metav1.UpdateOptions{})
		return prev, err
	}
	s, err := apps.StatefulSets(ns).GetScale(ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	prev := s.Spec.Replicas
	s.Spec.Replicas = replicas
	_, err = apps.StatefulSets(ns).UpdateScale(ctx, name, s, metav1.UpdateOptions{})
	return prev, err
}
