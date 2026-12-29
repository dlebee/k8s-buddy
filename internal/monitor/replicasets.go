package monitor

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ReplicaSets aren't watched: a Deployment keeps up to ten old, empty ones, which adds up. They are read
// when someone opens their list or a Deployment's ReplicaSets tab.

const (
	revisionAnnotation = "deployment.kubernetes.io/revision"
	emptyReplicaSet    = "Empty" // wants no pods; the page leaves these out of the list at first
)

// ReplicaSetRow is one revision of a Deployment.
type ReplicaSetRow struct {
	Name     string    `json:"name"`
	Revision string    `json:"revision"`
	Current  bool      `json:"current"` // the revision the Deployment is at, or rolling out
	Desired  int32     `json:"desired"`
	Pods     int32     `json:"pods"`
	Ready    int32     `json:"ready"`
	Status   string    `json:"status"`
	Health   Health    `json:"health"`
	Message  string    `json:"message,omitempty"` // why it can't create its pods
	Images   []string  `json:"images"`
	Created  time.Time `json:"created"`
}

// replicaSetHealth tells the ReplicaSets that matter from the ones a Deployment keeps to roll back to.
func replicaSetHealth(desired, pods, ready int32, failure string) (string, Health) {
	switch {
	case failure != "":
		return failure, HealthBad
	case desired == 0 && pods == 0:
		return emptyReplicaSet, HealthNeutral
	case desired == 0:
		return "Scaling down", HealthNeutral
	case ready < desired:
		return "Not ready", HealthWarn
	}
	return "Ready", HealthOK
}

// DeploymentReplicaSets reads a Deployment's ReplicaSets, the newest revision first.
func (m *Manager) DeploymentReplicaSets(ctx context.Context, clusterName, ns, name string) ([]ReplicaSetRow, error) {
	if !validObjectName(ns) || !validObjectName(name) {
		return nil, fmt.Errorf("invalid object reference")
	}
	c, err := m.cluster(clusterName)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d, err := c.cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	list, err := c.cs.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: metav1.FormatLabelSelector(d.Spec.Selector)})
	if err != nil {
		return nil, err
	}
	return replicaSetsOf(d, list.Items), nil
}

func replicaSetsOf(d *appsv1.Deployment, sets []appsv1.ReplicaSet) []ReplicaSetRow {
	out := []ReplicaSetRow{}
	for i := range sets {
		s := &sets[i]
		if o := metav1.GetControllerOf(s); o == nil || o.UID != d.UID {
			continue // of another Deployment with an overlapping selector, or of none
		}
		r := ReplicaSetRow{Name: s.Name, Revision: s.Annotations[revisionAnnotation], Desired: ptrOr(s.Spec.Replicas, 1), Pods: s.Status.Replicas,
			Ready: s.Status.ReadyReplicas, Images: []string{}, Created: s.CreationTimestamp.Time}
		r.Current = r.Revision != "" && r.Revision == d.Annotations[revisionAnnotation]
		failure := ""
		for _, cond := range s.Status.Conditions {
			if cond.Type == appsv1.ReplicaSetReplicaFailure && cond.Status == "True" {
				failure, r.Message = firstNonEmpty(cond.Reason, "Can't create pods"), truncate(cond.Message, 500)
			}
		}
		r.Status, r.Health = replicaSetHealth(r.Desired, r.Pods, r.Ready, failure)
		for _, ct := range s.Spec.Template.Spec.Containers {
			r.Images = append(r.Images, ct.Image)
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ReplicaSetRow) int {
		x, _ := strconv.Atoi(a.Revision)
		y, _ := strconv.Atoi(b.Revision)
		return cmp.Or(cmp.Compare(y, x), b.Created.Compare(a.Created), strings.Compare(a.Name, b.Name))
	})
	return out
}

// rawReplicaSet reads what a ReplicaSet's row in the list needs: its health, owner and revision.
func rawReplicaSet(obj map[string]any) (status string, h Health, owner, revision string) {
	n := func(def float64, path ...string) int32 {
		if v, ok := dig(obj, path...).(float64); ok {
			def = v
		}
		return int32(def)
	}
	failure := ""
	conds, _ := dig(obj, "status", "conditions").([]any)
	for _, x := range conds {
		if cond, ok := x.(map[string]any); ok && str(cond["type"]) == string(appsv1.ReplicaSetReplicaFailure) && str(cond["status"]) == "True" {
			failure = firstNonEmpty(str(cond["reason"]), "Can't create pods")
		}
	}
	status, h = replicaSetHealth(n(1, "spec", "replicas"), n(0, "status", "replicas"), n(0, "status", "readyReplicas"), failure)
	owners, _ := dig(obj, "metadata", "ownerReferences").([]any)
	for _, x := range owners {
		if o, ok := x.(map[string]any); ok && o["controller"] == true {
			owner = str(o["name"])
			if k := str(o["kind"]); k != "Deployment" {
				owner = k + "/" + owner
			}
		}
	}
	return status, h, owner, str(dig(obj, "metadata", "annotations", revisionAnnotation))
}
