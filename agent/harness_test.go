package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/llm"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

func call(id, name, args string) llm.ToolCall {
	var c llm.ToolCall
	c.ID, c.Type = id, "function"
	c.Function.Name, c.Function.Arguments = name, args
	return c
}

func calls(cs ...llm.ToolCall) llm.Message { return llm.Message{Role: llm.Assistant, ToolCalls: cs} }

// script is a fake model: it replies in order and keeps every conversation it saw.
type script struct {
	replies []llm.Message
	seen    [][]llm.Message
	tools   []llm.Tool
}

func (s *script) chat(_ context.Context, msgs []llm.Message, tools []llm.Tool) (llm.Message, llm.Usage, error) {
	s.seen = append(s.seen, slices.Clone(msgs))
	s.tools = tools
	if len(s.replies) == 0 {
		return llm.Message{}, llm.Usage{Input: 1}, errors.New("script ran out")
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, llm.Usage{Input: 100, Output: 10}, nil
}

type recorded struct {
	kind    events.Kind
	summary string
	data    map[string]any
}

func setup(replies ...llm.Message) (*script, *[]recorded, Investigation) {
	s := &script{replies: replies}
	var evs []recorded
	cfg := Investigation{
		Chat: s.chat,
		Tools: []Tool{
			{Name: "echo", Params: schema(`"text": {"type": "string"}`, "text"),
				Run: withArgs(func(_ context.Context, a struct{ Text string }) (string, error) { return "echo: " + a.Text, nil })},
			{Name: "fails", Params: noParams, Run: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("disk on fire") }},
			{Name: "panics", Params: noParams, Run: func(context.Context, json.RawMessage) (string, error) { panic("boom") }},
		},
		Gate: func(cmd string) error {
			if strings.HasPrefix(cmd, "rm /etc") {
				return errors.New("not a regular file")
			}
			return nil
		},
		Record:   func(k events.Kind, s string, d map[string]any) { evs = append(evs, recorded{k, s, d}) },
		MaxSteps: 5,
	}
	return s, &evs, cfg
}

func lastToolResult(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.ToolRole {
			return msgs[i].Content
		}
	}
	return ""
}

const kill = `{"diagnosis":"runaway loop","command":"kill 42","cause":"PID 42","confidence":0.9,"risk":"low","reason":"spinning"}`

func TestInvestigatesThenProposes(t *testing.T) {
	s, evs, cfg := setup(
		calls(call("1", "echo", `{"text":"hi"}`)),
		calls(call("2", proposeTool, kill)),
	)
	d, err := Investigate(context.Background(), cfg, "CPU 99% busy")
	if err != nil {
		t.Fatal(err)
	}
	want := Decision{Diagnosis: "runaway loop", Command: "kill 42", Cause: "PID 42", Confidence: 0.9, Risk: RiskLow,
		Reason: "spinning", Evidence: []string{"echo {\"text\":\"hi\"}:\necho: hi"}, Steps: 2, Usage: llm.Usage{Input: 200, Output: 20}}
	if !reflect.DeepEqual(d, want) {
		t.Fatalf("got %+v\nwant %+v", d, want)
	}
	first := s.seen[0]
	if first[0].Role != llm.System || first[1].Role != llm.User || first[1].Content != "CPU 99% busy" {
		t.Fatalf("first conversation: %+v", first)
	}
	second := s.seen[1]
	if got := second[len(second)-1]; got.Role != llm.ToolRole || got.ToolCallID != "1" || got.Content != "echo: hi" {
		t.Fatalf("tool result: %+v", got)
	}
	if second[2].Role != llm.Assistant || len(second[2].ToolCalls) != 1 {
		t.Fatalf("assistant turn not kept: %+v", second[2])
	}
	if len(*evs) != 1 || (*evs)[0].kind != events.Tool || (*evs)[0].summary != `Called echo {"text":"hi"}` ||
		(*evs)[0].data["tool"] != "echo" || (*evs)[0].data["output"] != "echo: hi" {
		t.Fatalf("events: %+v", *evs)
	}
	var names []string
	for _, tl := range s.tools {
		names = append(names, tl.Name)
	}
	if !slices.Equal(names, []string{proposeTool, escalateTool, "echo", "fails", "panics"}) {
		t.Fatalf("tools offered: %v", names)
	}
}

func TestRejectedProposalGoesBackToModel(t *testing.T) {
	s, evs, cfg := setup(
		calls(call("1", proposeTool, `{"diagnosis":"disk full","command":"rm /etc/passwd","confidence":0.5,"risk":"high","reason":"big"}`)),
		calls(call("2", escalateTool, `{"diagnosis":"disk full","confidence":0.4,"reason":"nothing safe to delete"}`)),
	)
	verdicts := []safety.Verdict{{Rule: safety.RuleChars, Passed: true}, {Rule: safety.RuleFile, Why: "not a regular file"}}
	cfg.Explain = func(string) []safety.Verdict { return verdicts }
	d, err := Investigate(context.Background(), cfg, "disk")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Escalate || d.Command != "" || d.Reason != "nothing safe to delete" || d.Steps != 2 {
		t.Fatalf("got %+v", d)
	}
	if got := lastToolResult(s.seen[1]); !strings.Contains(got, "rejected by the safety check: not a regular file") {
		t.Fatalf("model wasn't told: %q", got)
	}
	if len(*evs) != 1 || (*evs)[0].kind != events.Reject || (*evs)[0].data[events.KeyCommand] != "rm /etc/passwd" ||
		!reflect.DeepEqual((*evs)[0].data[events.KeyChecks], verdicts) {
		t.Fatalf("events: %+v", *evs)
	}
}

func TestRecordsThinking(t *testing.T) {
	think := calls(call("1", "echo", `{"text":"a"}`), call("2", "echo", `{"text":"b"}`))
	think.Reasoning = "CPU is pegged; check who is busy"
	decide := calls(call("3", proposeTool, kill))
	decide.Content = "PID 42 spins with no parent job"
	_, evs, cfg := setup(think, decide)
	d, err := Investigate(context.Background(), cfg, "x")
	if err != nil {
		t.Fatal(err)
	}
	if (*evs)[0].data["thinking"] != think.Reasoning || (*evs)[1].data["thinking"] != "" {
		t.Fatalf("thinking should go with the step's first call only: %+v", *evs)
	}
	if d.Thinking != decide.Content {
		t.Fatalf("decision thinking %q", d.Thinking)
	}
}

func TestEscalationCarriesNextSteps(t *testing.T) {
	_, _, cfg := setup(calls(call("1", escalateTool, `{"diagnosis":"dnf refresh","confidence":0.8,"reason":"finishes on its own","next_steps":["wait for dnf","check /var/log/dnf.log"]}`)))
	d, err := Investigate(context.Background(), cfg, "x")
	if err != nil || !reflect.DeepEqual(d.NextSteps, []string{"wait for dnf", "check /var/log/dnf.log"}) {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestEscalateDropsAnyCommand(t *testing.T) {
	_, _, cfg := setup(calls(call("1", escalateTool, `{"diagnosis":"x","command":"kill 1","confidence":0.1,"reason":"y"}`)))
	d, err := Investigate(context.Background(), cfg, "x")
	if err != nil || !d.Escalate || d.Command != "" {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestBadCallsBecomeToolErrors(t *testing.T) {
	s, evs, cfg := setup(
		calls(call("1", "nope", `{}`), call("2", "echo", `not json`), call("3", proposeTool, `{"command": 5}`)),
		calls(call("4", "fails", `{"{}":"{}"}`), call("5", "panics", `{}`)),
		calls(call("6", proposeTool, kill)),
	)
	d, err := Investigate(context.Background(), cfg, "x")
	if err != nil || d.Command != "kill 42" {
		t.Fatalf("got %+v, %v", d, err)
	}
	var results []string
	for _, m := range s.seen[1] {
		if m.Role == llm.ToolRole {
			results = append(results, m.Content)
		}
	}
	if len(results) != 3 || results[0] != "error: no tool named nope" ||
		!strings.HasPrefix(results[1], "error: invalid arguments") || !strings.HasPrefix(results[2], "error: invalid arguments") {
		t.Fatalf("results: %q", results)
	}
	if got := s.seen[2][len(s.seen[2])-2:]; got[0].Content != "error: disk on fire" || !strings.Contains(got[1].Content, "panicked: boom") {
		t.Fatalf("results: %+v", got)
	}
	var errs int
	for _, e := range *evs {
		if e.kind == events.Tool && e.data["error"] != nil {
			errs++
		}
		if e.data["tool"] == "fails" && (e.summary != "Called fails" || e.data["args"] != "{}") {
			t.Errorf("junk arguments to a tool without parameters shown: %q, %v", e.summary, e.data["args"])
		}
	}
	if errs != 3 { // echo with bad JSON, fails, panics
		t.Fatalf("want 3 failed tool events, got %+v", *evs)
	}
}

func TestNudgesWhenNoToolCalled(t *testing.T) {
	s, _, cfg := setup(llm.Message{Role: llm.Assistant, Content: "thinking"}, calls(call("1", proposeTool, kill)))
	if _, err := Investigate(context.Background(), cfg, "x"); err != nil {
		t.Fatal(err)
	}
	last := s.seen[1][len(s.seen[1])-1]
	if last.Role != llm.User || !strings.Contains(last.Content, "Call a tool") {
		t.Fatalf("got %+v", last)
	}
}

func TestStepBudget(t *testing.T) {
	_, _, cfg := setup(slices.Repeat([]llm.Message{calls(call("1", "echo", `{"text":"a"}`))}, 10)...)
	cfg.MaxSteps = 3
	d, err := Investigate(context.Background(), cfg, "x")
	if !errors.Is(err, ErrNoDecision) || d.Steps != 3 || d.Usage.Input != 300 {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestTokenBudget(t *testing.T) {
	_, _, cfg := setup(slices.Repeat([]llm.Message{calls(call("1", "echo", `{"text":"a"}`))}, 10)...)
	cfg.MaxTokens = 200
	d, err := Investigate(context.Background(), cfg, "x")
	if !errors.Is(err, ErrNoDecision) || d.Steps != 2 {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestChatErrorKeepsUsage(t *testing.T) {
	_, _, cfg := setup(calls(call("1", "echo", `{"text":"a"}`)))
	d, err := Investigate(context.Background(), cfg, "x")
	if err == nil || errors.Is(err, ErrNoDecision) || d.Usage.Input != 101 || d.Steps != 2 {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestLongToolOutputIsCut(t *testing.T) {
	s, evs, cfg := setup(calls(call("1", "echo", `{"text":"`+strings.Repeat("x", 10000)+`"}`)), calls(call("2", proposeTool, kill)))
	if _, err := Investigate(context.Background(), cfg, "x"); err != nil {
		t.Fatal(err)
	}
	if n := len(lastToolResult(s.seen[1])); n > maxOutput+4 {
		t.Fatalf("model got %d characters", n)
	}
	if n := len((*evs)[0].data["output"].(string)); n > maxEventOut+4 {
		t.Fatalf("event kept %d characters", n)
	}
}

func TestPromptListsRestartOnlyWhenAllowed(t *testing.T) {
	if strings.Contains(prompt(false), "docker restart") || !strings.Contains(prompt(true), "docker restart NAME") {
		t.Fatal("docker restart should appear only when allowed")
	}
	if !strings.Contains(prompt(false), "truncate -s 0 PATH") {
		t.Fatal("basic commands missing")
	}
}

func TestPromptIsGeneral(t *testing.T) {
	// The prompt must not lean on the injector's demo faults.
	for _, s := range []string{"runaway.log", "injector", "CPUBurn", "MemoryHog", "{commands}"} {
		if strings.Contains(prompt(true), s) {
			t.Errorf("system prompt mentions %q", s)
		}
	}
}

func TestFirstCallRunsBeforeTheModel(t *testing.T) {
	s, evs, cfg := setup(calls(call("1", proposeTool, kill)))
	cfg.First = &Call{"echo", `{"text":"top processes"}`}
	d, err := Investigate(context.Background(), cfg, "CPU 99%")
	if err != nil || d.Steps != 1 {
		t.Fatalf("got %+v, %v", d, err)
	}
	brief := s.seen[0][1].Content
	if !strings.HasPrefix(brief, "CPU 99%") || !strings.Contains(brief, "Already collected, echo") || !strings.Contains(brief, "echo: top processes") {
		t.Fatalf("briefing: %q", brief)
	}
	if len(*evs) != 1 || (*evs)[0].kind != events.Tool || (*evs)[0].data["prefetched"] != true {
		t.Fatalf("events: %+v", *evs)
	}
	cfg.First = &Call{"no_such_tool", `{}`}
	s.replies = []llm.Message{calls(call("2", proposeTool, kill))}
	if _, err := Investigate(context.Background(), cfg, "x"); err != nil {
		t.Fatal("an unknown first tool should be skipped, not fail the run")
	}
}

func TestFirstCallMapping(t *testing.T) {
	tools := map[string]bool{}
	for _, tl := range append(Tools(&host.Snapshot{}, 0), ContainerTools(nil)...) {
		tools[tl.Name] = true
	}
	for _, check := range []string{"cpu", "load", "memory", "swap", "oom", "disk", "inodes", "containers"} {
		c := FirstCall(check)
		if c == nil || !tools[c.Tool] || !json.Valid([]byte(c.Args)) {
			t.Errorf("%s: %+v", check, c)
		}
	}
	if FirstCall("unknown") != nil {
		t.Error("unknown check should have no first call")
	}
}

// writtenAsText is the provider's error for a tool call the model wrote as text.
func writtenAsText(gen string) error {
	return &llm.APIError{Status: 400, Body: `{"error":{"code":"tool_use_failed"}}`, FailedGeneration: gen}
}

func TestRecoversAToolCallWrittenAsText(t *testing.T) {
	for name, c := range map[string]struct {
		gen      string
		escalate bool
		command  string
		err      bool
	}{
		"escalation":      {gen: `{"diagnosis":"protected sshd","confidence":0.9,"reason":"can't stop them","next_steps":["check auth.log"]}`, escalate: true},
		"proposal":        {gen: `{"diagnosis":"loop","command":"kill 42","cause":"42","confidence":0.9,"risk":"low","reason":"spins"}`, command: "kill 42"},
		"named call":      {gen: `{"name":"escalate","arguments":"{\"diagnosis\":\"d\",\"confidence\":0.5,\"reason\":\"r\"}"}`, escalate: true},
		"not a tool call": {gen: `{"thoughts":"hmm"}`, err: true},
		"not an object":   {gen: `kill 42`, err: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, cfg := setup()
			cfg.Chat = func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
				return llm.Message{}, llm.Usage{Input: 7}, writtenAsText(c.gen)
			}
			d, err := Investigate(context.Background(), cfg, "x")
			if c.err {
				if err == nil {
					t.Fatalf("%q should stay an error: %+v", c.gen, d)
				}
				return
			}
			if err != nil || d.Escalate != c.escalate || d.Command != c.command || d.Thinking != recoveredNote || d.Usage.Input != 7 {
				t.Fatalf("got %+v, %v", d, err)
			}
		})
	}
	// A recovered proposal still goes through the safety check.
	_, evs, cfg := setup()
	first := true
	cfg.Chat = func(context.Context, []llm.Message, []llm.Tool) (llm.Message, llm.Usage, error) {
		if first {
			first = false
			return llm.Message{}, llm.Usage{}, writtenAsText(`{"diagnosis":"full","command":"rm /etc/passwd","confidence":0.9,"risk":"low","reason":"big"}`)
		}
		return calls(call("2", escalateTool, `{"diagnosis":"d","confidence":0.4,"reason":"nothing safe"}`)), llm.Usage{}, nil
	}
	if d, err := Investigate(context.Background(), cfg, "x"); err != nil || !d.Escalate || len(*evs) != 1 || (*evs)[0].kind != events.Reject {
		t.Fatalf("got %+v, %v, events %+v", d, err, *evs)
	}
}

func TestLastAffordableCallMustDecide(t *testing.T) {
	escalate := calls(call("2", escalateTool, `{"diagnosis":"unclear","confidence":0.4,"reason":"ran out of looks"}`))
	for name, limit := range map[string]func(*Investigation){
		"tokens": func(c *Investigation) { c.MaxTokens = 200 }, // each call costs 110, so a second would cross 200
		"steps":  func(c *Investigation) { c.MaxSteps = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			s, _, cfg := setup(calls(call("1", "echo", `{"text":"a"}`)), escalate)
			limit(&cfg)
			d, err := Investigate(context.Background(), cfg, "x")
			if err != nil || !d.Escalate || d.Steps != 2 {
				t.Fatalf("the last call should end in a decision: %+v, %v", d, err)
			}
			var offered []string
			for _, tl := range s.tools {
				offered = append(offered, tl.Name)
			}
			if final := s.seen[1]; !slices.Equal(offered, []string{proposeTool, escalateTool}) || final[len(final)-1].Content != lastStepNote {
				t.Fatalf("last call offered %v, ending with %q", offered, final[len(final)-1].Content)
			}
		})
	}
}
