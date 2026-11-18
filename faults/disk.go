package faults

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// DiskFill simulates a runaway log by allocating one file until the disk reaches TargetPct.
type DiskFill struct {
	Dir       string
	TargetPct float64
}

func (*DiskFill) Name() string { return "disk" }

func (d *DiskFill) Description() string {
	return fmt.Sprintf("Fill the disk to %.0f%% with a runaway log", d.TargetPct)
}

func (d *DiskFill) path() string { return filepath.Join(d.Dir, "runaway.log") }

func (d *DiskFill) Start() error {
	info, err := host.ReadDisk(d.Dir)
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
	if err := allocate(f, int64(need)); err != nil {
		return err
	}
	// Allocated blocks read as zeros; end the file in text, as a runaway log does.
	tail := runawayLog(min(int64(need), runawayTail))
	_, err = f.WriteAt(tail, int64(need)-int64(len(tail)))
	return err
}

// runawayTail is how much of the runaway log's end is log lines: more than the
// agent's tail_file reads.
const runawayTail = 128 << 10

// runawayLog is n bytes of a service retrying the same failure, ending in a newline.
func runawayLog(n int64) []byte {
	var b bytes.Buffer
	for t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); int64(b.Len()) < n; t = t.Add(time.Millisecond) {
		fmt.Fprintf(&b, "%s ERROR upstream 10.0.0.7:5432: connection refused, retrying\n", t.Format(time.RFC3339Nano))
	}
	return b.Bytes()[int64(b.Len())-n:]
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
