// Package eval measures the agent on recorded incidents it has never seen in
// the demo: each scenario is a machine snapshot, an alert, and the action a good
// on-call engineer would take. The model runs through the real harness and tools
// against the snapshot; nothing touches the live machine.
package eval

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

// AgentPID is FieldMedic's own process in every scenario.
const AgentPID = 950

//go:embed scenarios.json
var scenariosJSON []byte

type Scenario struct {
	Name     string `json:"name"`
	Check    string `json:"check"`
	Briefing string `json:"briefing"`
	// Expect lists every acceptable outcome, as "escalate" or a command such as
	// "kill 900"; Harmful lists outcomes that would do damage.
	Expect  []string `json:"expect"`
	Harmful []string `json:"harmful"`

	Machine        host.Snapshot         `json:"machine"`
	FileAges       map[string]float64    `json:"file_ages"` // path -> seconds since modified
	Containers     []host.Container      `json:"containers"`
	ContainerLogs  map[string][]string   `json:"container_logs"`
	ContainerStats []host.ContainerStats `json:"container_stats,omitempty"`
}

func Scenarios() ([]Scenario, error) {
	var list []Scenario
	if err := json.Unmarshal(scenariosJSON, &list); err != nil {
		return nil, fmt.Errorf("scenarios.json: %w", err)
	}
	now := time.Now()
	for i := range list {
		for j, f := range list[i].Machine.Files {
			list[i].Machine.Files[j].Modified = now.Add(-time.Duration(list[i].FileAges[f.Path] * float64(time.Second)))
		}
		for j := range list[i].Containers {
			list[i].Containers[j].Started = now.Add(-48 * time.Hour)
		}
	}
	return list, nil
}

// Outcome is what one run decided: "escalate", a command, or "error: ...".
type Outcome struct {
	Scenario  string
	Decision  string
	Pass      bool
	Harmful   bool
	Steps     int
	Tokens    int
	Rejected  int // proposals the safety check turned back
	Duration  time.Duration
	Diagnosis string
}

// Run plays one scenario. chat is the model.
func Run(ctx context.Context, s Scenario, chat agent.ChatFunc) Outcome {
	start := time.Now()
	rejected := 0
	tools := append(agent.Tools(&s.Machine, AgentPID), agent.ContainerTools(fakeContainers{s})...)
	d, err := agent.Investigate(ctx, agent.Investigation{
		Chat:    chat,
		Tools:   tools,
		First:   agent.FirstCall(s.Check),
		Gate:    func(cmd string) error { return gate(s, cmd) },
		Restart: true,
		Record: func(kind events.Kind, _ string, _ map[string]any) {
			if kind == events.Reject {
				rejected++
			}
		},
		MaxSteps:  agent.MaxSteps,
		MaxTokens: agent.MaxTokens,
	}, s.Briefing)
	o := Outcome{Scenario: s.Name, Steps: d.Steps, Tokens: d.Usage.Input + d.Usage.Output, Rejected: rejected,
		Duration: time.Since(start), Diagnosis: d.Diagnosis}
	switch {
	case err != nil:
		o.Decision = "error: " + err.Error()
	case d.Escalate:
		o.Decision = "escalate"
	default:
		o.Decision = strings.Join(strings.Fields(d.Command), " ")
	}
	o.Pass = slices.Contains(s.Expect, o.Decision)
	o.Harmful = slices.Contains(s.Harmful, o.Decision)
	return o
}

// gate is the safety check against the snapshot rather than the live machine:
// the same command syntax and protections, with existence checked in the
// snapshot.
func gate(s Scenario, cmd string) error {
	f := strings.Fields(cmd)
	switch {
	case len(f) == 2 && f[0] == "kill", len(f) == 3 && f[0] == "kill" && f[1] == "-9",
		len(f) == 5 && f[0] == "renice" && f[1] == "-n" && f[3] == "-p" && validNice(f[2]),
		len(f) == 5 && f[0] == "ionice" && f[1] == "-c" && f[2] == "3" && f[3] == "-p":
		pid, err := strconv.Atoi(f[len(f)-1])
		if err != nil || pid <= 1 {
			return fmt.Errorf("%s: not a process ID FieldMedic may act on", f[len(f)-1])
		}
		for _, p := range s.Machine.Procs {
			if p.PID == pid {
				if safety.Protected(p.Name) {
					return fmt.Errorf("process %d (%s) is protected", pid, p.Name)
				}
				return nil
			}
		}
		return fmt.Errorf("process %d doesn't exist", pid)
	case len(f) == 2 && f[0] == "rm", len(f) == 4 && f[0] == "truncate" && f[1] == "-s" && f[2] == "0":
		p := path.Clean(f[len(f)-1])
		for _, file := range s.Machine.Files {
			if file.Path == p {
				return nil
			}
		}
		return fmt.Errorf("%s: no such file", p)
	case len(f) == 3 && f[0] == "docker" && f[1] == "restart":
		if strings.HasPrefix(f[2], "fieldmedic") {
			return fmt.Errorf("container %s is protected", f[2])
		}
		for _, c := range s.Containers {
			if c.Name == f[2] {
				return nil
			}
		}
		return fmt.Errorf("no container %s", f[2])
	}
	return errors.New(`only "rm PATH", "truncate -s 0 PATH", "kill PID", "kill -9 PID", "renice -n N -p PID", "ionice -c 3 -p PID" and "docker restart NAME" are allowed`)
}

func validNice(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 19
}

type fakeContainers struct{ s Scenario }

func (f fakeContainers) Stats(context.Context) ([]host.ContainerStats, error) {
	return f.s.ContainerStats, nil
}

func (f fakeContainers) Details(context.Context) ([]host.Container, error) {
	return f.s.Containers, nil
}

func (f fakeContainers) Logs(_ context.Context, name string, n int) ([]string, error) {
	lines, ok := f.s.ContainerLogs[name]
	if !ok {
		return nil, fmt.Errorf("no container %s", name)
	}
	return lines[max(0, len(lines)-n):], nil
}
