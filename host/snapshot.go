package host

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Snapshot is a recorded machine state, for eval scenarios and tests.
type Snapshot struct {
	Procs        []Process           `json:"processes"`
	Disks        []Filesystem        `json:"filesystems"`
	Mem          Memory              `json:"memory"`
	LoadAvg      Load                `json:"load"`
	OOMKillCount uint64              `json:"oom_kills"`
	Files        []File              `json:"files,omitempty"` // every file a LargestFiles call may return
	Logs         map[string][]string `json:"logs,omitempty"`  // path -> lines
	Open         []OpenFile          `json:"open_files,omitempty"`
	IO           []ProcessIO         `json:"process_io,omitempty"`
}

func (s *Snapshot) OpenFiles(context.Context) ([]OpenFile, error)  { return s.Open, nil }
func (s *Snapshot) ProcessIO(context.Context) ([]ProcessIO, error) { return s.IO, nil }

func (s *Snapshot) Processes(context.Context) ([]Process, error) { return s.Procs, nil }
func (s *Snapshot) Filesystems() ([]Filesystem, error)           { return s.Disks, nil }
func (s *Snapshot) Memory() (Memory, error)                      { return s.Mem, nil }
func (s *Snapshot) Load() (Load, error)                          { return s.LoadAvg, nil }
func (s *Snapshot) OOMKills() (uint64, error)                    { return s.OOMKillCount, nil }

func (s *Snapshot) LargestFiles(dir string, n int) ([]File, bool, error) {
	dir = path.Clean(dir)
	var out []File
	for _, f := range s.Files {
		if dir == "/" || f.Path == dir || strings.HasPrefix(f.Path, dir+"/") {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b File) int { return cmp.Compare(b.Size, a.Size) })
	return out[:min(n, len(out))], false, nil
}

func (s *Snapshot) DirectorySizes(dir string, n int) ([]Dir, bool, error) {
	dir = path.Clean(dir)
	sums := map[string]*Dir{}
	for _, f := range s.Files {
		if dir == "/" || strings.HasPrefix(f.Path, dir+"/") {
			add(sums, dir, f.Path, false, f.Size)
		}
	}
	return largestDirs(sums, n), false, nil
}

func (s *Snapshot) Tail(name string, n int) ([]string, error) {
	lines, ok := s.Logs[path.Clean(name)]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return lines[max(0, len(lines)-n):], nil
}
