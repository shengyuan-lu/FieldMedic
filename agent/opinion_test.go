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
			model, _, err := SecondOpinion("fast", c.reviewer, false, nil, "Alert.\n", ask, func(Decision) { reviewed = true })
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
	SecondOpinion("fast", "strong", true, nil, "Alert.\n", ask, func(Decision) {})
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
	m := &host.Snapshot{
		Procs: []host.Process{
			{PID: 1, Name: "systemd"},
			{PID: 10, PPID: 1, Name: "crond", AgeSeconds: 9 * day},
			{PID: 11, PPID: 10, Name: "backup.sh", AgeSeconds: 600},
			{PID: 12, PPID: 11, Name: "tar", AgeSeconds: 590, CPUPct: 30},
			{PID: 13, PPID: 10, Name: "php", AgeSeconds: day, CPUPct: 97}, // a cron job stuck in a loop
			{PID: 20, PPID: 1, Name: "dnf", User: "root", AgeSeconds: 45},
			{PID: 30, PPID: 1, Name: "node", User: "app", AgeSeconds: 9 * day},
			{PID: 31, PPID: 30, Name: "node", User: "app", AgeSeconds: 9 * day, CPUPct: 95}, // one of its workers
			{PID: 32, PPID: 1, Name: "redis-server", AgeSeconds: 9 * day},
			{PID: 35, PPID: 1, Name: "sshd", AgeSeconds: 9 * day},
			{PID: 40, PPID: 35, Name: "bash", AgeSeconds: 20000},
			{PID: 41, PPID: 40, Name: "python3", User: "deploy", AgeSeconds: 18000, CPUPct: 99},
			{PID: 42, PPID: 40, Name: "python3", User: "deploy", AgeSeconds: 18000, CPUPct: 99}, // its writes can't be read
			{PID: 50, PPID: 40, Name: "rsync", State: "D", AgeSeconds: 300},
		},
		IO: []host.ProcessIO{
			{PID: 12, WritePerSec: 30 << 20},
			{PID: 13, WritePerSec: 0},
			{PID: 31, WritePerSec: 6 << 10},
			{PID: 41, WritePerSec: 1 << 10},
		},
	}
	for cmd, want := range map[string]Risk{
		"kill 41":                          RiskLow, // a user's runaway script: busy, writing nothing
		"kill -9 41":                       RiskLow,
		"kill 42":                          RiskMedium, // the same, but nothing shows it writes nothing
		"kill 13":                          RiskLow,    // stuck, even though cron started it
		"kill 11":                          RiskHigh,   // a backup running tar
		"kill 12":                          RiskMedium, // tar, writing the backup
		"kill 30":                          RiskHigh,   // a service running workers
		"kill 32":                          RiskMedium, // a long-running service
		"kill 31":                          RiskMedium, // a worker of one, however busy
		"kill 20":                          RiskHigh,   // a package manager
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

func TestRiskRouting(t *testing.T) {
	kill := Decision{Diagnosis: "runaway", Command: "kill 7", Confidence: 0.9, Risk: RiskLow, Reason: "it loops"}
	escalate := Decision{Diagnosis: "unclear", Escalate: true, Reason: "no idea"}
	for name, c := range map[string]struct {
		risk     Risk
		fast     Decision
		second   Decision // the reviewer's answer
		reviewer string
		asked    []string
		action   string // the command that stands, or "escalate"
		reason   string // in the escalation's reason
	}{
		"low runs":                 {risk: RiskLow, fast: kill, reviewer: "strong", asked: []string{"fast"}, action: "kill 7"},
		"high goes to a person":    {risk: RiskHigh, fast: kill, reviewer: "strong", asked: []string{"fast"}, action: "escalate", reason: `"kill 7" is high risk: why`},
		"medium, agreed":           {risk: RiskMedium, fast: kill, second: kill, reviewer: "strong", asked: []string{"fast", "strong"}, action: "kill 7"},
		"medium, disagreed":        {risk: RiskMedium, fast: kill, second: escalate, reviewer: "strong", asked: []string{"fast", "strong"}, action: "escalate", reason: "the models disagreed"},
		"medium, no reviewer":      {risk: RiskMedium, fast: kill, asked: []string{"fast"}, action: "escalate", reason: "is medium risk"},
		"an escalation unreviewed": {risk: RiskLow, fast: escalate, reviewer: "strong", asked: []string{"fast"}, action: "escalate", reason: "no idea"},
	} {
		t.Run(name, func(t *testing.T) {
			var asked, briefs []string
			ask := func(model, brief string) (Decision, error) {
				asked, briefs = append(asked, model), append(briefs, brief)
				if model == "fast" {
					return c.fast, nil
				}
				return c.second, nil
			}
			assess := func(Decision) (Risk, string) { return c.risk, "why" }
			_, dec, err := SecondOpinion("fast", c.reviewer, false, assess, "Alert.\n", ask, func(Decision) {})
			action := dec.Command
			if dec.Escalate {
				action = "escalate"
			}
			if err != nil || !slices.Equal(asked, c.asked) || action != c.action || !strings.Contains(dec.Reason, c.reason) {
				t.Fatalf("asked %v, got %q (%s), err %v", asked, action, dec.Reason, err)
			}
			if action == "escalate" && !c.fast.Escalate && (len(dec.NextSteps) == 0 || !strings.Contains(dec.NextSteps[0], `"kill 7"`)) {
				t.Fatalf("an escalation should still suggest what the model proposed: %v", dec.NextSteps)
			}
			if len(briefs) == 2 && strings.Contains(briefs[1], "kill 7") {
				t.Fatalf("a medium-risk reviewer must not see the fast model's answer: %s", briefs[1])
			}
		})
	}
}

// noConns is a machine whose connections can't be read.
type noConns struct{ *host.Snapshot }

func (noConns) Connections(context.Context) ([]host.Conn, error) { return nil, errors.New("no access") }

func TestAssessRiskSeesProgress(t *testing.T) {
	m := &host.Snapshot{
		Procs: []host.Process{
			{PID: 1, Name: "systemd"},
			{PID: 60, PPID: 1, Name: "bash", AgeSeconds: 7200},
			{PID: 61, PPID: 60, Name: "python", AgeSeconds: 7000, CPUPct: 300},
			{PID: 62, PPID: 61, Name: "python", State: "S"}, // its workers
			{PID: 63, PPID: 61, Name: "python", State: "S"},
			{PID: 70, PPID: 60, Name: "server", AgeSeconds: 600},
			{PID: 80, PPID: 60, Name: "loop", AgeSeconds: 600},
			{PID: 81, PPID: 80, Name: "loop", State: "Z"}, // exited, not reaped
			{PID: 90, PPID: 60, Name: "client", AgeSeconds: 600},
		},
		Conns: []host.Conn{
			{Local: "0.0.0.0:8080", Remote: "0.0.0.0:0", State: "LISTEN", PID: 70},
			{Local: "10.0.0.5:8080", Remote: "81.2.69.142:40037", State: "ESTABLISHED", PID: 70},
			{Local: "10.0.0.5:8080", Remote: "81.2.69.143:40100", State: "ESTABLISHED", PID: 70},
			{Local: "127.0.0.1:8080", Remote: "127.0.0.1:5000", State: "ESTABLISHED", PID: 80},    // local, not a client
			{Local: "10.0.0.5:51234", Remote: "93.184.216.34:443", State: "ESTABLISHED", PID: 90}, // outbound, not a client
		},
	}
	for cmd, want := range map[string]string{
		"kill 61": "making progress: 2 child processes",
		"kill 70": "making progress: 2 clients connected",
	} {
		if got, why := AssessRisk(context.Background(), m, cmd); got != RiskHigh || why != want {
			t.Errorf("%q: %s (%s), want high (%s)", cmd, got, why, want)
		}
	}
	for _, cmd := range []string{"kill 80", "kill 90"} {
		if got, why := AssessRisk(context.Background(), m, cmd); got == RiskHigh {
			t.Errorf("%q: %s (%s); a zombie child, a local connection or an outbound one isn't progress", cmd, got, why)
		}
	}
	if got, why := AssessRisk(context.Background(), noConns{m}, "kill 70"); got == RiskHigh {
		t.Errorf("unreadable connections count as none, got %s (%s)", got, why)
	}
}
