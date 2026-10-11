package checks

import (
	"context"
	"fmt"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// Load is the one-minute load average as a share of the cores. Over 100% means
// tasks are waiting for a CPU (or for disk, since Linux counts blocked tasks).
// It also reports whether anything is actually contended: on a small VM the
// average jumps while the CPUs sit idle, and that needs no repair.
type Load struct{ Sample time.Duration }

// Contended is the Result.Data key that is 1 when the CPUs or disks are busy enough
// for a high load to matter, else 0.
const Contended = "contended"

// The busy shares at which high load is real contention rather than short tasks
// piling up between ticks.
const (
	contendedCPUPct    = 50
	contendedIOWaitPct = 20
)

func cores(n int) string {
	if n == 1 {
		return "1 core"
	}
	return fmt.Sprintf("%d cores", n)
}

func (Load) Name() string { return "load" }

func (c Load) Run(ctx context.Context) (Result, error) {
	l, err := host.ReadLoad()
	if err != nil {
		return Result{}, err
	}
	cpu, q, err := host.SampleCPU(ctx, c.Sample)
	if err != nil {
		return Result{}, err
	}
	contended := 0.0
	if cpu.Busy() >= contendedCPUPct || cpu.IOWait >= contendedIOWaitPct || q.Blocked > 0 {
		contended = 1
	}
	p := round1(l.PerCPUPct())
	return Result{
		Summary: fmt.Sprintf("Load %.2f on %s (%.0f%% of capacity), CPU %.0f%% busy, %.0f%% waiting on disk, %d blocked",
			l.Load1, cores(l.CPUs), p, cpu.Busy(), cpu.IOWait, q.Blocked),
		Data: map[string]any{UsedPct: p, "load1": l.Load1, Contended: contended},
	}, nil
}
