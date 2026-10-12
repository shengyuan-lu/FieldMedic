package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/shengyuan-lu/fieldmedic/host"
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

func TestAssessRisk(t *testing.T) {
	day := longRunning.Seconds()
	m := &host.Snapshot{Procs: []host.Process{
		{PID: 1, Name: "systemd"},
		{PID: 10, PPID: 1, Name: "crond", AgeSeconds: 9 * day},
		{PID: 11, PPID: 10, Name: "backup.sh", AgeSeconds: 600},
		{PID: 12, PPID: 11, Name: "tar", AgeSeconds: 590},
		{PID: 20, PPID: 1, Name: "dnf", User: "root", AgeSeconds: 45},
		{PID: 30, PPID: 1, Name: "node", User: "app", AgeSeconds: 9 * day},
		{PID: 40, PPID: 1, Name: "bash", AgeSeconds: 9 * day},
		{PID: 41, PPID: 40, Name: "python3", User: "deploy", AgeSeconds: 18000},
		{PID: 50, PPID: 40, Name: "rsync", State: "D", AgeSeconds: 300},
	}}
	for cmd, want := range map[string]Risk{
		"kill 41":                          RiskLow, // a user's runaway script
		"kill -9 41":                       RiskLow,
		"kill 30":                          RiskMedium, // a long-running service
		"kill 20":                          RiskHigh,   // a package manager
		"kill 12":                          RiskHigh,   // under cron
		"kill 50":                          RiskHigh,   // waiting on I/O
		"kill 999":                         RiskMedium, // gone
		"renice -n 10 -p 12":               RiskLow,    // can be undone, even under cron
		"docker restart web":               RiskMedium,
		"truncate -s 0 /srv/app/debug.log": RiskLow,
		"truncate -s 0 /var/lib/fieldmedic/faults/runaway.log":    RiskLow, // a log, wherever it lives
		"rm /var/log/nginx/access.log.3":                          RiskLow,
		"rm /srv/shop/crash/core.4242":                            RiskLow,
		"rm /srv/app/data.db":                                     RiskHigh,
		"truncate -s 0 /var/log/journal/abc/system.journal":       RiskHigh,
		"rm /var/lib/docker/overlay2/3f2a/diff/usr/lib/libbig.so": RiskHigh,
		"rm /etc/app.conf":                                        RiskHigh,
		"rm /srv/app/blob.bin":                                    RiskMedium,
		"reboot":                                                  RiskHigh,
	} {
		if got, why := AssessRisk(context.Background(), m, cmd); got != want || why == "" {
			t.Errorf("%q: %s (%s), want %s", cmd, got, why, want)
		}
	}
}
