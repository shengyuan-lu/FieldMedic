package safety

import "errors"

// Rule is one condition the safety check verifies about a command.
type Rule string

const (
	RuleChars     Rule = "No shell syntax"
	RuleCommand   Rule = "An allowed command"
	RulePath      Rule = "An absolute path"
	RuleFile      Rule = "An existing regular file"
	RuleNice      Rule = "Priority 1 to 19"
	RulePID       Rule = "Not init (PID 1)"
	RuleProcess   Rule = "Not FieldMedic or a protected process"
	RuleLowers    Rule = "Only lowers the priority"
	RuleContainer Rule = "Not one of FieldMedic's containers"
)

// RuleError is a command breaking rule. Its message is the underlying error's, so
// the model and the logs read the same as without it.
type RuleError struct {
	Rule Rule
	Err  error
}

func (e *RuleError) Error() string { return e.Err.Error() }
func (e *RuleError) Unwrap() error { return e.Err }

func broke(r Rule, err error) error { return &RuleError{r, err} }

// trail collects the rules a command passed, as Check passes them; nil collects nothing.
type trail []Rule

func (t *trail) pass(r Rule) {
	if t != nil {
		*t = append(*t, r)
	}
}

// Verdict is how a command fared against one rule.
type Verdict struct {
	Rule   Rule   `json:"rule"`
	Passed bool   `json:"passed"`
	Why    string `json:"why,omitempty"` // why it failed
}

// Explain runs Check and reports it as a list of verified conditions, for the
// dashboard: every rule the command passed, in order, then the one it broke.
func (p Policy) Explain(command string) []Verdict {
	var t trail
	_, err := p.check(command, &t)
	out := make([]Verdict, 0, len(t)+1)
	for _, r := range t {
		out = append(out, Verdict{Rule: r, Passed: true})
	}
	var broken *RuleError
	if errors.As(err, &broken) {
		out = append(out, Verdict{Rule: broken.Rule, Why: err.Error()})
	}
	return out
}
