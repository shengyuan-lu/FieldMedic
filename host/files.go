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
	"time"
)

// ioSample is how long ProcessIO watches: long enough to catch a steady writer.
const ioSample = time.Second

// errNoAccess means /proc showed nothing of other processes: reading their file
// descriptors and I/O counters takes CAP_SYS_PTRACE.
var errNoAccess = errors.New("no other process readable: FieldMedic needs CAP_SYS_PTRACE for this")

// errNoAccounting means the kernel keeps no I/O counters per process
// (CONFIG_TASK_IO_ACCOUNTING is off, as in some WSL kernels), whatever FieldMedic may read.
var errNoAccounting = errors.New("this kernel doesn't count I/O per process")

// OpenFiles reads every process's file descriptors except FieldMedic's own. The
// paths are as each process sees them, which for host processes are host paths.
func (l *Live) OpenFiles(ctx context.Context) ([]OpenFile, error) {
	ids, err := pids()
	if err != nil {
		return nil, err
	}
	var out []OpenFile
	readable := false
	for _, pid := range ids {
		if pid == os.Getpid() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue // exited, or not ours to read
		}
		readable = true
		name := comm(pid)
		for _, fd := range fds {
			target, err := os.Readlink(dir + "/" + fd.Name())
			if err != nil || !strings.HasPrefix(target, "/") {
				continue // sockets, pipes and the like
			}
			info, err := os.Stat(dir + "/" + fd.Name()) // the open file itself, deleted or not
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			path, deleted := strings.CutSuffix(target, " (deleted)")
			out = append(out, OpenFile{PID: pid, Name: name, Path: path, Size: info.Size(), Deleted: deleted})
		}
	}
	if !readable {
		return nil, errNoAccess
	}
	return out, nil
}

// ProcessIO reads every process's storage I/O counters twice, ioSample apart.
func (l *Live) ProcessIO(ctx context.Context) ([]ProcessIO, error) {
	before, err := ioCounters()
	if err != nil {
		return nil, err
	}
	if err := sleep(ctx, ioSample); err != nil {
		return nil, err
	}
	after, err := ioCounters()
	if err != nil {
		return nil, err
	}
	out := make([]ProcessIO, 0, len(after))
	for pid, a := range after {
		p := ProcessIO{PID: pid, Name: a.name, ReadBytes: a.read, WriteBytes: a.write}
		if b, ok := before[pid]; ok && a.read >= b.read && a.write >= b.write {
			p.ReadPerSec = float64(a.read-b.read) / ioSample.Seconds()
			p.WritePerSec = float64(a.write-b.write) / ioSample.Seconds()
		}
		out = append(out, p)
	}
	return out, nil
}

type ioCount struct {
	name        string
	read, write uint64
}

func ioCounters() (map[int]ioCount, error) {
	if _, err := os.Stat("/proc/self/io"); errors.Is(err, os.ErrNotExist) {
		return nil, errNoAccounting
	}
	ids, err := pids()
	if err != nil {
		return nil, err
	}
	out := map[int]ioCount{}
	for _, pid := range ids {
		if pid == os.Getpid() {
			continue
		}
		f, err := os.Open(fmt.Sprintf("/proc/%d/io", pid))
		if err != nil {
			continue
		}
		read, write, err := parseIO(f)
		f.Close()
		if err == nil {
			out[pid] = ioCount{comm(pid), read, write}
		}
	}
	if len(out) == 0 {
		return nil, errNoAccess
	}
	return out, nil
}

// parseIO reads the bytes a process made the storage layer read and write from
// /proc/PID/io ("read_bytes: 4096", "write_bytes: 8192"), not counting the page cache.
func parseIO(r io.Reader) (read, write uint64, err error) {
	s := bufio.NewScanner(r)
	found := 0
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), ": ")
		if !ok || (k != "read_bytes" && k != "write_bytes") {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, 0, err
		}
		if k == "read_bytes" {
			read = n
		} else {
			write = n
		}
		found++
	}
	if found < 2 {
		return 0, 0, fmt.Errorf("io: no read_bytes and write_bytes")
	}
	return read, write, s.Err()
}
