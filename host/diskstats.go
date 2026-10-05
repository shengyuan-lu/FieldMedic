package host

import (
	"bufio"
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// diskSample is how long DiskActivity watches.
const diskSample = time.Second

type diskCounters struct {
	reads, readSectors, readMs, writes, writeSectors, writeMs, busyMs uint64
}

func (*Live) DiskActivity(ctx context.Context) ([]DiskActivity, error) {
	before, err := readDiskstats()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(diskSample):
	}
	after, err := readDiskstats()
	if err != nil {
		return nil, err
	}
	var out []DiskActivity
	for name, a := range after {
		b, ok := before[name]
		if !ok {
			continue
		}
		out = append(out, diskActivity(name, b, a, diskSample))
	}
	return out, nil
}

func diskActivity(name string, b, a diskCounters, d time.Duration) DiskActivity {
	secs := d.Seconds()
	ios := float64(a.reads - b.reads + a.writes - b.writes)
	act := DiskActivity{
		Device:           name,
		UtilPct:          min(100, float64(a.busyMs-b.busyMs)/float64(d.Milliseconds())*100),
		ReadsPerSec:      float64(a.reads-b.reads) / secs,
		WritesPerSec:     float64(a.writes-b.writes) / secs,
		ReadBytesPerSec:  float64(a.readSectors-b.readSectors) * 512 / secs,
		WriteBytesPerSec: float64(a.writeSectors-b.writeSectors) * 512 / secs,
	}
	if ios > 0 {
		act.AwaitMs = float64(a.readMs-b.readMs+a.writeMs-b.writeMs) / ios
	}
	return act
}

// readDiskstats reads whole disks from /proc/diskstats, skipping partitions
// (which have /sys/block/DISK/PART rather than /sys/block/PART) and loop and RAM
// devices.
func readDiskstats() (map[string]diskCounters, error) {
	f, err := os.Open("/proc/diskstats")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	all, err := parseDiskstats(f)
	if err != nil {
		return nil, err
	}
	for name := range all {
		if _, err := os.Stat("/sys/block/" + name); err != nil || strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") {
			delete(all, name)
		}
	}
	return all, nil
}

// parseDiskstats reads "major minor name reads merged sectors ms writes merged
// sectors ms in-flight busy-ms ...".
func parseDiskstats(r io.Reader) (map[string]diskCounters, error) {
	out := map[string]diskCounters{}
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 13 {
			continue
		}
		var n [13]uint64
		ok := true
		for _, i := range []int{3, 5, 6, 7, 9, 10, 12} {
			v, err := strconv.ParseUint(f[i], 10, 64)
			if err != nil {
				ok = false
				break
			}
			n[i] = v
		}
		if ok {
			out[f[2]] = diskCounters{reads: n[3], readSectors: n[5], readMs: n[6], writes: n[7], writeSectors: n[9], writeMs: n[10], busyMs: n[12]}
		}
	}
	return out, s.Err()
}
