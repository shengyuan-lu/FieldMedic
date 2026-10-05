package faults

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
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
