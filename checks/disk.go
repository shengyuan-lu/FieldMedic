package checks

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// Disk watches the host filesystem at Path, read through Root.
type Disk struct{ Path, Root string }

func (Disk) Name() string { return "disk" }

func (d Disk) Run(context.Context) (Result, error) {
	info, err := host.ReadDisk(filepath.Join(cmp.Or(d.Root, "/"), d.Path))
	if err != nil {
		return Result{}, err
	}
	p := round1(info.UsedPct())
	return Result{
		Summary: fmt.Sprintf("Disk %s %.1f%% used", d.Path, p),
		Data:    map[string]any{"path": d.Path, UsedPct: p},
	}, nil
}
