package faults

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"testing"
	"time"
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

func TestCPUBurnStops(t *testing.T) {
	c := &CPUBurn{}
	c.Start()
	time.Sleep(10 * time.Millisecond)
	c.Stop()
	c.Stop() // second stop is a no-op
}

func TestDiskFillStopWithoutStart(t *testing.T) {
	if err := (&DiskFill{Dir: t.TempDir()}).Stop(); err != nil {
		t.Fatal(err)
	}
}
