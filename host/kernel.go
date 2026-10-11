package host

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Load struct {
	Load1, Load5, Load15 float64
	CPUs                 int
	CPU                  *CPUShare `json:",omitempty"` // over the last second; nil if not sampled
	Queue                RunQueue
}

// PerCPUPct is the one-minute load as a share of the cores: 100 means every core
// had, on average, one task running or waiting.
func (l Load) PerCPUPct() float64 { return l.Load1 / float64(l.CPUs) * 100 }

func ReadLoad() (Load, error) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return Load{}, err
	}
	return parseLoadavg(string(b))
}

// parseLoadavg reads "0.26 0.19 0.10 1/295 312299".
func parseLoadavg(s string) (Load, error) {
	f := strings.Fields(s)
	if len(f) < 3 {
		return Load{}, fmt.Errorf("loadavg: unexpected %q", s)
	}
	l := Load{CPUs: runtime.NumCPU()}
	for i, dst := range []*float64{&l.Load1, &l.Load5, &l.Load15} {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			return Load{}, err
		}
		*dst = v
	}
	return l, nil
}

// OOMKills returns how many processes the kernel's out-of-memory killer has
// stopped since boot.
func OOMKills() (uint64, error) {
	f, err := os.Open("/proc/vmstat")
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return parseVmstat(f, "oom_kill")
}

func parseVmstat(r io.Reader, key string) (uint64, error) {
	s := bufio.NewScanner(r)
	for s.Scan() {
		if k, v, ok := strings.Cut(s.Text(), " "); ok && k == key {
			return strconv.ParseUint(v, 10, 64)
		}
	}
	if err := s.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("vmstat: no %s", key)
}

func Uptime() (time.Duration, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	secs, _, _ := strings.Cut(string(b), " ")
	v, err := strconv.ParseFloat(secs, 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(v * float64(time.Second)), nil
}

// DiskFS is a disk-backed filesystem and where the host has it attached.
type DiskFS struct {
	Device, Path, Type string
}

// diskTypes hold data; the rest (proc, tmpfs, cgroup, ...) are virtual.
var diskTypes = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "vfat": true, "zfs": true}

// Filesystems lists the host's disk-backed filesystems. With the host's PID
// namespace, init's table is the host's rather than the container's.
func Filesystems() ([]DiskFS, error) {
	f, err := os.Open("/proc/1/mounts")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseFilesystems(f)
}

func parseFilesystems(r io.Reader) ([]DiskFS, error) {
	var out []DiskFS
	seen := map[string]bool{}
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text()) // "/dev/vda1 / xfs rw,relatime 0 0"
		if len(f) < 3 || !diskTypes[f[2]] || seen[f[1]] {
			continue
		}
		seen[f[1]] = true
		out = append(out, DiskFS{Device: f[0], Path: f[1], Type: f[2]})
	}
	return out, s.Err()
}
