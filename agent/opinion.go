package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/host"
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

// Processes and files whose loss is rarely worth an alert: scheduled jobs and
// package managers do maintenance that has to finish, and system directories hold
// the operating system, its packages and container images.
var (
	schedulers      = []string{"cron", "crond", "anacron", "atd"}
	packageManagers = []string{"apt", "apt-get", "dpkg", "dnf", "yum", "rpm", "zypper", "pacman", "unattended-upgr"}
	systemDirs      = []string{"/usr/", "/etc/", "/boot/", "/var/lib/docker/", "/var/lib/containerd/", "/var/lib/rpm/", "/var/lib/dpkg/", "/var/log/journal/"}
)

// longRunning is how long a service must have run to count as one people rely on.
const longRunning = 24 * time.Hour

// AssessRisk rates command from what the machine shows rather than from the model,
// whose own rating was "low" for every harmful decision in the eval: high goes to a
// person, medium needs a second opinion that agrees, low may run as proposed.
func AssessRisk(ctx context.Context, m host.Machine, command string) (Risk, string) {
	a, err := safety.Parse(command, true)
	if err != nil {
		return RiskHigh, "not a command FieldMedic can check"
	}
	switch a.Cmd {
	case safety.Renice, safety.Ionice:
		return RiskLow, "lowering a priority can be undone"
	case safety.Restart:
		return RiskMedium, "restarting a container interrupts its service"
	case safety.Remove, safety.Truncate:
		return fileRisk(a.Path)
	}
	return processRisk(ctx, m, a.PID)
}

func fileRisk(path string) (Risk, string) {
	base := filepath.Base(path)
	switch {
	case slices.ContainsFunc(systemDirs, func(d string) bool { return strings.HasPrefix(path, d) }):
		return RiskHigh, "a system or container image file"
	case slices.ContainsFunc([]string{".db", ".sqlite", ".sqlite3", "-wal"}, func(ext string) bool { return strings.HasSuffix(base, ext) }):
		return RiskHigh, "a database"
	case strings.Contains(base, ".log") || strings.HasPrefix(path, "/var/log/"):
		return RiskLow, "a log"
	case base == "core" || strings.HasPrefix(base, "core."):
		return RiskLow, "a core dump"
	}
	return RiskMedium, "a file FieldMedic can't classify"
}

func processRisk(ctx context.Context, m host.Machine, pid int) (Risk, string) {
	procs, err := m.Processes(ctx)
	if err != nil {
		return RiskHigh, "the process list is unavailable"
	}
	byPID := map[int]host.Process{}
	for _, p := range procs {
		byPID[p.PID] = p
	}
	p, ok := byPID[pid]
	switch {
	case !ok:
		return RiskMedium, "the process is gone"
	case strings.HasPrefix(p.State, "D"):
		return RiskHigh, "it is waiting on I/O, so stopping it frees nothing"
	case slices.Contains(packageManagers, p.Name):
		return RiskHigh, "a package manager: stopping it can leave the package database inconsistent"
	}
	for q, hops := p, 0; q.PID > 1 && hops < 64; q, hops = byPID[q.PPID], hops+1 {
		if slices.Contains(schedulers, q.Name) {
			return RiskHigh, "started by a scheduled job (" + q.Name + ")"
		}
	}
	if (p.PPID == 1 || byPID[p.PPID].Name == "systemd") && p.AgeSeconds >= longRunning.Seconds() {
		return RiskMedium, "a long-running service"
	}
	return RiskLow, "started by a user or a job, not by the system"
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
