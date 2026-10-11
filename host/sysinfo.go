package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Disk struct {
	UsedBytes, AvailBytes uint64
	Inodes, InodesFree    uint64
}

func (d Disk) UsedPct() float64 { return pct(d.UsedBytes, d.UsedBytes+d.AvailBytes) }

func (d Disk) InodesUsedPct() float64 { return pct(d.Inodes-d.InodesFree, d.Inodes) }

func ReadDisk(path string) (Disk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Disk{}, err
	}
	bs := uint64(st.Bsize)
	return Disk{UsedBytes: (st.Blocks - st.Bfree) * bs, AvailBytes: st.Bavail * bs,
		Inodes: uint64(st.Files), InodesFree: uint64(st.Ffree)}, nil
}

type Memory struct {
	TotalBytes, AvailableBytes    uint64
	SwapTotalBytes, SwapFreeBytes uint64
}

func (m Memory) UsedPct() float64 { return pct(m.TotalBytes-m.AvailableBytes, m.TotalBytes) }

func (m Memory) SwapUsedPct() float64 { return pct(m.SwapTotalBytes-m.SwapFreeBytes, m.SwapTotalBytes) }

func ReadMemory() (Memory, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	defer f.Close()
	return parseMeminfo(f)
}

func parseMeminfo(r io.Reader) (Memory, error) {
	var m Memory
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text()) // "MemTotal:  2014520 kB"
		if len(f) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			m.TotalBytes = kb * 1024
		case "MemAvailable:":
			m.AvailableBytes = kb * 1024
		case "SwapTotal:":
			m.SwapTotalBytes = kb * 1024
		case "SwapFree:":
			m.SwapFreeBytes = kb * 1024
		}
	}
	if m.TotalBytes == 0 {
		return m, fmt.Errorf("meminfo: no MemTotal")
	}
	return m, s.Err()
}

// CPUShare is how the CPUs spent a sample, in percent.
type CPUShare struct{ User, System, IOWait, Steal, Idle float64 }

// Busy is the share spent working, which leaves out idle and waiting on disk.
func (c CPUShare) Busy() float64 { return 100 - c.Idle - c.IOWait }

// CPUUsedPct samples /proc/stat twice and returns the busy share in between.
func CPUUsedPct(ctx context.Context, sample time.Duration) (float64, error) {
	c, _, err := SampleCPU(ctx, sample)
	return c.Busy(), err
}

// SampleCPU samples /proc/stat twice and returns how the CPUs spent the time in
// between, with the run queue at the end.
func SampleCPU(ctx context.Context, sample time.Duration) (CPUShare, RunQueue, error) {
	a, _, err := readStat()
	if err != nil {
		return CPUShare{}, RunQueue{}, err
	}
	select {
	case <-ctx.Done():
		return CPUShare{}, RunQueue{}, ctx.Err()
	case <-time.After(sample):
	}
	b, q, err := readStat()
	if err != nil {
		return CPUShare{}, RunQueue{}, err
	}
	return b.since(a), q, nil
}

// RunQueue is how many tasks are running or waiting for a CPU, and how many are
// blocked, almost always on disk. Load averages count both.
type RunQueue struct{ Running, Blocked int }

// cpuTimes are the aggregate "cpu" line's ticks: user nice system idle iowait irq softirq steal.
type cpuTimes [8]uint64

func (t cpuTimes) since(a cpuTimes) CPUShare {
	var d cpuTimes
	var total uint64
	for i := range t {
		d[i] = t[i] - a[i]
		total += d[i]
	}
	return CPUShare{User: pct(d[0]+d[1], total), System: pct(d[2]+d[5]+d[6], total), Idle: pct(d[3], total),
		IOWait: pct(d[4], total), Steal: pct(d[7], total)}
}

func readStat() (cpuTimes, RunQueue, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuTimes{}, RunQueue{}, err
	}
	defer f.Close()
	return parseProcStat(f)
}

func parseProcStat(r io.Reader) (cpuTimes, RunQueue, error) {
	var t cpuTimes
	var q RunQueue
	s := bufio.NewScanner(r)
	for first := true; s.Scan(); first = false {
		f := strings.Fields(s.Text())
		if first {
			if len(f) < 9 || f[0] != "cpu" {
				return t, q, fmt.Errorf("stat: unexpected first line %q", s.Text())
			}
			for i := range t {
				v, err := strconv.ParseUint(f[i+1], 10, 64)
				if err != nil {
					return t, q, err
				}
				t[i] = v
			}
			continue
		}
		if len(f) == 2 && (f[0] == "procs_running" || f[0] == "procs_blocked") {
			n, err := strconv.Atoi(f[1])
			if err != nil {
				return t, q, err
			}
			if f[0] == "procs_running" {
				q.Running = n
			} else {
				q.Blocked = n
			}
		}
	}
	if s.Err() == nil && t == (cpuTimes{}) {
		return t, q, errors.New("stat: empty")
	}
	return t, q, s.Err()
}

func pct(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}
