package checks

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func TestOOMCountsNewKillsInWindow(t *testing.T) {
	total := uint64(5) // kills before FieldMedic started don't count
	o := &OOM{Window: 10 * time.Minute, Count: func() (uint64, error) { return total, nil }}
	recent := func() float64 {
		t.Helper()
		r, err := o.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return r.Data[RecentKills].(float64)
	}
	if got := recent(); got != 0 {
		t.Fatalf("first reading: %v", got)
	}
	total = 7
	if got := recent(); got != 2 {
		t.Fatalf("after two kills: %v", got)
	}
	if got := recent(); got != 2 {
		t.Fatalf("kills should stay in the window: %v", got)
	}
	o.kills[0] = time.Now().Add(-11 * time.Minute)
	if got := recent(); got != 1 {
		t.Fatalf("an old kill should leave the window: %v", got)
	}
	if b := Breaches("oom", Result{Data: map[string]any{RecentKills: 1.0}}); len(b) != 1 || b[0].String() != "1" {
		t.Fatalf("breaches %+v", b)
	}
}

func TestOOMCountError(t *testing.T) {
	o := &OOM{Window: time.Minute, Count: func() (uint64, error) { return 0, errors.New("no vmstat") }}
	if _, err := o.Run(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestInodes(t *testing.T) {
	r, err := Inodes{Path: "/"}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Data[UsedPct].(float64); p < 0 || p > 100 || r.Data["path"] != "/" {
		t.Fatalf("got %+v", r)
	}
}

func TestProcChecks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	for _, c := range []Check{Load{}, Swap{}, Memory{}} {
		r, err := c.Run(context.Background())
		if err != nil {
			t.Fatalf("%s: %v", c.Name(), err)
		}
		if _, ok := r.Data[UsedPct].(float64); !ok || r.Summary == "" {
			t.Fatalf("%s: %+v", c.Name(), r)
		}
	}
}

func TestEveryCheckHasThresholds(t *testing.T) {
	for _, c := range All() {
		if len(Thresholds[c.Name()]) == 0 {
			t.Errorf("%s has no threshold", c.Name())
		}
	}
}

func TestThresholdString(t *testing.T) {
	if s := (Threshold{Metric: UsedPct, Max: 85}).String(); s != "85%" {
		t.Fatal(s)
	}
	if s := (Threshold{Metric: RecentKills, Max: 1}).String(); s != "1" {
		t.Fatal(s)
	}
}
