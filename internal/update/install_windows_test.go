package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindPlaceWindows(t *testing.T) {
	for exe, kind := range map[string]string{
		`C:\Program Files\k8s-buddy\k8s-buddy.exe`: "msi",
		`c:\program files\K8S-buddy\k8s-buddy.exe`: "msi",
		`C:\Program Files\tools\k8s-buddy.exe`:     "exe",
		`D:\tools\k8s-buddy\k8s-buddy.exe`:         "exe",
	} {
		if p, err := findPlace("windows", exe, `C:\Program Files`); err != nil || p.kind != kind || p.target != exe {
			t.Errorf("%s: %+v, %v", exe, p, err)
		}
	}
}

// A file Windows trusts isn't enough: it must be signed by k8s-buddy's developer.
func TestVerifySignerRefusesOthers(t *testing.T) {
	unsigned := filepath.Join(t.TempDir(), "a.exe")
	if err := os.WriteFile(unsigned, []byte("MZ not signed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifySigner(t.Context(), unsigned); err == nil {
		t.Error("accepted an unsigned file")
	}
	edge := filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`)
	if _, err := os.Stat(edge); err != nil {
		t.Skip("no Edge here to try")
	}
	if err := verifySigner(t.Context(), edge); err == nil || !strings.Contains(err.Error(), "Microsoft Corporation") {
		t.Errorf("Edge: %v", err)
	}
}

func TestPlanSurvivesTheFile(t *testing.T) {
	b, err := json.Marshal(plan{upgrade: upgrade{From: "0.1.16", To: "0.1.17", File: `C:\a b\x.msi`, Args: []string{"--open"}}, Kind: "msi", Exe: `C:\x.exe`, PID: 7})
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	if err := json.Unmarshal(b, &p); err != nil || p.File != `C:\a b\x.msi` || p.To != "0.1.17" || p.Kind != "msi" || p.PID != 7 || len(p.Args) != 1 {
		t.Fatalf("%+v, %v", p, err)
	}
}
