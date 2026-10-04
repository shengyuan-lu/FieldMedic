package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type Swap struct{}

func (Swap) Name() string { return "swap" }

func (Swap) Run(context.Context) (Result, error) {
	m, err := sysinfo.ReadMemory()
	if err != nil {
		return Result{}, err
	}
	if m.SwapTotalBytes == 0 {
		return Result{Summary: "No swap configured", Data: map[string]any{UsedPct: 0.0}}, nil
	}
	p := round1(m.SwapUsedPct())
	return Result{
		Summary: fmt.Sprintf("Swap %.1f%% used", p),
		Data:    map[string]any{UsedPct: p, "total_bytes": m.SwapTotalBytes},
	}, nil
}
