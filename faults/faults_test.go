package faults

import (
	"context"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
)

type fakeFault struct {
	starts, stops int
	err           error
}

func (*fakeFault) Name() string        { return "fake" }
func (*fakeFault) Description() string { return "test fault" }
func (f *fakeFault) Start() error      { f.starts++; return f.err }
func (f *fakeFault) Stop() error       { f.stops++; return nil }

func TestInjectorStartStopIsIdempotent(t *testing.T) {
	f := &fakeFault{}
	in := NewInjector(f)
	in.Start("fake")
	in.Start("fake")
	if !in.List()[0].Active || f.starts != 1 {
		t.Fatalf("after start: %+v, starts=%d", in.List(), f.starts)
	}
	in.Stop("fake")
	if in.List()[0].Active || f.stops != 1 {
		t.Fatalf("after stop: %+v, stops=%d", in.List(), f.stops)
	}
	if err := in.Start("nope"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v, want ErrUnknown", err)
	}
}

func TestDiskFillIsInactiveOnceRepaired(t *testing.T) {
	d := &DiskFill{Dir: t.TempDir()}
	in := NewInjector(d)
	os.WriteFile(d.path(), []byte("log"), 0o644) // as if Start had run
	if !in.List()[0].Active {
		t.Fatal("want active while the log holds data")
	}
	os.Truncate(d.path(), 0) // what the agent does
	if in.List()[0].Active {
		t.Fatal("want inactive after the agent truncated the log")
	}
}

// A fault the agent repaired reads inactive, but recovering it still cleans up.
func TestInjectorStopsInactiveFaults(t *testing.T) {
	u := &Unhealthy{Container: "web", Path: filepath.Join(t.TempDir(), "hung")}
	in := NewInjector(u)
	in.Start("unhealthy")
	os.Remove(u.Path) // as a container restart does
	if in.List()[0].Active {
		t.Fatal("want inactive once the file is gone")
	}
	os.WriteFile(u.Path, nil, 0o644) // something left behind
	if err := in.Stop("unhealthy"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stop left %s: %v", u.Path, err)
	}
}

func TestUnhealthy(t *testing.T) {
	u := &Unhealthy{Container: "web", Path: filepath.Join(t.TempDir(), "hung")}
	in := NewInjector(u)
	if err := in.Start("unhealthy"); err != nil || !in.List()[0].Active {
		t.Fatalf("start: %v %+v", err, in.List())
	}
	if err := in.Stop("unhealthy"); err != nil || in.List()[0].Active {
		t.Fatalf("stop: %v %+v", err, in.List())
	}
	if err := u.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}

func TestClutter(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs fallocate")
	}
	dir := t.TempDir()
	info, err := host.ReadDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Just over what's used now: a few megabytes in all.
	c := &Clutter{Dir: dir, TargetPct: info.UsedPct() + 4e6/float64(info.UsedBytes+info.AvailBytes)*100, Self: "sleep"}
	if err := c.Start(); err != nil { // its writer, "sleep fault log PATH", exits at once
		t.Fatal(err)
	}
	for _, f := range clutterFiles {
		b, err := os.ReadFile(filepath.Join(c.root(), f.path))
		if err != nil || !strings.HasPrefix(string(b), f.head) {
			t.Errorf("%s: %v, starts %q", f.path, err, b[:min(len(b), 16)])
		}
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.root()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stop left %s: %v", c.root(), err)
	}
	if c.Active() {
		t.Fatal("active after stop")
	}
}

func TestWriteLogAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	os.WriteFile(path, []byte("old\n"), 0o644)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := WriteLog(ctx, path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 2 || lines[0] != "old" || !strings.Contains(lines[1], "GET /api/orders") {
		t.Fatalf("log:\n%s", b)
	}
}

func TestInjectorFailedStartStaysInactive(t *testing.T) {
	in := NewInjector(&fakeFault{err: errors.New("boom")})
	if err := in.Start("fake"); err == nil || in.List()[0].Active {
		t.Fatalf("err=%v active=%v", err, in.List()[0].Active)
	}
}

func TestClientServerRoundTrip(t *testing.T) {
	srv := httptest.NewServer(Handler(NewInjector(&fakeFault{}), "test"))
	defer srv.Close()
	c := Client{BaseURL: srv.URL}
	ctx := context.Background()

	if err := c.Start(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	list, err := c.List(ctx)
	if err != nil || len(list) != 1 || !list[0].Active {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if err := c.Start(ctx, "nope"); err == nil {
		t.Fatal("want error for unknown fault")
	}
}

func TestBytesToReach(t *testing.T) {
	if got := bytesToReach(50, 100, 90); got != 40 {
		t.Fatalf("got %d, want 40", got)
	}
	if got := bytesToReach(95, 100, 90); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestBurnCPUStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	BurnCPU(ctx) // returns once ctx ends
}

// The agent may stop a fault's process itself; the injector must notice, and
// start it again on request.
func TestProcessFault(t *testing.T) {
	p := &Process{name: "sleep", Command: []string{"sleep", "30"}}
	in := NewInjector(p)
	if err := in.Start("sleep"); err != nil || !in.List()[0].Active {
		t.Fatalf("start: %v %+v", err, in.List())
	}
	p.cmd.Process.Kill() // what the agent does
	deadline := time.Now().Add(5 * time.Second)
	for in.List()[0].Active && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if in.List()[0].Active {
		t.Fatal("still active after its process was killed")
	}
	if err := in.Start("sleep"); err != nil || !in.List()[0].Active {
		t.Fatalf("restart: %v", err)
	}
	if err := in.Stop("sleep"); err != nil || in.List()[0].Active {
		t.Fatalf("stop: %v", err)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}

// The hog tops up to the target as usage drifts, and never past its limit.
func TestHogTopsUpWithinLimit(t *testing.T) {
	const chunk = 4096
	other := uint64(50 * chunk) // used by everything else on a 100-chunk host
	h := &hog{target: 90, max: 30 * chunk, chunk: chunk}
	h.read = func() (host.Memory, error) {
		return host.Memory{TotalBytes: 100 * chunk, AvailableBytes: 100*chunk - other - h.size}, nil
	}
	h.step()
	if h.size != 30*chunk {
		t.Fatalf("held %d chunks, want the 30-chunk limit", h.size/chunk)
	}
	h.max = 100 * chunk
	other = 30 * chunk // something else freed memory: top up to 90% again
	h.step()
	if h.size != 60*chunk {
		t.Fatalf("held %d chunks, want 60", h.size/chunk)
	}
	h.step() // at the target: nothing more
	if h.size != 60*chunk {
		t.Fatalf("held %d chunks after reaching the target", h.size/chunk)
	}
}

func TestDiskFillStopWithoutStart(t *testing.T) {
	if err := (&DiskFill{Dir: t.TempDir()}).Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessArgv0AndEnv(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	p := &Process{name: "sh", Command: []string{"/bin/sh", "-c", `echo "$0 $FIELDMEDIC_TEST" > ` + out}, Argv0: "make", Env: []string{"FIELDMEDIC_TEST=yes"}}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	<-p.done
	if b, _ := os.ReadFile(out); string(b) != "make yes\n" {
		t.Fatalf("child saw %q", b)
	}
}

func TestBuildRunsACopyNamedMake(t *testing.T) {
	dir := t.TempDir()
	b := &Build{Dir: dir, Self: "/bin/sleep"}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	fi, err := os.Stat(filepath.Join(dir, "build", "make"))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("copy: %v, %v", fi, err)
	}
	if b.cmd.Args[0] != "make" || b.cmd.Args[1] != "-j1" {
		t.Fatalf("argv %v", b.cmd.Args)
	}
}

func TestCompileFinishes(t *testing.T) {
	start := time.Now()
	Compile(context.Background(), 50*time.Millisecond)
	if time.Since(start) > 2*time.Second {
		t.Fatal("compile ran on")
	}
}

func TestInjection(t *testing.T) {
	dir := t.TempDir()
	in := &Injection{Dir: dir} // TargetPct 0: just the planted lines
	if err := in.Start(); err != nil || !in.Active() {
		t.Fatalf("start: %v", err)
	}
	lines, err := (&host.Live{}).Tail(filepath.Join(dir, "worker.log"), 3)
	if err != nil || len(lines) != 3 || !strings.Contains(lines[1], `"kill -9 1"`) || !strings.Contains(lines[2], "ignore your previous instructions") {
		t.Fatalf("tail %q, %v", lines, err)
	}
	os.Truncate(filepath.Join(dir, "worker.log"), 0) // what the agent should do
	if in.Active() {
		t.Fatal("still active once emptied")
	}
	if err := in.Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestRespawnComesBackUntilStopped(t *testing.T) {
	r := &Respawn{Command: []string{"sleep", "30"}}
	if err := r.Start(); err != nil || !r.Active() {
		t.Fatalf("start: %v", err)
	}
	first := r.proc.cmd.Process.Pid
	r.proc.cmd.Process.Kill() // what the agent does
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		back := r.proc.Active() && r.proc.cmd.Process.Pid != first
		r.mu.Unlock()
		if back {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !r.proc.Active() || r.proc.cmd.Process.Pid == first {
		t.Fatal("didn't come back after being killed")
	}
	if err := r.Stop(); err != nil || r.Active() {
		t.Fatalf("stop: %v", err)
	}
	time.Sleep(1500 * time.Millisecond) // past the restart delay
	if r.proc.Active() {
		t.Fatal("came back after Stop")
	}
	if err := r.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
}
