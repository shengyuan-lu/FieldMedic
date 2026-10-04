package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// Load is the one-minute load average as a share of the cores. Over 100% means
// tasks are waiting for a CPU (or for disk, since Linux counts blocked tasks).
type Load struct{}

func (Load) Name() string { return "load" }

func (Load) Run(context.Context) (Result, error) {
	l, err := sysinfo.ReadLoad()
	if err != nil {
		return Result{}, err
	}
	p := round1(l.PerCPUPct())
	return Result{
		Summary: fmt.Sprintf("Load %.2f on %d cores (%.0f%% of capacity)", l.Load1, l.CPUs, p),
		Data:    map[string]any{UsedPct: p, "load1": l.Load1},
	}, nil
}
