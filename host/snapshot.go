package host

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// Snapshot is a recorded machine state. It serves eval scenarios and tests, and
// Capture records one from a live host when an incident opens.
type Snapshot struct {
	Procs        []Process           `json:"processes"`
	Disks        []Filesystem        `json:"filesystems"`
	Mem          sysinfo.Memory      `json:"memory"`
	LoadAvg      sysinfo.Load        `json:"load"`
	OOMKillCount uint64              `json:"oom_kills"`
	Files        []File              `json:"files,omitempty"` // every file a LargestFiles call may return
	Logs         map[string][]string `json:"logs,omitempty"`  // path -> lines
}

func (s *Snapshot) Processes(context.Context) ([]Process, error) { return s.Procs, nil }
func (s *Snapshot) Filesystems() ([]Filesystem, error)           { return s.Disks, nil }
func (s *Snapshot) Memory() (sysinfo.Memory, error)              { return s.Mem, nil }
func (s *Snapshot) Load() (sysinfo.Load, error)                  { return s.LoadAvg, nil }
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

func (s *Snapshot) Tail(name string, n int) ([]string, error) {
	lines, ok := s.Logs[path.Clean(name)]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return lines[max(0, len(lines)-n):], nil
}

// Capture records the parts of m an investigation usually starts from: processes,
// filesystems, memory, load, and the largest files under each of dirs. Logs are
// left out; they can be large and hold anything.
func Capture(ctx context.Context, m Machine, dirs ...string) (*Snapshot, error) {
	var s Snapshot
	var err error
	if s.Procs, err = m.Processes(ctx); err != nil {
		return nil, err
	}
	if s.Disks, err = m.Filesystems(); err != nil {
		return nil, err
	}
	if s.Mem, err = m.Memory(); err != nil {
		return nil, err
	}
	if s.LoadAvg, err = m.Load(); err != nil {
		return nil, err
	}
	if s.OOMKillCount, err = m.OOMKills(); err != nil {
		return nil, err
	}
	for _, d := range dirs {
		files, _, err := m.LargestFiles(d, 20)
		if err != nil {
			return nil, err
		}
		s.Files = append(s.Files, files...)
	}
	return &s, nil
}
