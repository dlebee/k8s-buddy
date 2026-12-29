package monitor

import (
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func rsOf(owner, name, revision string, desired, pods, ready int32) appsv1.ReplicaSet {
	yes := true
	s := appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, Annotations: map[string]string{revisionAnnotation: revision}},
		Spec:   appsv1.ReplicaSetSpec{Replicas: &desired},
		Status: appsv1.ReplicaSetStatus{Replicas: pods, ReadyReplicas: ready}}
	s.Spec.Template.Spec.Containers = []corev1.Container{{Name: "c", Image: "registry.example.com/web:" + revision}}
	if owner != "" {
		s.OwnerReferences = []metav1.OwnerReference{{Kind: "Deployment", Name: owner, UID: "uid-web", Controller: &yes}}
	}
	return s
}

func TestReplicaSetsOf(t *testing.T) {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", UID: "uid-web", Annotations: map[string]string{revisionAnnotation: "10"}}}
	other := rsOf("web", "web-other", "11", 1, 1, 1) // a Deployment of the same name that was deleted
	other.OwnerReferences[0].UID = "uid-old"
	stuck := rsOf("web", "web-10", "10", 2, 0, 0)
	stuck.Status.Conditions = []appsv1.ReplicaSetCondition{{Type: appsv1.ReplicaSetReplicaFailure, Status: "True", Reason: "FailedCreate", Message: "exceeded quota"}}
	got := replicaSetsOf(d, []appsv1.ReplicaSet{rsOf("web", "web-2", "2", 0, 0, 0), rsOf("web", "web-9", "9", 2, 2, 2), other, rsOf("", "bare", "", 1, 1, 1), stuck})
	var names, status []string
	for _, r := range got {
		names, status = append(names, r.Name), append(status, r.Status)
	}
	if want := []string{"web-10", "web-9", "web-2"}; !slices.Equal(names, want) { // by number, not by text
		t.Errorf("got %v, want %v", names, want)
	}
	if want := []string{"FailedCreate", "Ready", emptyReplicaSet}; !slices.Equal(status, want) {
		t.Errorf("got %v, want %v", status, want)
	}
	if !got[0].Current || got[1].Current || got[0].Message != "exceeded quota" || got[1].Images[0] != "registry.example.com/web:9" {
		t.Errorf("got %+v", got)
	}
}

func TestReplicaSetHealth(t *testing.T) {
	for name, c := range map[string]struct {
		desired, pods, ready int32
		status               string
		h                    Health
	}{
		"kept to roll back to": {0, 0, 0, emptyReplicaSet, HealthNeutral},
		"rolling away":         {0, 1, 1, "Scaling down", HealthNeutral},
		"rolling in":           {3, 3, 1, "Not ready", HealthWarn},
		"all there":            {3, 3, 3, "Ready", HealthOK},
	} {
		if s, h := replicaSetHealth(c.desired, c.pods, c.ready, ""); s != c.status || h != c.h {
			t.Errorf("%s: %s %s", name, s, h)
		}
	}
}

func TestReplicaSetTable(t *testing.T) {
	table := &metav1.Table{ColumnDefinitions: []metav1.TableColumnDefinition{{Name: "Name"}, {Name: "Desired"}, {Name: "Age"}},
		Rows: []metav1.TableRow{
			{Cells: []any{"web-1", float64(2), "1d"}, Object: runtime.RawExtension{Raw: []byte(`{"metadata":{"name":"web-1","namespace":"shop","annotations":{"deployment.kubernetes.io/revision":"4"},"ownerReferences":[{"kind":"Deployment","name":"web","controller":true}]},"spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":2}}`)}},
			{Cells: []any{"bare", float64(0), "1d"}, Object: runtime.RawExtension{Raw: []byte(`{"metadata":{"name":"bare","namespace":"shop"},"spec":{"replicas":0},"status":{"replicas":0}}`)}},
		}}
	cols, rows := tableRows(table, genericBuiltins["replicasets"].res)
	if want := []string{"Desired", "Deployment", "Revision"}; !slices.Equal(cols, want) {
		t.Errorf("columns %v, want %v", cols, want)
	}
	if !slices.Equal(rows[0].Cols, []string{"2", "web", "4"}) || rows[0].Status != "Ready" {
		t.Errorf("got %+v", rows[0])
	}
	if !slices.Equal(rows[1].Cols, []string{"0", "", ""}) || rows[1].Status != emptyReplicaSet {
		t.Errorf("got %+v", rows[1])
	}
}
