package checks

import "testing"

func TestBreaches(t *testing.T) {
	Thresholds["test"] = []Threshold{{Metric: "pct", Max: 80}}
	defer delete(Thresholds, "test")

	for _, tc := range []struct {
		data map[string]any
		want int
	}{
		{map[string]any{"pct": 79.9}, 0},
		{map[string]any{"pct": 80.0}, 1},
		{map[string]any{"other": 99.0}, 0},
	} {
		if got := Breaches("test", Result{Data: tc.data}); len(got) != tc.want {
			t.Errorf("%v: got %d breaches, want %d", tc.data, len(got), tc.want)
		}
	}
}

func TestLoadCountsOnlyWhileContended(t *testing.T) {
	for contended, want := range map[float64]int{0: 0, 1: 1} {
		r := Result{Data: map[string]any{UsedPct: 300.0, Contended: contended}}
		if got := Breaches("load", r); len(got) != want {
			t.Errorf("contended=%v: %d breaches, want %d", contended, len(got), want)
		}
	}
}
