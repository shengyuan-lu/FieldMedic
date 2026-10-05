package checks

import (
	"context"
	"fmt"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// Disk watches every disk-backed filesystem on the host, read through Root, and
// reports the fullest, so a full /var or /data alerts as well as a full /.
type Disk struct{ Root string }

func (Disk) Name() string { return "disk" }

func (d Disk) Run(context.Context) (Result, error) {
	list, err := (&host.Live{Root: d.Root}).Filesystems()
	if err != nil {
		return Result{}, err
	}
	f, p := fullest(list, host.Disk.UsedPct)
	return Result{
		Summary: fmt.Sprintf("Disk %s %.1f%% used", f.Path, p),
		Data:    map[string]any{"path": f.Path, UsedPct: p},
	}, nil
}

// fullest returns the filesystem in list, which isn't empty, with the highest pct, rounded.
func fullest(list []host.Filesystem, pct func(host.Disk) float64) (host.Filesystem, float64) {
	best := list[0]
	for _, f := range list[1:] {
		if pct(f.Disk()) > pct(best.Disk()) {
			best = f
		}
	}
	return best, round1(pct(best.Disk()))
}
