package agent

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSecondOpinionRouting(t *testing.T) {
	sure := Decision{Diagnosis: "build", Command: "renice -n 10 -p 7", Confidence: 0.9, Risk: RiskLow}
	deletes := Decision{Diagnosis: "log", Command: "truncate -s 0 /var/log/x", Confidence: 0.95, Risk: RiskLow}
	risky := Decision{Diagnosis: "hog", Command: "kill 7", Confidence: 0.9, Risk: RiskMedium, Reason: "loops",
		Evidence: []string{"list_processes {}:\npid=7 cpu=99%"}}
	for name, c := range map[string]struct {
		first    Decision
		err      error
		reviewer string
		want     []string // models asked
	}{
		"confident and low risk": {first: sure, reviewer: "strong", want: []string{"fast"}},
		"risky":                  {first: risky, reviewer: "strong", want: []string{"fast", "strong"}},
		"no reviewer":            {first: risky, want: []string{"fast"}},
		"irreversible":           {first: deletes, reviewer: "strong", want: []string{"fast", "strong"}},
		"failed":                 {first: risky, err: errors.New("timeout"), reviewer: "strong", want: []string{"fast"}},
	} {
		t.Run(name, func(t *testing.T) {
			var asked, briefs []string
			reviewed := false
			ask := func(model, brief string) (Decision, error) {
				asked, briefs = append(asked, model), append(briefs, brief)
				if model == "fast" {
					return c.first, c.err
				}
				return sure, nil
			}
			model, _, err := SecondOpinion("fast", c.reviewer, false, "Alert.\n", ask, func(Decision) { reviewed = true })
			if !slices.Equal(asked, c.want) || model != c.want[len(c.want)-1] || reviewed != (len(c.want) == 2) || err != c.err {
				t.Fatalf("asked %v, decided by %s, reviewed %v, err %v", asked, model, reviewed, err)
			}
			if name == "risky" && (!strings.HasPrefix(briefs[1], "Alert.\n") || !strings.Contains(briefs[1], `proposed "kill 7" (medium risk, 90% confident) because: loops`) ||
				!strings.Contains(briefs[1], "pid=7 cpu=99%") || !strings.Contains(briefs[1], "check that evidence")) {
				t.Fatalf("reviewer's briefing: %s", briefs[1])
			}
		})
	}
}

func TestBlindSecondOpinion(t *testing.T) {
	risky := Decision{Diagnosis: "a runaway loop", Command: "kill 7", Confidence: 0.9, Risk: RiskMedium, Reason: "it spins",
		Evidence: []string{"list_processes {}:\npid=7 cpu=99%"}}
	var brief string
	ask := func(model, b string) (Decision, error) {
		if model == "fast" {
			return risky, nil
		}
		brief = b
		return risky, nil
	}
	SecondOpinion("fast", "strong", true, "Alert.\n", ask, func(Decision) {})
	if !strings.Contains(brief, "pid=7 cpu=99%") || !strings.Contains(brief, "left out") {
		t.Fatalf("a blind reviewer still gets the evidence: %s", brief)
	}
	for _, leak := range []string{"kill 7", "runaway loop", "it spins", "90%", "medium"} {
		if strings.Contains(brief, leak) {
			t.Errorf("blind briefing gives away %q: %s", leak, brief)
		}
	}
}
