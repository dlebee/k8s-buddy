package monitor

import (
	"slices"
	"testing"
)

func TestAzLoginEnv(t *testing.T) {
	base := []string{"PATH=C:\\az", "AZURE_CONFIG_DIR=C:\\cfg"}
	if env := azLoginEnv("darwin", base); env != nil {
		t.Fatalf("macOS: az login should inherit the environment unchanged, got %v", env)
	}
	env := azLoginEnv("windows", base)
	want := append(slices.Clone(base), "AZURE_CORE_ENABLE_BROKER_ON_WINDOWS=false")
	if !slices.Equal(env, want) {
		t.Fatalf("windows: got %v, want %v", env, want)
	}
	if len(base) != 2 {
		t.Fatal("the caller's environment slice was changed")
	}
}
