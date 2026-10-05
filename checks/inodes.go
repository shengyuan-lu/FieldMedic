package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// Inodes watches file slots rather than bytes: millions of tiny files can fill a
// filesystem that still shows free space. Like Disk, it reports the fullest.
type Inodes struct{ Root string }

func (Inodes) Name() string { return "inodes" }

func (i Inodes) Run(context.Context) (Result, error) {
	list, err := (&host.Live{Root: i.Root}).Filesystems()
	if err != nil {
		return Result{}, err
	}
	f, p := fullest(list, host.Disk.InodesUsedPct)
	return Result{
		Summary: fmt.Sprintf("Inodes on %s %.1f%% used", f.Path, p),
		Data:    map[string]any{"path": f.Path, UsedPct: p},
	}, nil
}
