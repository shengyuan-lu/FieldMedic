package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// Inodes watches file slots rather than bytes: millions of tiny files can fill a
// filesystem that still shows free space.
type Inodes struct{ Path string }

func (Inodes) Name() string { return "inodes" }

func (i Inodes) Run(context.Context) (Result, error) {
	d, err := sysinfo.ReadDisk(i.Path)
	if err != nil {
		return Result{}, err
	}
	p := round1(d.InodesUsedPct())
	return Result{
		Summary: fmt.Sprintf("Inodes on %s %.1f%% used", i.Path, p),
		Data:    map[string]any{"path": i.Path, UsedPct: p},
	}, nil
}
