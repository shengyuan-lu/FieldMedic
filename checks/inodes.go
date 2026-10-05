package checks

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// Inodes watches file slots rather than bytes: millions of tiny files can fill a
// filesystem that still shows free space.
type Inodes struct{ Path, Root string }

func (Inodes) Name() string { return "inodes" }

func (i Inodes) Run(context.Context) (Result, error) {
	d, err := host.ReadDisk(filepath.Join(cmp.Or(i.Root, "/"), i.Path))
	if err != nil {
		return Result{}, err
	}
	p := round1(d.InodesUsedPct())
	return Result{
		Summary: fmt.Sprintf("Inodes on %s %.1f%% used", i.Path, p),
		Data:    map[string]any{"path": i.Path, UsedPct: p},
	}, nil
}
