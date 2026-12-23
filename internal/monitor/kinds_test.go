package monitor

import "testing"

// Every kind in the sidebar must resolve to something listable: a dedicated kind or a built-in
// generic one with a label and an API resource.
func TestKindsAllResolve(t *testing.T) {
	for _, k := range Kinds() {
		if k.Label == "" {
			t.Errorf("kind %q in section %q has no label", k.ID, k.Section)
		}
		if _, ok := kinds[k.ID]; ok {
			continue
		}
		g, ok := genericBuiltins[k.ID]
		if !ok || g.res.Resource == "" || g.res.Kind == "" || g.res.Version == "" {
			t.Errorf("kind %q is neither a dedicated nor a complete generic kind: %+v", k.ID, g)
		}
	}
}

func TestAccessKinds(t *testing.T) {
	want := map[string]struct {
		group, kind string
		namespaced  bool
	}{
		"serviceaccounts":     {"", "ServiceAccount", true},
		"roles":               {"rbac.authorization.k8s.io", "Role", true},
		"rolebindings":        {"rbac.authorization.k8s.io", "RoleBinding", true},
		"clusterroles":        {"rbac.authorization.k8s.io", "ClusterRole", false},
		"clusterrolebindings": {"rbac.authorization.k8s.io", "ClusterRoleBinding", false},
	}
	inAccess := map[string]bool{}
	for _, k := range Kinds() {
		if k.Section == "Access" {
			inAccess[k.ID] = true
		}
	}
	for id, w := range want {
		if !inAccess[id] {
			t.Errorf("%s is not in the Access section", id)
		}
		g, ok := genericFor(id)
		if !ok {
			t.Errorf("genericFor(%q) not found", id)
			continue
		}
		if g.res.Group != w.group || g.res.Kind != w.kind || g.res.Namespaced != w.namespaced {
			t.Errorf("%s = %+v, want group %q kind %q namespaced %v", id, g.res, w.group, w.kind, w.namespaced)
		}
	}
}
