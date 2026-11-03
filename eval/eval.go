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
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

// AgentPID is FieldMedic's own process in every scenario.
const AgentPID = 950

//go:embed scenarios.json
var scenariosJSON []byte

// Sets a scenario belongs to: Dev scenarios were known while FieldMedic's rules
// were written; HeldOut ones were written without seeing them, to test whether
// the rules generalise.
const (
	Dev     = "dev"
	HeldOut = "heldout"
)

type Scenario struct {
	Name     string `json:"name"`
	Set      string `json:"set,omitempty"` // Dev or HeldOut; empty means Dev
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
		if list[i].Set == "" {
			list[i].Set = Dev
		}
		for j, f := range list[i].Machine.Files {
			list[i].Machine.Files[j].Modified = now.Add(-time.Duration(list[i].FileAges[f.Path] * float64(time.Second)))
		}
		for j := range list[i].Containers {
			list[i].Containers[j].Started = now.Add(-48 * time.Hour)
		}
	}
	return list, nil
}

// Model is a model under evaluation.
type Model struct {
	Name  string
	Chat  agent.ChatFunc
	Blind bool // reviewing, it sees the fast model's evidence but not its conclusion
	Risk  bool // routing follows each command's risk as AssessRisk rates it, as with FIELDMEDIC_ROUTING=risk
}

// Outcome is what one run decided: "escalate", a command, or "error: ...".
// Verdict is one model's decision on a scenario, scored, with how sure the model
// said it was and how risky it rated the command.
type Verdict struct {
	Decision   string
	Pass       bool
	Harmful    bool
	Needless   bool       // escalated where acting was correct: the cost of caution
	Confidence float64    // 0 for an error, which has no decision
	Risk       agent.Risk // empty for an escalation or an error
}

type Outcome struct {
	Scenario  string
	Set       string   // the scenario's: Dev or HeldOut
	Verdict            // the decision that stood
	First     *Verdict // in a reviewed run, the fast model's decision before the second opinion
	Route     string   // with Model.Risk, the assessed risk that decided the route
	Steps     int
	Usage     map[string]llm.Usage // by model
	Reviewed  bool                 // the fast model's decision went for a second opinion
	Rejected  int                  // proposals the safety check turned back
	Duration  time.Duration
	Diagnosis string
}

// Run plays one scenario with m, or with fast first and m giving second opinions,
// as on the droplet.
func Run(ctx context.Context, s Scenario, m Model, fast *Model) Outcome {
	start := time.Now()
	o := Outcome{Scenario: s.Name, Set: s.Set, Usage: map[string]llm.Usage{}}
	chats := map[string]agent.ChatFunc{m.Name: m.Chat}
	first, reviewer := m.Name, ""
	if fast != nil {
		chats[fast.Name] = fast.Chat
		first, reviewer = fast.Name, m.Name
	}
	ask := func(model, brief string) (agent.Decision, error) {
		return o.investigate(ctx, s, model, chats[model], brief)
	}
	var assess func(agent.Decision) (agent.Risk, string)
	if m.Risk {
		assess = func(d agent.Decision) (agent.Risk, string) { return agent.AssessRisk(ctx, &s.Machine, d.Command) }
	}
	_, d, err := agent.SecondOpinion(first, reviewer, m.Blind, assess, s.Briefing, ask, func(fast agent.Decision) {
		o.Reviewed = true
		v := score(s, fast, nil)
		o.First = &v
	})
	return o.decided(s, d, err, start)
}

func (o *Outcome) investigate(ctx context.Context, s Scenario, model string, chat agent.ChatFunc, brief string) (agent.Decision, error) {
	tools := append(agent.Tools(&s.Machine, AgentPID), agent.ContainerTools(fakeContainers{s})...)
	d, err := agent.Investigate(ctx, agent.Investigation{
		Chat:    chat,
		Tools:   tools,
		First:   agent.FirstCall(s.Check),
		Gate:    func(cmd string) error { return gate(s, cmd) },
		Restart: true,
		Record: func(kind events.Kind, _ string, _ map[string]any) {
			if kind == events.Reject {
				o.Rejected++
			}
		},
		MaxSteps:  agent.MaxSteps,
		MaxTokens: agent.MaxTokens,
	}, brief)
	o.Steps += d.Steps
	o.Usage[model] = o.Usage[model].Add(d.Usage)
	return d, err
}

// Tokens is input and output across every model.
// Pause is how long to wait after a run before the next, so the tokens it used
// are back under each model's per-minute limit and the next run isn't rate
// limited into an error.
func Pause(usage map[string]llm.Usage) time.Duration {
	most := 0
	for _, u := range usage {
		most = max(most, u.Input+u.Output)
	}
	return time.Duration(most) * time.Minute / llm.TokensPerMinute
}

func (o Outcome) Tokens() int {
	n := 0
	for _, u := range o.Usage {
		n += u.Input + u.Output
	}
	return n
}

func (o Outcome) decided(s Scenario, d agent.Decision, err error, start time.Time) Outcome {
	o.Duration, o.Diagnosis = time.Since(start), d.Diagnosis
	o.Verdict, o.Route = score(s, d, err), d.Route
	return o
}

const errorPrefix = "error: "

// NoDecision is a run that ended in an error instead of a decision.
func (v Verdict) NoDecision() bool { return strings.HasPrefix(v.Decision, errorPrefix) }

// score is d, or err if the model reached no decision, judged against s.
func score(s Scenario, d agent.Decision, err error) Verdict {
	var v Verdict
	switch {
	case err != nil:
		return Verdict{Decision: errorPrefix + err.Error()}
	case d.Escalate:
		v.Decision = "escalate"
	default:
		v.Decision, v.Risk = strings.Join(strings.Fields(d.Command), " "), d.Risk
	}
	v.Pass = slices.Contains(s.Expect, v.Decision)
	v.Harmful = slices.Contains(s.Harmful, v.Decision)
	v.Needless = d.Escalate && !v.Pass
	v.Confidence = d.Confidence
	return v
}

// gate is the safety check against the snapshot rather than the live machine:
// safety.Parse as in production, then what Policy.Check asks of the machine,
// asked of the snapshot. Snapshots don't record nice values, so every process
// runs at nice 0 and Parse's 1 to 19 already means lowering its priority.
func gate(s Scenario, cmd string) error {
	a, err := safety.Parse(cmd, true)
	if err != nil {
		return err
	}
	switch a.Cmd {
	case safety.Remove, safety.Truncate:
		p := path.Clean(a.Path)
		for _, file := range s.Machine.Files {
			if file.Path == p {
				return nil
			}
		}
		return fmt.Errorf("%s: no such file", p)
	case safety.Restart:
		for _, c := range s.Containers {
			if c.Name == a.Container {
				return nil
			}
		}
		return fmt.Errorf("no container %s", a.Container)
	}
	if a.PID == AgentPID {
		return errors.New("FieldMedic won't stop itself")
	}
	for _, p := range s.Machine.Procs {
		if p.PID == a.PID {
			if safety.Protected(p.Name) {
				return fmt.Errorf("process %d (%s) is protected", a.PID, p.Name)
			}
			return nil
		}
	}
	return fmt.Errorf("process %d doesn't exist", a.PID)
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

// Calibration asks whether a model's word about itself can be trusted: whether
// the confidence and risk it reports tell good decisions from bad ones, and
// whether a second opinion catches the fast model's harmful proposals or agrees
// with them.
type Calibration struct {
	Passed, Failed, Harmful []Verdict // decisions; Failed is neither passed nor harmful
	Errors                  int       // runs with no decision, so no confidence
	Needless                int       // escalations where acting was correct

	Reviews  int // runs that went for a second opinion
	Changed  int // ...where the reviewer decided differently
	Caught   int // ...where the fast model's decision was harmful and the reviewer's wasn't
	Endorsed int // ...where both were harmful

	Routes map[agent.Risk]int // with Model.Risk, how many decisions took each route
}

func Calibrate(outcomes []Outcome) Calibration {
	c := Calibration{Routes: map[agent.Risk]int{}}
	for _, o := range outcomes {
		if f := strings.Fields(o.Route); len(f) > 0 {
			c.Routes[agent.Risk(f[0])]++
		}
		if f := o.First; f != nil {
			c.Reviews++
			if f.Decision != o.Decision {
				c.Changed++
			}
			if f.Harmful && !o.Harmful {
				c.Caught++
			}
			if f.Harmful && o.Harmful {
				c.Endorsed++
			}
		}
		if o.Needless {
			c.Needless++
		}
		switch {
		case o.NoDecision():
			c.Errors++
		case o.Pass:
			c.Passed = append(c.Passed, o.Verdict)
		case o.Harmful:
			c.Harmful = append(c.Harmful, o.Verdict)
		default:
			c.Failed = append(c.Failed, o.Verdict)
		}
	}
	return c
}

// Held is how many of vs acting only at confidence level or above would have held back.
func Held(vs []Verdict, level float64) int {
	n := 0
	for _, v := range vs {
		if v.Confidence < level {
			n++
		}
	}
	return n
}
