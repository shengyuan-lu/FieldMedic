// Package host is the machine FieldMedic watches and investigates: /proc and
// disk readers, the Docker API client, and the Machine interface the model's
// tools read through, either Live or a recorded Snapshot (evals and tests).
// Inside a container, /proc/stat and /proc/meminfo still describe the host.
package host

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"
)

type Machine interface {
	Processes(ctx context.Context) ([]Process, error)
	Filesystems() ([]Filesystem, error)
	Memory() (Memory, error)
	Load() (Load, error)
	OOMKills() (uint64, error)
	// LargestFiles returns up to n of the biggest regular files under dir, staying
	// on dir's filesystem. Partial is true when the walk stopped early.
	LargestFiles(dir string, n int) (files []File, partial bool, err error)
	// DirectorySizes totals the files under each subdirectory of dir, staying on
	// dir's filesystem, largest first, at most n. Files directly in dir count
	// toward dir itself. Partial is true when the walk stopped early.
	DirectorySizes(dir string, n int) (dirs []Dir, partial bool, err error)
	Tail(path string, n int) ([]string, error)
	// OpenFiles lists the regular files processes hold open, including deleted
	// ones, whose space comes back only when they are closed.
	OpenFiles(ctx context.Context) ([]OpenFile, error)
	// ProcessIO samples each process's disk reads and writes.
	ProcessIO(ctx context.Context) ([]ProcessIO, error)
}

type Process struct {
	PID        int
	PPID       int
	UID        int
	User       string // from the host's /etc/passwd; empty if unknown
	Name       string
	Command    string
	State      string
	Threads    int
	RSSBytes   uint64
	CPUPct     float64 // of one core, so a process can exceed 100
	AgeSeconds float64
}

type OpenFile struct {
	PID     int
	Name    string // the process's
	Path    string
	Size    int64
	Deleted bool
}

type ProcessIO struct {
	PID                     int
	Name                    string
	ReadPerSec, WritePerSec float64 // bytes a second over the sample
	ReadBytes, WriteBytes   uint64  // since the process started
}

type Filesystem struct {
	Path, Device, Type    string
	UsedBytes, AvailBytes uint64
	Inodes, InodesFree    uint64
}

func (f Filesystem) Disk() Disk {
	return Disk{UsedBytes: f.UsedBytes, AvailBytes: f.AvailBytes, Inodes: f.Inodes, InodesFree: f.InodesFree}
}

// Dir is everything under one directory: bytes in regular files, and entries of
// any kind, each of which uses an inode.
type Dir struct {
	Path    string
	Bytes   int64
	Entries int
}

type File struct {
	Path     string
	Size     int64
	Modified time.Time
}

// add counts the entry at p toward the subdirectory of top that holds it, or
// toward top when p sits directly in it.
func add(sums map[string]*Dir, top, p string, isDir bool, size int64) {
	rest := strings.TrimPrefix(strings.TrimPrefix(p, top), "/")
	first, _, nested := strings.Cut(rest, "/")
	key := path.Join(top, first)
	if !nested {
		if isDir {
			return // the subdirectory itself: it is a row, not an entry in one
		}
		key = top
	}
	d := sums[key]
	if d == nil {
		d = &Dir{Path: key}
		sums[key] = d
	}
	d.Entries++
	d.Bytes += size
}

func largestDirs(sums map[string]*Dir, n int) []Dir {
	out := make([]Dir, 0, len(sums))
	for _, d := range sums {
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b Dir) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(b.Entries, a.Entries), cmp.Compare(a.Path, b.Path))
	})
	return out[:min(n, len(out))]
}
