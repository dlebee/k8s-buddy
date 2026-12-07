package monitor

import (
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Without access to Helm's storage secrets, a release's "updated" time comes from its objects.
// A Deployment created long ago and upgraded today must show today, not its creation time.
func TestHelmFallbackUsesLastHelmWrite(t *testing.T) {
	created := time.Date(2026, 8, 31, 10, 0, 0, 0, time.UTC)
	upgraded := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	scaled := upgraded.Add(time.Hour)
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: "api", Namespace: "shop", UID: "uid-api", CreationTimestamp: metav1.NewTime(created),
		Labels:      map[string]string{"app.kubernetes.io/managed-by": "Helm"},
		Annotations: map[string]string{"meta.helm.sh/release-name": "shop", "meta.helm.sh/release-namespace": "shop"},
		ManagedFields: []metav1.ManagedFieldsEntry{
			{Manager: "helm", Time: &metav1.Time{Time: created}},
			{Manager: "helm", Time: &metav1.Time{Time: upgraded}},
			{Manager: "kubectl", Time: &metav1.Time{Time: scaled}}, // not an upgrade
		},
	}}
	c := newCluster("a", "https://a.example.com", nil, nil)
	if _, err := c.stripManagedFields(d); err != nil {
		t.Fatal(err)
	}
	if d.ManagedFields != nil {
		t.Fatal("managedFields kept")
	}
	got, ok := c.helmWrites.Load(d.UID)
	if !ok || !got.(time.Time).Equal(upgraded) {
		t.Fatalf("helm write time = %v, want %v", got, upgraded)
	}
}
