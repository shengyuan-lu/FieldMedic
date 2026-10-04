package repair

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

// newDoctor returns a Doctor over a sandbox holding big.log whose model replies
// with commands in order, and the kinds of events it records.
func newDoctor(t *testing.T, commands ...string) (*Doctor, *[]events.Kind, *[]string) {
	sb := t.TempDir()
	os.WriteFile(filepath.Join(sb, "big.log"), make([]byte, 4096), 0o644)
	var kinds []events.Kind
	var prompts []string
	d := &Doctor{
		Sandbox: sb,
		Propose: func(_ context.Context, ev string) (llm.Action, llm.Usage, error) {
			prompts = append(prompts, ev)
			if len(commands) == 0 {
				return llm.Action{}, llm.Usage{}, errors.New("no more replies")
			}
			c := strings.ReplaceAll(commands[0], "SB", sb)
			commands = commands[1:]
			return llm.Action{Command: c, Escalate: c == ""}, llm.Usage{Input: 100, Output: 20}, nil
		},
		Record: func(k events.Kind, _ string, data map[string]any) {
			if data["incident"] == nil {
				t.Errorf("%s event without incident", k)
			}
			kinds = append(kinds, k)
		},
	}
	return d, &kinds, &prompts
}

func disk(pct float64) checks.Result {
	return checks.Result{Summary: fmt.Sprintf("Disk / %.1f%% used", pct), Data: map[string]any{"used_pct": pct}}
}

func TestRepairsAndVerifies(t *testing.T) {
	d, kinds, prompts := newDoctor(t, "rm SB/big.log")
	d.Step(context.Background(), "disk", disk(95))
	if _, err := os.Stat(filepath.Join(d.Sandbox, "big.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("big.log still there")
	}
	d.Step(context.Background(), "disk", disk(40))
	want := []events.Kind{events.Detect, events.Propose, events.Allow, events.Execute, events.Verify}
	if !slices.Equal(*kinds, want) {
		t.Fatalf("got %v", *kinds)
	}
	if !strings.Contains((*prompts)[0], `big.log"`) || !strings.Contains((*prompts)[0], "95.0%") {
		t.Fatalf("evidence:\n%s", (*prompts)[0])
	}
}

func TestRetriesOnceThenEscalates(t *testing.T) {
	d, kinds, prompts := newDoctor(t, "rm /etc/passwd", "rm -rf /", "rm SB/big.log")
	for range 4 {
		d.Step(context.Background(), "disk", disk(95))
	}
	want := []events.Kind{events.Detect, events.Propose, events.Reject, events.Propose, events.Reject, events.Escalate}
	if !slices.Equal(*kinds, want) {
		t.Fatalf("got %v", *kinds)
	}
	if !strings.Contains((*prompts)[1], "rejected by the safety check") {
		t.Fatalf("second prompt doesn't mention the rejection:\n%s", (*prompts)[1])
	}
	d.Step(context.Background(), "disk", disk(40))
	d.Step(context.Background(), "disk", disk(95))
	if got := (*kinds)[len(want):]; !slices.Equal(got, []events.Kind{events.Resolve, events.Detect, events.Propose, events.Allow, events.Execute}) {
		t.Fatalf("recovery should close the incident so the next one starts fresh; got %v", got)
	}
}

func TestEscalatesWhenRepairDoesNotHelp(t *testing.T) {
	d, kinds, _ := newDoctor(t, "truncate -s 0 SB/big.log", "rm SB/big.log")
	for range 3 {
		d.Step(context.Background(), "disk", disk(95))
	}
	want := []events.Kind{events.Detect, events.Propose, events.Allow, events.Execute,
		events.Propose, events.Allow, events.Execute, events.Escalate}
	if !slices.Equal(*kinds, want) {
		t.Fatalf("got %v", *kinds)
	}
}

func TestModelAsksForHuman(t *testing.T) {
	d, kinds, _ := newDoctor(t, "")
	d.Step(context.Background(), "disk", disk(95))
	d.Step(context.Background(), "disk", disk(95))
	want := []events.Kind{events.Detect, events.Propose, events.Escalate}
	if !slices.Equal(*kinds, want) {
		t.Fatalf("got %v", *kinds)
	}
}

func TestWaitsForSustainedBreach(t *testing.T) {
	d, kinds, _ := newDoctor(t, "rm SB/big.log")
	d.Sustain = 3
	d.Step(context.Background(), "disk", disk(95))
	d.Step(context.Background(), "disk", disk(40)) // spike over, streak resets
	d.Step(context.Background(), "disk", disk(95))
	d.Step(context.Background(), "disk", disk(95))
	if len(*kinds) != 0 {
		t.Fatalf("acted on a brief spike: %v", *kinds)
	}
	d.Step(context.Background(), "disk", disk(95))
	if len(*kinds) == 0 || (*kinds)[0] != events.Detect {
		t.Fatalf("got %v", *kinds)
	}
}

func TestOneIncidentAtATime(t *testing.T) {
	d, kinds, _ := newDoctor(t, "rm SB/big.log")
	d.Step(context.Background(), "disk", disk(95))
	n := len(*kinds)
	cpu := checks.Result{Summary: "CPU 99.0% busy", Data: map[string]any{"used_pct": 99.0}}
	d.Step(context.Background(), "cpu", cpu)
	if len(*kinds) != n {
		t.Fatalf("cpu interrupted the disk incident: %v", *kinds)
	}
}

func TestLastIncident(t *testing.T) {
	evs := []events.Event{{Data: map[string]any{"incident": 2.0}}, {}, {Data: map[string]any{"incident": 5}}}
	if got := LastIncident(evs); got != 5 {
		t.Fatalf("got %d", got)
	}
}

func TestHuman(t *testing.T) {
	for n, want := range map[int64]string{512: "512 B", 2048: "2.0 KiB", 3 << 30: "3.0 GiB"} {
		if got := human(n); got != want {
			t.Errorf("human(%d) = %q, want %q", n, got, want)
		}
	}
}
