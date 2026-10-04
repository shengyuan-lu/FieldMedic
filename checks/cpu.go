package checks

import (
	"context"
	"fmt"
	"time"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type CPU struct{ Sample time.Duration }

func (CPU) Name() string { return "cpu" }

func (c CPU) Run(ctx context.Context) (Result, error) {
	p, err := sysinfo.CPUUsedPct(ctx, c.Sample)
	if err != nil {
		return Result{}, err
	}
	p = round1(p)
	return Result{
		Summary: fmt.Sprintf("CPU %.1f%% busy", p),
		Data:    map[string]any{"used_pct": p},
	}, nil
}
