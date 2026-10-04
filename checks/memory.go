package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type Memory struct{}

func (Memory) Name() string { return "memory" }

func (Memory) Run(context.Context) (Result, error) {
	m, err := sysinfo.ReadMemory()
	if err != nil {
		return Result{}, err
	}
	p := round1(m.UsedPct())
	return Result{
		Summary: fmt.Sprintf("Memory %.1f%% used", p),
		Data:    map[string]any{"used_pct": p, "total_bytes": m.TotalBytes},
	}, nil
}
