//go:build linux && purego

package ui

import (
	"regexp"
	"testing"
)

// What xdg-desktop-portal accepts: a dash only in the last part, and no part that starts with a digit.
var portalID = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*\.)+[A-Za-z_][A-Za-z0-9_-]*$`)

func TestApplicationID(t *testing.T) {
	a, b := applicationID("/home/a/.config/k8s-buddy"), applicationID("/tmp/other")
	for _, id := range []string{a, b} {
		if !portalID.MatchString(id) {
			t.Errorf("the portal doesn't accept %q", id)
		}
	}
	if a == b {
		t.Errorf("two data dirs share the ID %q", a)
	}
	if a != applicationID("/home/a/.config/k8s-buddy") {
		t.Error("the same data dir got another ID")
	}
}
