package host

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLiveFiles(t *testing.T) {
	root, sandbox := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(root, "var/log"), 0o755)
	os.WriteFile(filepath.Join(root, "var/log/app.log"), []byte(strings.Repeat("x", 100)+"\nfirst\nsecond\nthird\n"), 0o644)
	os.WriteFile(filepath.Join(root, "var/log/.hidden"), make([]byte, 500), 0o644)
	os.WriteFile(filepath.Join(sandbox, "big.log"), make([]byte, 1000), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(root, "var/log/escape"))
	l := &Live{Root: root, Sandbox: sandbox}

	files, partial, err := l.LargestFiles("/var/log", 10)
	if err != nil || partial {
		t.Fatal(err, partial)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	if !slices.Equal(paths, []string{"/var/log/.hidden", "/var/log/app.log"}) {
		t.Fatalf("got %v", paths)
	}
	if files, _, _ := l.LargestFiles(sandbox, 10); len(files) != 1 || files[0].Path != filepath.Join(sandbox, "big.log") {
		t.Fatalf("sandbox: got %+v", files)
	}

	lines, err := l.Tail("/var/log/app.log", 2)
	if err != nil || !slices.Equal(lines, []string{"second", "third"}) {
		t.Fatalf("tail: %q, %v", lines, err)
	}
	for _, p := range []string{"/var/log/escape", "/var/log/../../../etc/passwd", "var/log/app.log", "/var/log/.hidden"} {
		if _, err := l.Tail(p, 5); err == nil {
			t.Errorf("Tail(%q) succeeded", p)
		}
	}
}

// The host sees the sandbox at another path. Files found there are shown at the
// path the agent may act on, and either path reads the same file.
func TestLiveHostSandbox(t *testing.T) {
	root, sandbox := t.TempDir(), t.TempDir()
	hostSandbox := filepath.Join(root, "var/lib/fieldmedic/sandbox")
	os.MkdirAll(hostSandbox, 0o755)
	os.WriteFile(filepath.Join(hostSandbox, "runaway.log"), []byte("a\nb\n"), 0o644)
	os.WriteFile(filepath.Join(sandbox, "runaway.log"), []byte("a\nb\n"), 0o644) // the same directory, mounted twice
	l := &Live{Root: root, Sandbox: sandbox, HostSandbox: "/var/lib/fieldmedic/sandbox"}

	files, _, err := l.LargestFiles("/", 10)
	if err != nil || len(files) != 1 || files[0].Path != filepath.Join(sandbox, "runaway.log") {
		t.Fatalf("got %+v, %v", files, err)
	}
	if lines, err := l.Tail("/var/lib/fieldmedic/sandbox/runaway.log", 5); err != nil || !slices.Equal(lines, []string{"a", "b"}) {
		t.Fatalf("tail: %q, %v", lines, err)
	}
	if _, ok := under("/var/lib/fieldmedic/sandbox-other/x", l.HostSandbox); ok {
		t.Fatal("a sibling of the sandbox counts as inside it")
	}
}

func TestLiveDirectorySizes(t *testing.T) {
	root := t.TempDir()
	for name, size := range map[string]int{"cache/a": 10, "cache/b": 10, "cache/deep/c": 10, "logs/app.log": 500, "top.txt": 7} {
		p := filepath.Join(root, "srv", name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, size), 0o644)
	}
	os.MkdirAll(filepath.Join(root, "srv/empty"), 0o755)
	l := &Live{Root: root}

	dirs, partial, err := l.DirectorySizes("/srv", 10)
	if err != nil || partial {
		t.Fatal(err, partial)
	}
	want := []Dir{{"/srv/logs", 500, 1}, {"/srv/cache", 30, 4}, {"/srv", 7, 1}} // cache/deep is an entry too
	if !slices.Equal(dirs, want) {
		t.Fatalf("got %+v\nwant %+v", dirs, want)
	}
	if dirs, _, _ := l.DirectorySizes("/srv", 1); len(dirs) != 1 || dirs[0].Path != "/srv/logs" {
		t.Fatalf("limit: %+v", dirs)
	}
	if _, _, err := l.DirectorySizes("/missing", 5); err == nil {
		t.Fatal("want an error for a missing directory")
	}
}

func TestParsePasswd(t *testing.T) {
	u := parsePasswd("root:x:0:0:root:/root:/bin/bash\nnonroot:x:65532:65532::/home/nonroot:/sbin/nologin\njunk\n")
	if u[0] != "root" || u[65532] != "nonroot" || len(u) != 2 {
		t.Fatalf("got %v", u)
	}
}

func TestSnapshot(t *testing.T) {
	s := &Snapshot{
		Procs: []Process{{PID: 7, Name: "dnf"}},
		Files: []File{{Path: "/var/log/a", Size: 1}, {Path: "/var/log/b", Size: 9}, {Path: "/srv/c", Size: 5}},
		Logs:  map[string][]string{"/var/log/dnf.log": {"a", "b", "c"}},
	}
	if ps, _ := s.Processes(context.Background()); len(ps) != 1 {
		t.Fatal("processes")
	}
	files, _, _ := s.LargestFiles("/var/log/", 5)
	if len(files) != 2 || files[0].Path != "/var/log/b" {
		t.Fatalf("got %+v", files)
	}
	if lines, err := s.Tail("/var/log/dnf.log", 2); err != nil || !slices.Equal(lines, []string{"b", "c"}) {
		t.Fatalf("tail: %v, %v", lines, err)
	}
	if _, err := s.Tail("/nope", 2); err == nil {
		t.Fatal("want error")
	}
}

func TestProcessSampleIsShared(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("needs /proc")
	}
	l := &Live{}
	start := time.Now()
	a, err := l.Processes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a[0].PID = -1 // a caller sorting or editing its copy must not touch the cache
	b, _ := l.Processes(context.Background())
	if time.Since(start) > 900*time.Millisecond {
		t.Fatal("second call sampled again instead of reusing")
	}
	if b[0].PID == -1 {
		t.Fatal("callers share the cached slice")
	}
}
