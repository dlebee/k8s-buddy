package monitor

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// A line over the cap is cut, not the end of the stream: a collector resuming from its last line
// would otherwise hit the same line forever.
func TestReadLogLinesCutsLongLines(t *testing.T) {
	in := "first\n" + strings.Repeat("x", maxLogLine+500) + "\nlast\r\nno newline"
	var got []string
	if err := readLogLines(context.Background(), strings.NewReader(in), func(s string) { got = append(got, s) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0] != "first" || len(got[1]) != maxLogLine || got[2] != "last" || got[3] != "no newline" {
		t.Fatalf("got %d lines: %q, %d, %q", len(got), got[0], len(got[1]), got[len(got)-1])
	}
}

func TestStartedContainers(t *testing.T) {
	p := &corev1.Pod{Status: corev1.PodStatus{
		InitContainerStatuses: []corev1.ContainerStatus{{Name: "migrate", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}}},
		ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			{Name: "proxy", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}},
			{Name: "worker", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}},
		}}}
	var names []string
	for _, cs := range startedContainers(p) {
		names = append(names, cs.Name)
	}
	if got := strings.Join(names, ","); got != "migrate,app,worker" {
		t.Fatalf("got %s", got)
	}
}
