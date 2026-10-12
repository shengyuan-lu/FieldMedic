package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/shengyuan-lu/fieldmedic/safety"
)

// MinConfidence is how sure the fast model must be to act without a second opinion.
const MinConfidence = 0.8

// SecondOpinion asks fast, then, unless it proposes a confident, low-risk repair
// that can be undone, asks reviewer (if any), briefed with what fast found; blind
// leaves out fast's conclusion, so the reviewer can't simply agree with it.
// reviewing is told fast's decision first. It returns the model whose decision stands.
func SecondOpinion(fast, reviewer string, blind bool, brief string, ask func(model, brief string) (Decision, error), reviewing func(Decision)) (string, Decision, error) {
	dec, err := ask(fast, brief)
	if err != nil || reviewer == "" || !needsReview(dec) {
		return fast, dec, err
	}
	reviewing(dec)
	dec, err = ask(reviewer, reviewBriefing(brief, fast, dec, blind))
	return reviewer, dec, err
}

// needsReview doesn't take the fast model's word on risk for what can't be undone:
// in testing it rated killing a busy build low risk.
func needsReview(dec Decision) bool {
	return dec.Escalate || dec.Risk != RiskLow || dec.Confidence < MinConfidence || irreversible(dec.Command)
}

// irreversible is stopping a process, which ends its work, or deleting or emptying a file.
func irreversible(command string) bool {
	a, err := safety.Parse(command, true)
	return err == nil && slices.Contains([]safety.Command{safety.Kill, safety.ForceKill, safety.Remove, safety.Truncate}, a.Cmd)
}

// stance is a decision in a few words, such as "proposed \"kill 7\" (high risk, 90% confident)".
func stance(dec Decision) string {
	if dec.Escalate {
		return fmt.Sprintf("would escalate (%.0f%% confident)", 100*dec.Confidence)
	}
	return fmt.Sprintf("proposed %q (%s risk, %.0f%% confident)", dec.Command, dec.Risk, 100*dec.Confidence)
}

func reviewBriefing(brief, fast string, dec Decision, blind bool) string {
	var b strings.Builder
	if blind {
		fmt.Fprintf(&b, "%sA faster model (%s) investigated first; its conclusion is left out so you judge for yourself.\n", brief, fast)
	} else {
		fmt.Fprintf(&b, "%sA faster model (%s) investigated first. It concluded %q and %s because: %s\n", brief, fast, dec.Diagnosis, stance(dec), dec.Reason)
	}
	if len(dec.Evidence) == 0 {
		b.WriteString("Give a second opinion: investigate for yourself, then propose the repair you judge best or escalate.\n")
		return b.String()
	}
	b.WriteString("What its tools returned:\n" + strings.Join(dec.Evidence, "\n") + "\n")
	b.WriteString("Give a second opinion: check that evidence, look further only where it falls short, then propose the repair you judge best or escalate.\n")
	return b.String()
}
