package host

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

type ProcStat struct {
	PID     int
	PPID    int
	UID     int
	Name    string // the kernel's short name (comm), at most 15 characters
	Command string
	State   string // R running, S sleeping, D uninterruptible, Z zombie, ...
	Threads int
	RSS     uint64 // resident memory, bytes
	Ticks   uint64 // user + system CPU time, in clock ticks (1/100 s)
	Start   uint64 // clock ticks after boot when the process started
}

// Processes lists every process this agent can see. Processes that exit while
// being read are skipped.
func Processes() ([]ProcStat, error) {
	ids, err := pids()
	if err != nil {
		return nil, err
	}
	var out []ProcStat
	for _, pid := range ids {
		if p, err := readProcess(pid); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}

func pids() ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			out = append(out, pid)
		}
	}
	return out, nil
}

func comm(pid int) string {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	return strings.TrimSpace(string(b))
}

func readProcess(pid int) (ProcStat, error) {
	dir := fmt.Sprintf("/proc/%d", pid)
	info, err := os.Stat(dir)
	if err != nil {
		return ProcStat{}, err
	}
	stat, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return ProcStat{}, err
	}
	p, err := parseStat(string(stat))
	if err != nil {
		return ProcStat{}, err
	}
	p.PID = pid
	p.UID = int(info.Sys().(*syscall.Stat_t).Uid)
	if cmd, err := os.ReadFile(dir + "/cmdline"); err == nil && len(cmd) > 0 {
		p.Command = strings.TrimSpace(strings.ReplaceAll(string(cmd), "\x00", " "))
	}
	return p, nil
}

// parseStat reads /proc/PID/stat: "pid (comm) state ppid ... utime stime ... rss ...".
// comm may contain spaces and parentheses, so fields are counted after the last ")".
func parseStat(s string) (ProcStat, error) {
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return ProcStat{}, fmt.Errorf("stat: no command in %q", s)
	}
	f := strings.Fields(s[end+1:]) // f[0] is field 3 (state)
	if len(f) < 22 {
		return ProcStat{}, fmt.Errorf("stat: %d fields", len(f)+2)
	}
	var n [6]uint64
	for i, field := range []int{4, 14, 15, 20, 22, 24} { // ppid, utime, stime, threads, start, rss (pages)
		v, err := strconv.ParseUint(f[field-3], 10, 64)
		if err != nil {
			return ProcStat{}, err
		}
		n[i] = v
	}
	return ProcStat{
		PPID:    int(n[0]),
		Name:    s[open+1 : end],
		Command: "[" + s[open+1:end] + "]", // replaced by the full command line when there is one
		State:   f[0],
		Ticks:   n[1] + n[2],
		Threads: int(n[3]),
		Start:   n[4],
		RSS:     n[5] * uint64(os.Getpagesize()),
	}, nil
}
