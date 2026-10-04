// Package sysinfo reads host resource usage. Inside a container, /proc/stat and
// /proc/meminfo still describe the host, which is what FieldMedic watches.
package sysinfo

import (
	"bufio"
	"context"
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

// CPUUsedPct samples /proc/stat twice and returns the busy share in between.
func CPUUsedPct(ctx context.Context, sample time.Duration) (float64, error) {
	a, err := readCPU()
	if err != nil {
		return 0, err
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(sample):
	}
	b, err := readCPU()
	if err != nil {
		return 0, err
	}
	return pct(b.busy-a.busy, b.total-a.total), nil
}

type cpuTimes struct{ busy, total uint64 }

func readCPU() (cpuTimes, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuTimes{}, err
	}
	defer f.Close()
	return parseCPUStat(f)
}

// parseCPUStat reads the aggregate "cpu" line: user nice system idle iowait irq softirq steal ...
func parseCPUStat(r io.Reader) (cpuTimes, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && err != io.EOF {
		return cpuTimes{}, err
	}
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return cpuTimes{}, fmt.Errorf("stat: unexpected first line %q", line)
	}
	var t cpuTimes
	var idle uint64
	for i, s := range f[1:9] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return cpuTimes{}, err
		}
		t.total += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	t.busy = t.total - idle
	return t, nil
}

func pct(part, whole uint64) float64 {
	if whole == 0 {
		return 0
	}
	return float64(part) / float64(whole) * 100
}
