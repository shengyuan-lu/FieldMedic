package checks

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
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
	r, err := Inodes{}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := r.Data[UsedPct].(float64); p < 0 || p > 100 || r.Data["path"] == "" {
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

func TestContainers(t *testing.T) {
	list := []host.Container{
		{Name: "web", State: "running", Health: "unhealthy"},
		{Name: "db", State: "running", Health: "healthy"},
		{Name: "job", State: "exited", ExitCode: 0},
		{Name: "worker", State: "restarting"},
	}
	c := Containers{List: func(context.Context) ([]host.Container, error) { return list, nil }}
	r, err := c.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Data[Failing] != 2.0 || r.Summary != "2 of 4 containers failing: web unhealthy, worker restarting" {
		t.Fatalf("got %+v", r)
	}
	if len(Breaches("containers", r)) != 1 {
		t.Fatal("two failing containers should breach")
	}
	list = list[1:3]
	if r, _ := c.Run(context.Background()); r.Data[Failing] != 0.0 || r.Summary != "All 2 containers OK" {
		t.Fatalf("got %+v", r)
	}
	c.List = func(context.Context) ([]host.Container, error) { return nil, errors.New("proxy down") }
	if _, err := c.Run(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestEveryCheckHasThresholds(t *testing.T) {
	for _, c := range append(All(""), Containers{}) {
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

// Inside a container the host is mounted elsewhere; the checks must read it there
// and still report the host's path.
func TestDiskChecksReadThroughRoot(t *testing.T) {
	root := t.TempDir()
	for _, c := range []Check{Disk{Root: root}, Inodes{Root: root}} {
		if r, err := c.Run(context.Background()); err != nil || r.Data["path"] != "/" {
			t.Errorf("%s: %+v, %v", c.Name(), r, err)
		}
	}
	for _, c := range []Check{Disk{Root: root + "/missing"}, Inodes{Root: root + "/missing"}} {
		if _, err := c.Run(context.Background()); err == nil {
			t.Errorf("%s ignored its root", c.Name())
		}
	}
}

func TestFullestFilesystem(t *testing.T) {
	list := []host.Filesystem{
		{Path: "/", UsedBytes: 20, AvailBytes: 80, Inodes: 100, InodesFree: 10},
		{Path: "/data", UsedBytes: 95, AvailBytes: 5, Inodes: 100, InodesFree: 90},
	}
	if f, p := fullest(list, host.Disk.UsedPct); f.Path != "/data" || p != 95 {
		t.Fatalf("space: %s %v", f.Path, p)
	}
	if f, p := fullest(list, host.Disk.InodesUsedPct); f.Path != "/" || p != 90 {
		t.Fatalf("inodes: %s %v", f.Path, p)
	}
}
