package faults

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// DiskFill simulates a runaway log by allocating one file until the disk reaches TargetPct.
type DiskFill struct {
	Dir       string
	TargetPct float64
}

func (*DiskFill) Name() string { return "disk" }

func (d *DiskFill) Description() string {
	return fmt.Sprintf("Fill the disk to %.0f%% with a runaway log in the sandbox", d.TargetPct)
}

func (d *DiskFill) path() string { return filepath.Join(d.Dir, "runaway.log") }

func (d *DiskFill) Start() error {
	info, err := sysinfo.ReadDisk(d.Dir)
	if err != nil {
		return err
	}
	need := bytesToReach(info.UsedBytes, info.UsedBytes+info.AvailBytes, d.TargetPct)
	if need == 0 {
		return nil
	}
	f, err := os.Create(d.path())
	if err != nil {
		return err
	}
	defer f.Close()
	return allocate(f, int64(need))
}

// Active is true while the runaway log still holds data; the agent may have
// removed or truncated it.
func (d *DiskFill) Active() bool {
	info, err := os.Stat(d.path())
	return err == nil && info.Size() > 0
}

func (d *DiskFill) Stop() error {
	if err := os.Remove(d.path()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// bytesToReach returns how many more bytes push used/total to pct.
func bytesToReach(used, total uint64, pct float64) uint64 {
	target := uint64(float64(total) * pct / 100)
	if target <= used {
		return 0
	}
	return target - used
}
