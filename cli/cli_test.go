package cli

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/faults"
	"github.com/shengyuan-lu/fieldmedic/web"
)

type fakeFault struct{}

func (fakeFault) Name() string        { return "fake" }
func (fakeFault) Description() string { return "test fault" }
func (fakeFault) Start() error        { return nil }
func (fakeFault) Stop() error         { return nil }

// startStack runs a real agent API backed by a real injector, both in-process.
func startStack(t *testing.T) *bytes.Buffer {
	inj := httptest.NewServer(faults.Handler(faults.NewInjector(fakeFault{}), "test"))
	t.Cleanup(inj.Close)
	a := &agent.Agent{Version: "test", Every: time.Minute, Events: events.NewLog(10, nil), Log: slog.New(slog.DiscardHandler)}
	a.Tick(context.Background())
	api := httptest.NewServer(web.Handler(a, faults.Client{BaseURL: inj.URL}, nil))
	t.Cleanup(api.Close)
	t.Setenv("FIELDMEDIC_URL", api.URL)

	var buf bytes.Buffer
	stdout = &buf
	t.Cleanup(func() { stdout = os.Stdout })
	return &buf
}

func TestInjectThenStatus(t *testing.T) {
	out := startStack(t)
	if code := Run([]string{"inject", "fake"}); code != 0 {
		t.Fatalf("inject exit %d", code)
	}
	if code := Run([]string{"status"}); code != 0 {
		t.Fatalf("status exit %d", code)
	}
	if got := out.String(); !strings.Contains(got, "agent ok") || !strings.Contains(got, "ACTIVE") {
		t.Fatalf("output:\n%s", got)
	}
	Run([]string{"events"})
	if !strings.Contains(out.String(), "Injected fake fault") {
		t.Fatalf("events missing inject:\n%s", out.String())
	}
}

func TestAck(t *testing.T) {
	out := startStack(t)
	if code := Run([]string{"ack", "4"}); code != 0 {
		t.Fatalf("ack exit %d", code)
	}
	Run([]string{"events"})
	if got := out.String(); !strings.Contains(got, "acknowledged incident 4") || !strings.Contains(got, "Operator acknowledged incident 4") {
		t.Fatalf("output:\n%s", got)
	}
}

func TestBadUsage(t *testing.T) {
	startStack(t)
	for _, args := range [][]string{{}, {"nope"}} {
		if code := Run(args); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	for _, args := range [][]string{{"inject"}, {"ack"}, {"ack", "x"}, {"retry", "1", "2"}, {"retry", "1"}} {
		if code := Run(args); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
	}
}
