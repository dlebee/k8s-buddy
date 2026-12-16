package ui

import "testing"

func TestZoomOf(t *testing.T) {
	for in, want := range map[int]float64{0: 1, 100: 1, 67: 0.67, 125: 1.25, 200: 2, 30: 1, 250: 1} {
		if got := zoomOf(in); got != want {
			t.Errorf("zoomOf(%d) = %v, want %v", in, got, want)
		}
	}
}
