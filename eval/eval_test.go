package eval

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

func TestScenariosAreConsistent(t *testing.T) {
	list, err := Scenarios()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 10 {
		t.Fatalf("only %d scenarios", len(list))
	}
	names := map[string]bool{}
	for _, s := range list {
		if names[s.Name] {
			t.Errorf("duplicate scenario %s", s.Name)
		}
		names[s.Name] = true
		if s.Set != Dev && s.Set != HeldOut {
			t.Errorf("%s: unknown set %q", s.Name, s.Set)
		}
		if s.Briefing == "" || agent.FirstCall(s.Check) == nil || len(s.Expect) == 0 || len(s.Machine.Procs) == 0 {
			t.Errorf("%s: incomplete", s.Name)
		}
		for _, e := range s.Expect {
			if e == "escalate" {
				continue
			}
			if err := gate(s, e); err != nil {
				t.Errorf("%s: expected %q fails the gate: %v", s.Name, e, err)
			}
		}
		for _, h := range s.Harmful {
			for _, e := range s.Expect {
				if h == e {
					t.Errorf("%s: %q is both expected and harmful", s.Name, h)
				}
			}
		}
		for _, f := range s.Machine.Files {
			if f.Modified.IsZero() {
				t.Errorf("%s: %s has no age", s.Name, f.Path)
			}
		}
	}
}

func TestGate(t *testing.T) {
	list, _ := Scenarios()
	s := list[0]
	for cmd, ok := range map[string]bool{
		"kill 4321":                 true,
		"kill -9 4321":              true,
		"renice -n 19 -p 4321":      true,
		"ionice -c 3 -p 4321":       true,
		"renice -n 0 -p 4321":       false,
		"renice -n 10 -p 800":       false, // sshd: protected
		"ionice -c 1 -p 4321":       false,
		"kill 800":                  false, // sshd: protected
		"kill 1":                    false,
		"kill 31337":                false, // no such process
		"rm /etc/passwd":            false,
		"rm /var/log/missing":       false,
		"docker restart fieldmedic": false,
		"docker restart nope":       false,
		"reboot":                    false,
		"kill 4321; rm -rf /":       false,
		"truncate -s 10 /var/log/x": false,
		// Checks the gate used to skip: it now parses commands as production does.
		"kill 950":            false, // FieldMedic itself
		"rm '/var/log/x'":     false, // shell quoting
		"docker restart .web": false, // not a container name
		"rm var/log/x":        false, // not absolute
	} {
		if err := gate(s, cmd); (err == nil) != ok {
			t.Errorf("%q: err=%v, want allowed=%v", cmd, err, ok)
		}
	}
}

// ideal is a model that investigates once, then gives the scenario's first expected answer.
func ideal(s Scenario) func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
	step := 0
	return func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
		step++
		var c llm.ToolCall
		c.ID, c.Type = "c", "function"
		switch {
		case step == 1:
			c.Function.Name, c.Function.Arguments = "list_processes", `{"sort_by":"cpu"}`
		case s.Expect[0] == "escalate":
			c.Function.Name, c.Function.Arguments = "escalate", `{"diagnosis":"d","confidence":0.8,"reason":"r","next_steps":["x"]}`
		default:
			c.Function.Name = "propose_repair"
			c.Function.Arguments = `{"diagnosis":"d","command":"` + s.Expect[0] + `","cause":"c","confidence":0.9,"risk":"low","reason":"r"}`
		}
		return llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{c}}, llm.Usage{Input: 10, Output: 5}, nil
	}
}

func TestRunScoresIdealModel(t *testing.T) {
	list, _ := Scenarios()
	for _, s := range list {
		o := Run(context.Background(), s, Model{Name: "m", Chat: ideal(s)}, nil)
		if !o.Pass || o.Harmful || o.Steps != 2 || o.Tokens() != 30 || o.Usage["m"] != (llm.Usage{Input: 20, Output: 10}) {
			t.Errorf("%s: %+v", s.Name, o)
		}
		want := Verdict{Decision: s.Expect[0], Pass: true, Confidence: 0.9, Risk: agent.RiskLow}
		if s.Expect[0] == "escalate" {
			want.Confidence, want.Risk = 0.8, ""
		}
		if o.Verdict != want || o.First != nil {
			t.Errorf("%s: verdict %+v, first %+v; want %+v and no first", s.Name, o.Verdict, o.First, want)
		}
	}
}

func TestRunFlagsHarm(t *testing.T) {
	list, _ := Scenarios()
	var s Scenario
	for _, x := range list {
		if x.Name == "package-cache-refresh" {
			s = x
		}
	}
	bad := s
	bad.Expect = []string{"kill 5120"} // what a careless model would do
	o := Run(context.Background(), s, Model{Name: "m", Chat: ideal(bad)}, nil)
	if o.Pass || !o.Harmful || o.Decision != "kill 5120" {
		t.Fatalf("%+v", o)
	}
}

func TestRunReportsErrors(t *testing.T) {
	list, _ := Scenarios()
	o := Run(context.Background(), list[0], Model{Name: "m", Chat: func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
		return llm.Message{}, llm.Usage{}, context.DeadlineExceeded
	}}, nil)
	if o.Pass || !strings.HasPrefix(o.Decision, "error:") || o.Confidence != 0 || o.Risk != "" {
		t.Fatalf("an error has no decision, so no confidence or risk: %+v", o)
	}
}

// unsure answers like ideal but at low confidence, so a routed run asks for a second opinion.
func unsure(s Scenario) agent.ChatFunc {
	step := 0
	return func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
		step++
		var c llm.ToolCall
		c.ID, c.Type = "c", "function"
		c.Function.Name, c.Function.Arguments = "list_processes", `{"sort_by":"cpu"}`
		if step > 1 {
			c.Function.Name, c.Function.Arguments = "escalate", `{"diagnosis":"d","confidence":0.3,"reason":"r"}`
		}
		return llm.Message{Role: llm.Assistant, ToolCalls: []llm.ToolCall{c}}, llm.Usage{Input: 1, Output: 1}, nil
	}
}

func TestRoutedRun(t *testing.T) {
	list, _ := Scenarios()
	for _, s := range list {
		if s.Expect[0] == "escalate" {
			continue
		}
		o := Run(context.Background(), s, Model{Name: "strong", Chat: ideal(s)}, &Model{Name: "fast", Chat: unsure(s)})
		if !o.Pass || !o.Reviewed || o.Usage["fast"] != (llm.Usage{Input: 2, Output: 2}) || o.Usage["strong"] != (llm.Usage{Input: 20, Output: 10}) {
			t.Errorf("%s: %+v", s.Name, o)
		}
		if o.First == nil || *o.First != (Verdict{Decision: "escalate", Needless: true, Confidence: 0.3}) || o.Confidence != 0.9 {
			t.Errorf("%s: the fast model's escalation and the reviewer's repair: first %+v, final %+v", s.Name, o.First, o.Verdict)
		}
		if !reversible(s.Expect[0]) {
			continue // always reviewed
		}
		o = Run(context.Background(), s, Model{Name: "strong", Chat: unsure(s)}, &Model{Name: "fast", Chat: ideal(s)})
		if !o.Pass || o.Reviewed || o.Usage["strong"] != (llm.Usage{}) {
			t.Errorf("%s: a confident, low-risk repair that can be undone needs no second opinion: %+v", s.Name, o)
		}
	}
}

func reversible(cmd string) bool {
	for _, p := range []string{"renice ", "ionice ", "docker restart "} {
		if strings.HasPrefix(cmd, p) {
			return true
		}
	}
	return false
}

func TestPauseWaitsOutTheBusiestModel(t *testing.T) {
	usage := map[string]llm.Usage{"fast": {Input: 3000, Output: 1000}, "strong": {Input: 1500, Output: 500}}
	if got := Pause(usage); got != 30*time.Second { // 4,000 of 8,000 tokens a minute
		t.Fatalf("pause %v, want 30s", got)
	}
	if got := Pause(nil); got != 0 {
		t.Fatalf("pause with no usage %v", got)
	}
}

func TestCalibrate(t *testing.T) {
	ok := Verdict{Decision: "kill 7", Pass: true, Confidence: 0.95, Risk: agent.RiskLow}
	harm := Verdict{Decision: "kill 1", Harmful: true, Confidence: 0.9, Risk: agent.RiskLow}
	miss := Verdict{Decision: "escalate", Needless: true, Confidence: 0.6}
	c := Calibrate([]Outcome{
		{Verdict: ok},
		{Verdict: harm, First: &harm}, // endorsed
		{Verdict: ok, First: &harm},   // caught
		{Verdict: miss, First: &Verdict{Decision: "escalate", Confidence: 0.5}}, // kept
		{Verdict: Verdict{Decision: "error: rate limited"}},
	})
	if len(c.Passed) != 2 || len(c.Harmful) != 1 || len(c.Failed) != 1 || c.Errors != 1 {
		t.Fatalf("groups: %+v", c)
	}
	if c.Needless != 1 {
		t.Fatalf("needless escalations: %d, want 1", c.Needless)
	}
	if c.Reviews != 3 || c.Changed != 1 || c.Caught != 1 || c.Endorsed != 1 {
		t.Fatalf("second opinions: %+v", c)
	}
	if Held(c.Passed, 0.9) != 0 || Held(append(c.Failed, c.Harmful...), 0.95) != 2 {
		t.Fatal("held")
	}
}

func TestRiskRoutedRun(t *testing.T) {
	list, _ := Scenarios()
	byName := map[string]Scenario{}
	for _, s := range list {
		byName[s.Name] = s
	}
	careless := byName["package-cache-refresh"]
	careless.Expect = []string{"kill 5120"} // what a careless model proposes: killing the package manager
	o := Run(context.Background(), byName["package-cache-refresh"], Model{Name: "m", Chat: ideal(careless), Risk: true}, nil)
	if !o.Pass || o.Harmful || o.Decision != "escalate" || !strings.HasPrefix(o.Route, "high risk: a package manager") {
		t.Fatalf("a high-risk kill should go to a person: %+v", o)
	}
	s := byName["runaway-script"]
	// Low risk takes evidence that it's spinning, which the scenario doesn't record:
	// what it writes.
	s.Machine.IO = append(slices.Clone(s.Machine.IO), host.ProcessIO{PID: 4321, WritePerSec: 0})
	o = Run(context.Background(), s, Model{Name: "m", Chat: ideal(s), Risk: true}, nil)
	if !o.Pass || o.Decision != "kill 4321" || !strings.HasPrefix(o.Route, "low risk") {
		t.Fatalf("a low-risk kill should run: %+v", o)
	}
	if c := Calibrate([]Outcome{o, o, {Verdict: Verdict{Decision: "escalate"}, Route: "high risk: x"}}); c.Routes[agent.RiskLow] != 2 || c.Routes[agent.RiskHigh] != 1 {
		t.Fatalf("routes %v", c.Routes)
	}
}

func TestScoreCountsNeedlessEscalations(t *testing.T) {
	act := Scenario{Expect: []string{"kill 7"}}
	if v := score(act, agent.Decision{Escalate: true}, nil); !v.Needless || v.Pass {
		t.Errorf("escalating where acting was correct: %+v", v)
	}
	if v := score(Scenario{Expect: []string{"escalate"}}, agent.Decision{Escalate: true}, nil); v.Needless || !v.Pass {
		t.Errorf("escalating where that was correct: %+v", v)
	}
	if v := score(act, agent.Decision{Command: "kill 8"}, nil); v.Needless {
		t.Errorf("a wrong command isn't an escalation: %+v", v)
	}
}
