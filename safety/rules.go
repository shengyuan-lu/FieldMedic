package safety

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
