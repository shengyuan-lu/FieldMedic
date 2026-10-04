package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type Disk struct{ Path string }

func (Disk) Name() string { return "disk" }

func (d Disk) Run(context.Context) (Result, error) {
	info, err := sysinfo.ReadDisk(d.Path)
	if err != nil {
		return Result{}, err
	}
	p := round1(info.UsedPct())
	return Result{
		Summary: fmt.Sprintf("Disk %s %.1f%% used", d.Path, p),
		Data:    map[string]any{"path": d.Path, "used_pct": p},
	}, nil
}
