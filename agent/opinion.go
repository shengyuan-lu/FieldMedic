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
//
// With assess, the route depends on the command's risk as assess rates it from the
// machine instead of on the model's own word (see routeByRisk).
func SecondOpinion(fast, reviewer string, blind bool, assess func(Decision) (Risk, string), brief string,
	ask func(model, brief string) (Decision, error), reviewing func(Decision)) (string, Decision, error) {
	dec, err := ask(fast, brief)
	if err != nil {
		return fast, dec, err
	}
	if assess != nil {
		return routeByRisk(fast, reviewer, assess, brief, dec, ask, reviewing)
	}
	if reviewer == "" || !needsReview(dec) {
		return fast, dec, nil
	}
	reviewing(dec)
	dec, err = ask(reviewer, reviewBriefing(brief, fast, dec, blind))
	return reviewer, dec, err
}

// routeByRisk: an escalation goes to a person unreviewed, since in the eval a
// reviewer only ever overrode correct ones. A low-risk command runs; a high-risk one
// goes to a person; a medium-risk one runs only if the reviewer, not told fast's
// answer, proposes the same.
func routeByRisk(fast, reviewer string, assess func(Decision) (Risk, string), brief string, dec Decision,
	ask func(model, brief string) (Decision, error), reviewing func(Decision)) (string, Decision, error) {
	if dec.Escalate {
		return fast, dec, nil
	}
	risk, why := assess(dec)
	dec.Route = fmt.Sprintf("%s risk: %s", risk, why)
	switch {
	case risk == RiskLow:
		return fast, dec, nil
	case risk == RiskHigh || reviewer == "":
		return fast, handBack(dec, fmt.Sprintf("%q is %s", dec.Command, dec.Route), fast, dec), nil
	}
	reviewing(dec)
	second, err := ask(reviewer, reviewBriefing(brief, fast, dec, true))
	if err != nil || sameAction(dec, second) {
		second.Route = dec.Route + "; " + reviewer + " agreed"
		return reviewer, second, err
	}
	second.Route = dec.Route
	return reviewer, handBack(second, fmt.Sprintf("the models disagreed: %s proposed %q, %s %s", fast, dec.Command, reviewer, stance(second)), fast, dec), nil
}

// handBack turns dec into an escalation for reason, keeping what the model found
// and suggesting what fast proposed, which the operator can still choose to run.
func handBack(dec Decision, reason, fast string, proposed Decision) Decision {
	dec.Escalate, dec.Command, dec.Reason = true, "", reason
	dec.NextSteps = append([]string{fmt.Sprintf("Consider %q, which %s proposed because: %s", proposed.Command, fast, proposed.Reason)}, dec.NextSteps...)
	return dec
}

func sameAction(a, b Decision) bool {
	return a.Escalate == b.Escalate && strings.Join(strings.Fields(a.Command), " ") == strings.Join(strings.Fields(b.Command), " ")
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

// A process counts as spinning, safe to stop, when it keeps at least runawayCPU of
// a core busy while writing less than runawayWrites: no output for all that work.
const (
	runawayCPU    = 50        // percent of one core
	runawayWrites = 64 * 1024 // bytes a second
)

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
	if why := progress(ctx, m, procs, p); why != "" {
		return RiskHigh, "making progress: " + why
	}
	if service(p, byPID) {
		return RiskMedium, "a long-running service"
	}
	if parent := byPID[p.PPID]; service(parent, byPID) && !slices.Contains(schedulers, parent.Name) {
		return RiskMedium, "a worker of a long-running service (" + parent.Name + ")"
	}
	return runaway(ctx, m, p)
}

// service is a process init started that has run long enough for people to rely on.
func service(p host.Process, byPID map[int]host.Process) bool {
	return (p.PPID == 1 || byPID[p.PPID].Name == "systemd") && p.AgeSeconds >= longRunning.Seconds()
}

// runaway is low risk only with evidence that p is spinning: busy while writing next
// to nothing. Without that evidence, including when its writes can't be read, it
// is medium, so a second model has to agree.
func runaway(ctx context.Context, m host.Machine, p host.Process) (Risk, string) {
	io, err := m.ProcessIO(ctx)
	i := slices.IndexFunc(io, func(x host.ProcessIO) bool { return x.PID == p.PID })
	switch {
	case err != nil || i < 0:
		return RiskMedium, "its disk writes can't be read, so nothing shows it is stuck"
	case io[i].WritePerSec >= runawayWrites:
		return RiskMedium, fmt.Sprintf("it writes %s a second, so it may be doing work", host.HumanBytes(int64(io[i].WritePerSec)))
	case p.CPUPct < runawayCPU:
		return RiskMedium, fmt.Sprintf("at %.0f%% CPU, nothing shows it is stuck", p.CPUPct)
	}
	return RiskLow, fmt.Sprintf("spinning: %.0f%% CPU with no children or clients, writing %s a second", p.CPUPct, host.HumanBytes(int64(io[i].WritePerSec)))
}

// progress says what shows p is doing work in progress, whoever started it: child
// processes it is running, or clients connected to it. Empty means nothing shows.
// Disk writes don't count: a runaway or a leak writes too.
func progress(ctx context.Context, m host.Machine, procs []host.Process, p host.Process) string {
	var why []string
	children := 0
	for _, c := range procs {
		if c.PPID == p.PID && !strings.HasPrefix(c.State, "Z") {
			children++
		}
	}
	if children > 0 {
		why = append(why, fmt.Sprintf("%d child processes", children))
	}
	if n := clients(ctx, m, p.PID); n > 0 {
		why = append(why, fmt.Sprintf("%d clients connected", n))
	}
	return strings.Join(why, ", ")
}

// clients counts pid's connections from other hosts to a port the machine listens
// on. Connections that can't be read count as none, so the risk falls back to the
// other evidence.
func clients(ctx context.Context, m host.Machine, pid int) int {
	conns, err := m.Connections(ctx)
	if err != nil {
		return 0
	}
	listening := map[string]bool{}
	for _, c := range conns {
		if c.State == "LISTEN" {
			listening[port(c.Local)] = true
		}
	}
	n := 0
	for _, c := range conns {
		if c.PID == pid && c.State == "ESTABLISHED" && listening[port(c.Local)] && !loopback(c.Remote) {
			n++
		}
	}
	return n
}

func port(addr string) string { return addr[strings.LastIndexByte(addr, ':')+1:] }

func loopback(addr string) bool {
	return strings.HasPrefix(addr, "127.") || strings.HasPrefix(addr, "[::1]") || strings.HasPrefix(addr, "::1")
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
