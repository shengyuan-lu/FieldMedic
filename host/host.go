// Package host is the machine FieldMedic investigates. It sits behind an interface
// so the harness runs the same way against the live host and against a recorded
// Snapshot (evals and tests).
package host

import (
	"context"
	"time"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type Machine interface {
	Processes(ctx context.Context) ([]Process, error)
	Filesystems() ([]Filesystem, error)
	Memory() (sysinfo.Memory, error)
	Load() (sysinfo.Load, error)
	OOMKills() (uint64, error)
	// LargestFiles returns up to n of the biggest regular files under dir, staying
	// on dir's filesystem. Partial is true when the walk stopped early.
	LargestFiles(dir string, n int) (files []File, partial bool, err error)
	// Tail returns up to n of the last lines of a text file.
	Tail(path string, n int) ([]string, error)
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

type Filesystem struct {
	Path, Device, Type    string
	UsedBytes, AvailBytes uint64
	Inodes, InodesFree    uint64
}

func (f Filesystem) Disk() sysinfo.Disk {
	return sysinfo.Disk{UsedBytes: f.UsedBytes, AvailBytes: f.AvailBytes, Inodes: f.Inodes, InodesFree: f.InodesFree}
}

type File struct {
	Path     string
	Size     int64
	Modified time.Time
}
