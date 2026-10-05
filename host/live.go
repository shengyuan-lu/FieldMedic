package host

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

const (
	cpuSample   = 500 * time.Millisecond
	sampleTTL   = 2 * time.Second // investigations often list processes, then look at one
	maxWalk     = 200_000         // entries LargestFiles visits before giving up
	tailBytes   = 64 << 10        // Tail reads at most this much from the end of a file
	maxLineSize = 300
)

// Live reads the machine FieldMedic runs on. Paths are the host's: the sandbox is
// read where the agent sees it, and everything else through Root, the host's
// filesystem as mounted into the container ("/" outside one). HostSandbox is
// where the sandbox sits on the host; files there are shown under Sandbox, the
// path the safety check accepts, so the model never proposes the other one.
type Live struct {
	Root        string
	Sandbox     string
	HostSandbox string

	mu      sync.Mutex
	sampled time.Time
	procs   []Process
}

// Processes samples every process's CPU use over half a second. A sample is
// reused for a couple of seconds, since tools ask for it back to back.
func (l *Live) Processes(ctx context.Context) ([]Process, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.sampled) > sampleTTL {
		procs, err := l.sample(ctx)
		if err != nil {
			return nil, err
		}
		l.procs, l.sampled = procs, time.Now()
	}
	return slices.Clone(l.procs), nil // callers sort it
}

func (l *Live) sample(ctx context.Context) ([]Process, error) {
	before, err := sysinfo.Processes()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(cpuSample):
	}
	after, err := sysinfo.Processes()
	if err != nil {
		return nil, err
	}
	up, err := sysinfo.Uptime()
	if err != nil {
		return nil, err
	}
	ticks := make(map[int]uint64, len(before))
	for _, p := range before {
		ticks[p.PID] = p.Ticks
	}
	users := l.users()
	out := make([]Process, len(after))
	for i, p := range after {
		out[i] = Process{
			PID: p.PID, PPID: p.PPID, UID: p.UID, User: users[p.UID], Name: p.Name, Command: p.Command,
			State: p.State, Threads: p.Threads, RSSBytes: p.RSS,
			AgeSeconds: max(0, up.Seconds()-float64(p.Start)/100),
		}
		if t, ok := ticks[p.PID]; ok && p.Ticks >= t {
			out[i].CPUPct = float64(p.Ticks-t) / cpuSample.Seconds() // 100 ticks a second, so ticks/s is percent
		}
	}
	return out, nil
}

func (l *Live) Filesystems() ([]Filesystem, error) {
	list, err := sysinfo.Filesystems()
	if err != nil || len(list) == 0 {
		list = []sysinfo.Filesystem{{Path: "/"}} // no host table (not on Linux, or no host PID namespace)
	}
	var out []Filesystem
	for _, f := range list {
		d, err := sysinfo.ReadDisk(filepath.Join(l.Root, f.Path))
		if err != nil {
			continue // not visible from here
		}
		out = append(out, Filesystem{Path: f.Path, Device: f.Device, Type: f.Type,
			UsedBytes: d.UsedBytes, AvailBytes: d.AvailBytes, Inodes: d.Inodes, InodesFree: d.InodesFree})
	}
	if len(out) == 0 {
		return nil, errors.New("no filesystem readable")
	}
	return out, nil
}

func (*Live) Memory() (sysinfo.Memory, error) { return sysinfo.ReadMemory() }
func (*Live) Load() (sysinfo.Load, error)     { return sysinfo.ReadLoad() }
func (*Live) OOMKills() (uint64, error)       { return sysinfo.OOMKills() }

func (l *Live) LargestFiles(dir string, n int) ([]File, bool, error) {
	var files []File
	partial, err := l.walk(dir, func(p string, info fs.FileInfo) {
		if info.Mode().IsRegular() {
			files = append(files, File{Path: p, Size: info.Size(), Modified: info.ModTime()})
		}
	})
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(b.Size, a.Size) })
	return files[:min(n, len(files))], partial, err
}

func (l *Live) DirectorySizes(dir string, n int) ([]Dir, bool, error) {
	top := l.sandboxed(path.Clean(dir))
	sums := map[string]*Dir{}
	partial, err := l.walk(dir, func(p string, info fs.FileInfo) {
		if p == top {
			return
		}
		var size int64
		if info.Mode().IsRegular() {
			size = info.Size()
		}
		add(sums, top, p, info.IsDir(), size)
	})
	return largestDirs(sums, n), partial, err
}

// walk calls fn for every entry under dir on dir's filesystem, with its path as
// the caller sees it. It reports whether it stopped early.
func (l *Live) walk(dir string, fn func(p string, info fs.FileInfo)) (bool, error) {
	root, rel, err := l.open(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	fsys := root.FS()
	top, err := fs.Stat(fsys, rel)
	if err != nil {
		return false, err
	}
	dev := device(top)
	visited, partial := 0, false
	err = fs.WalkDir(fsys, rel, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if visited++; visited > maxWalk {
			partial = true
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() && device(info) != dev {
			return fs.SkipDir // another filesystem (proc, sys, a separate disk)
		}
		fn(l.sandboxed(display(dir, rel, p)), info)
		return nil
	})
	return partial, err
}

func (l *Live) Tail(name string, n int) ([]string, error) {
	root, rel, err := l.open(name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(name + ": not a regular file")
	}
	off := max(0, info.Size()-tailBytes)
	buf, err := io.ReadAll(io.NewSectionReader(f, off, info.Size()-off))
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(buf, 0) >= 0 {
		return nil, errors.New(name + ": binary file")
	}
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if off > 0 {
		lines = lines[1:] // the first one is cut
	}
	lines = lines[max(0, len(lines)-n):]
	for i, s := range lines {
		if len(s) > maxLineSize {
			lines[i] = s[:maxLineSize] + "…"
		}
	}
	return lines, nil
}

// users maps UIDs to names from the host's /etc/passwd. It is best effort: a
// missing or unreadable file leaves processes with just their UID.
func (l *Live) users() map[int]string {
	b, err := os.ReadFile(filepath.Join(cmp.Or(l.Root, "/"), "etc/passwd"))
	if err != nil {
		return nil
	}
	return parsePasswd(string(b))
}

func parsePasswd(s string) map[int]string {
	out := map[int]string{}
	for line := range strings.Lines(s) {
		f := strings.Split(line, ":") // name:x:uid:gid:...
		if len(f) < 3 {
			continue
		}
		if uid, err := strconv.Atoi(f[2]); err == nil {
			out[uid] = f[0]
		}
	}
	return out
}

// open maps a host path to a root that can't be escaped through symlinks or "..",
// and the path relative to it.
func (l *Live) open(p string) (*os.Root, string, error) {
	if !path.IsAbs(p) {
		return nil, "", errors.New(p + ": path must be absolute")
	}
	p = l.sandboxed(path.Clean(p))
	base := cmp.Or(l.Root, "/")
	if rest, ok := under(p, l.Sandbox); ok {
		base, p = l.Sandbox, rest
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	rel := strings.TrimPrefix(p, "/")
	return root, cmp.Or(rel, "."), nil
}

// sandboxed maps a path under HostSandbox to the same file under Sandbox.
func (l *Live) sandboxed(p string) string {
	if rest, ok := under(p, l.HostSandbox); ok && l.Sandbox != "" {
		return path.Join(l.Sandbox, rest)
	}
	return p
}

// under reports whether p is dir or inside it, and returns the rest of p.
func under(p, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	if p == dir {
		return "", true
	}
	rest, ok := strings.CutPrefix(p, dir+"/")
	return rest, ok
}

// display turns a walk path (relative to the root that open chose) back into the
// host path the caller asked about.
func display(dir, rel, p string) string {
	if rel != "." {
		p = strings.TrimPrefix(strings.TrimPrefix(p, rel), "/")
	}
	return path.Join(dir, p)
}

func device(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}
