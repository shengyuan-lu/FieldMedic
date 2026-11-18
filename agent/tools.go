package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shengyuan-lu/fieldmedic/host"
	"github.com/shengyuan-lu/fieldmedic/safety"
)

// Tool is a read-only probe the model can call while investigating.
type Tool struct {
	Name        string
	Description string
	Params      json.RawMessage // JSON Schema
	Run         func(ctx context.Context, args json.RawMessage) (string, error)
}

const pressureTool = "pressure"

// Tools returns the investigation tools over m. self is FieldMedic's PID (0 if none),
// shown so the model doesn't try to stop it.
func Tools(m host.Machine, self int) []Tool {
	tools := []Tool{
		{
			Name:        "list_processes",
			Description: "Busiest processes with owner, state, CPU, memory, age, and whether FieldMedic may stop them.",
			Params:      schema(`"sort_by": {"type": "string", "enum": ["cpu", "memory"]}, "limit": {"type": "integer"}`, "sort_by"),
			Run: withArgs(func(ctx context.Context, a struct {
				SortBy string `json:"sort_by"`
				Limit  int    `json:"limit"`
			}) (string, error) {
				ps, err := m.Processes(ctx)
				if err != nil {
					return "", err
				}
				key := func(p host.Process) float64 { return p.CPUPct }
				if a.SortBy == "memory" {
					key = func(p host.Process) float64 { return float64(p.RSSBytes) }
				}
				byPID := processesByPID(ps)
				slices.SortFunc(ps, func(x, y host.Process) int { return cmp.Compare(key(y), key(x)) })
				return processTable(ps[:min(clamp(a.Limit, 8, 30), len(ps))], byPID, self), nil
			}),
		},
		{
			Name:        "process_details",
			Description: "One process with its parent chain up to init and its children. Shows who started it and what depends on it.",
			Params:      schema(`"pid": {"type": "integer"}`, "pid"),
			Run: withArgs(func(ctx context.Context, a struct {
				PID int `json:"pid"`
			}) (string, error) {
				ps, err := m.Processes(ctx)
				if err != nil {
					return "", err
				}
				byPID := processesByPID(ps)
				p, ok := byPID[a.PID]
				if !ok {
					return "", fmt.Errorf("no process %d", a.PID)
				}
				var b strings.Builder
				b.WriteString("Process:\n" + processTable([]host.Process{p}, byPID, self))
				var chain []host.Process
				for q, ok := byPID[p.PPID]; ok && len(chain) < 10; q, ok = byPID[q.PPID] {
					chain = append(chain, q)
				}
				b.WriteString("Parents, nearest first:\n" + processTable(chain, byPID, self))
				var kids []host.Process
				for _, q := range ps {
					if q.PPID == p.PID {
						kids = append(kids, q)
					}
				}
				b.WriteString(fmt.Sprintf("Children (%d):\n", len(kids)) + processTable(kids[:min(20, len(kids))], byPID, self))
				return b.String(), nil
			}),
		},
		{
			Name:        "filesystems",
			Description: "Every disk-backed filesystem: space and inodes used.",
			Params:      noParams,
			Run: withArgs(func(context.Context, struct{}) (string, error) {
				list, err := m.Filesystems()
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, f := range list {
					d := f.Disk()
					fmt.Fprintf(&b, "%s type=%s used=%.1f%% free=%s inodes_used=%.1f%% device=%s\n",
						f.Path, f.Type, d.UsedPct(), compactBytes(int64(f.AvailBytes)), d.InodesUsedPct(), f.Device)
				}
				return b.String(), nil
			}),
		},
		{
			Name:        "memory",
			Description: "RAM and swap use, and out-of-memory kills since boot.",
			Params:      noParams,
			Run: withArgs(func(context.Context, struct{}) (string, error) {
				mem, err := m.Memory()
				if err != nil {
					return "", err
				}
				ooms, err := m.OOMKills()
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("RAM %s total, %s available (%.1f%% used)\nSwap %s total, %.1f%% used\nOOM kills since boot: %d\n",
					host.HumanBytes(int64(mem.TotalBytes)), host.HumanBytes(int64(mem.AvailableBytes)), mem.UsedPct(),
					host.HumanBytes(int64(mem.SwapTotalBytes)), mem.SwapUsedPct(), ooms), nil
			}),
		},
		{
			Name: "load",
			Description: "Load averages over 1, 5 and 15 minutes against the number of cores, and over the last second " +
				"how the CPUs spent their time and how many tasks were running or blocked. " +
				"High load with idle CPUs and nothing blocked is short tasks piling up, not a busy machine.",
			Params: noParams,
			Run: withArgs(func(ctx context.Context, _ struct{}) (string, error) {
				l, err := m.Load(ctx)
				if err != nil {
					return "", err
				}
				out := fmt.Sprintf("load %.2f %.2f %.2f (1/5/15 min) on %d CPU(s); %.0f%% of capacity over 1 min\n",
					l.Load1, l.Load5, l.Load15, l.CPUs, l.PerCPUPct())
				if c := l.CPU; c != nil {
					out += fmt.Sprintf("last second: user %.0f%% system %.0f%% iowait %.0f%% steal %.0f%% idle %.0f%%; %d running, %d blocked\n",
						c.User, c.System, c.IOWait, c.Steal, c.Idle, l.Queue.Running, l.Queue.Blocked)
				}
				return out, nil
			}),
		},
		{
			Name:        "largest_files",
			Description: "Biggest files under a directory, staying on its filesystem. Use it to find what is filling a disk.",
			Params:      schema(`"dir": {"type": "string"}, "limit": {"type": "integer"}`, "dir"),
			Run: withArgs(func(_ context.Context, a struct {
				Dir   string `json:"dir"`
				Limit int    `json:"limit"`
			}) (string, error) {
				files, partial, err := m.LargestFiles(a.Dir, clamp(a.Limit, 10, 30))
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, f := range files {
					fmt.Fprintf(&b, "%10s  modified %s ago  %q\n", host.HumanBytes(f.Size), humanAge(time.Since(f.Modified).Seconds()), f.Path)
				}
				if len(files) == 0 {
					b.WriteString("(no files)\n")
				}
				if partial {
					b.WriteString("(stopped early: too many files; narrow the directory)\n")
				}
				return b.String(), nil
			}),
		},
		{
			Name:        "directory_sizes",
			Description: "Space and number of entries under each subdirectory of a directory, staying on its filesystem. Use it to find where space or inodes went when no single file stands out.",
			Params:      schema(`"dir": {"type": "string"}, "limit": {"type": "integer"}`, "dir"),
			Run: withArgs(func(_ context.Context, a struct {
				Dir   string `json:"dir"`
				Limit int    `json:"limit"`
			}) (string, error) {
				dirs, partial, err := m.DirectorySizes(a.Dir, clamp(a.Limit, 10, 30))
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, d := range dirs {
					fmt.Fprintf(&b, "%10s  %d entries  %q\n", host.HumanBytes(d.Bytes), d.Entries, d.Path)
				}
				if len(dirs) == 0 {
					b.WriteString("(empty)\n")
				}
				if partial {
					b.WriteString("(stopped early: too many files; totals are partial, narrow the directory)\n")
				}
				return b.String(), nil
			}),
		},
		{
			Name:        "tail_file",
			Description: "Last lines of a text file, such as a log under /var/log.",
			Params:      schema(`"path": {"type": "string"}, "lines": {"type": "integer"}`, "path"),
			Run: withArgs(func(_ context.Context, a struct {
				Path  string `json:"path"`
				Lines int    `json:"lines"`
			}) (string, error) {
				lines, err := m.Tail(a.Path, clamp(a.Lines, 30, 200))
				if err != nil {
					return "", err
				}
				return logLines(lines), nil
			}),
		},
		{
			Name: pressureTool,
			Description: "How much running tasks waited for CPU, memory and disk I/O over the last 10, 60 and 300 seconds. " +
				"Busy is fine while waits stay low; high waits mean the machine is suffering.",
			Params: noParams,
			Run: withArgs(func(context.Context, struct{}) (string, error) {
				list, err := m.Pressure()
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, p := range list {
					fmt.Fprintf(&b, "%s some waited %.1f%% %.1f%% %.1f%%, all waited %.1f%% %.1f%% %.1f%% (10s 60s 300s)\n",
						p.Resource, p.Some[0], p.Some[1], p.Some[2], p.Full[0], p.Full[1], p.Full[2])
				}
				return b.String(), nil
			}),
		},
		{
			Name: "process_trend",
			Description: "Watches one process for about 10 seconds: CPU and memory every 2 seconds. " +
				"Memory that keeps climbing is a leak; work that levels off or slows is likely to finish.",
			Params: schema(`"pid": {"type": "integer"}`, "pid"),
			Run: withArgs(func(ctx context.Context, a struct {
				PID int `json:"pid"`
			}) (string, error) {
				pts, err := m.ProcessTrend(ctx, a.PID, trendSamples, trendEvery)
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, p := range pts {
					fmt.Fprintf(&b, "t=%.0fs cpu=%.1f%% rss=%s\n", p.Seconds, p.CPUPct, compactBytes(int64(p.RSSBytes)))
				}
				if len(pts) < trendSamples {
					b.WriteString("(the process exited while being watched)\n")
				} else if first, last := pts[0], pts[len(pts)-1]; last.Seconds > 0 {
					grew := int64(last.RSSBytes) - int64(first.RSSBytes)
					fmt.Fprintf(&b, "memory changed by %s in %.0fs\n", signedBytes(grew), last.Seconds)
				}
				return b.String(), nil
			}),
		},
		{
			Name: "kernel_log",
			Description: "The kernel's newest messages: out-of-memory kills and their victims, disk and filesystem errors, crashes. " +
				"Optionally only lines containing match.",
			Params: schema(`"match": {"type": "string"}, "lines": {"type": "integer"}`),
			Run: withArgs(func(_ context.Context, a struct {
				Match string `json:"match"`
				Lines int    `json:"lines"`
			}) (string, error) {
				all, err := m.KernelLog()
				if err != nil {
					return "", err
				}
				var lines []string
				for _, l := range all {
					if a.Match == "" || strings.Contains(strings.ToLower(l.Text), strings.ToLower(a.Match)) {
						lines = append(lines, l.Time.UTC().Format(time.TimeOnly)+" "+trim(l.Text, maxLine))
					}
				}
				if len(lines) == 0 {
					return "(no matching kernel messages)\n", nil
				}
				return newestLines(lines[max(0, len(lines)-clamp(a.Lines, 30, 100)):]), nil
			}),
		},
		{
			Name: "network_connections",
			Description: "The host's TCP sockets: what listens on which port and which process owns it, connections by state, " +
				"and the remote addresses with the most connections, which shows a flood or a brute-force attempt.",
			Params: noParams,
			Run: withArgs(func(ctx context.Context, _ struct{}) (string, error) {
				conns, err := m.Connections(ctx)
				if err != nil {
					return "", err
				}
				return connectionSummary(conns), nil
			}),
		},
		{
			Name: "disk_activity",
			Description: "Each disk over one second: how busy it was, reads and writes a second, throughput, and how long a request took. " +
				"Near 100% busy with long waits means the disk is the bottleneck.",
			Params: noParams,
			Run: withArgs(func(ctx context.Context, _ struct{}) (string, error) {
				list, err := m.DiskActivity(ctx)
				if err != nil {
					return "", err
				}
				slices.SortFunc(list, func(x, y host.DiskActivity) int { return cmp.Compare(x.Device, y.Device) })
				var b strings.Builder
				for _, d := range list {
					fmt.Fprintf(&b, "%s busy=%.0f%% reads=%.0f/s writes=%.0f/s read=%s/s write=%s/s wait=%.1fms\n", d.Device, d.UtilPct,
						d.ReadsPerSec, d.WritesPerSec, compactBytes(int64(d.ReadBytesPerSec)), compactBytes(int64(d.WriteBytesPerSec)), d.AwaitMs)
				}
				return cmp.Or(b.String(), "(no disks)\n"), nil
			}),
		},
		{
			Name: "scheduled_jobs",
			Description: "Cron jobs and enabled systemd timers, with when each timer last ran. " +
				"Shows whether heavy work is a scheduled job that will finish on its own.",
			Params: noParams,
			Run: withArgs(func(context.Context, struct{}) (string, error) {
				jobs, err := m.ScheduledJobs()
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, j := range jobs {
					last := ""
					if !j.LastRun.IsZero() {
						last = " last ran " + humanAge(time.Since(j.LastRun).Seconds()) + " ago"
					}
					fmt.Fprintf(&b, "%s: %q runs %q%s\n", j.Source, j.Schedule, trim(j.Command, 150), last)
				}
				return cmp.Or(b.String(), "(no scheduled jobs)\n"), nil
			}),
		},
		{
			Name: "open_files",
			Description: "Files that processes hold open. With a path: which processes have that file open, so you know who writes it. " +
				"Without: deleted files still held open, biggest first; their space is not freed, and no file listing shows them, until the process closes them or stops.",
			Params: schema(`"path": {"type": "string"}, "limit": {"type": "integer"}`),
			Run: withArgs(func(ctx context.Context, a struct {
				Path  string `json:"path"`
				Limit int    `json:"limit"`
			}) (string, error) {
				all, err := m.OpenFiles(ctx)
				if err != nil {
					return "", err
				}
				var files []host.OpenFile
				for _, f := range all {
					if a.Path == "" && f.Deleted || a.Path != "" && f.Path == path.Clean(a.Path) {
						files = append(files, f)
					}
				}
				if len(files) == 0 {
					if a.Path == "" {
						return "(no deleted files held open)\n", nil
					}
					return "(no process has " + a.Path + " open)\n", nil
				}
				slices.SortFunc(files, func(x, y host.OpenFile) int { return cmp.Compare(y.Size, x.Size) })
				var b strings.Builder
				for _, f := range files[:min(clamp(a.Limit, 20, 50), len(files))] {
					deleted := ""
					if f.Deleted {
						deleted = " deleted"
					}
					fmt.Fprintf(&b, "pid=%d name=%s size=%s%s path=%q\n", f.PID, f.Name, compactBytes(f.Size), deleted, f.Path)
				}
				return b.String(), nil
			}),
		},
		{
			Name: "process_io",
			Description: "Disk reads and writes per process over one second, busiest first, with totals since each started. " +
				"Use it to find what is filling a disk right now or keeping it busy.",
			Params: schema(`"limit": {"type": "integer"}`),
			Run: withArgs(func(ctx context.Context, a struct {
				Limit int `json:"limit"`
			}) (string, error) {
				list, err := m.ProcessIO(ctx)
				if err != nil {
					return "", err
				}
				slices.SortFunc(list, func(x, y host.ProcessIO) int {
					return cmp.Or(cmp.Compare(y.WritePerSec+y.ReadPerSec, x.WritePerSec+x.ReadPerSec), cmp.Compare(y.WriteBytes, x.WriteBytes))
				})
				var b strings.Builder
				for _, p := range list[:min(clamp(a.Limit, 10, 30), len(list))] {
					fmt.Fprintf(&b, "pid=%d name=%s write=%s/s read=%s/s written=%s read_total=%s\n", p.PID, p.Name,
						compactBytes(int64(p.WritePerSec)), compactBytes(int64(p.ReadPerSec)), compactBytes(int64(p.WriteBytes)), compactBytes(int64(p.ReadBytes)))
				}
				return b.String(), nil
			}),
		},
	}
	// A kernel without pressure stall information answers every call with an
	// error, so the model shouldn't be offered the tool.
	if p, err := m.Pressure(); err != nil || len(p) == 0 {
		tools = slices.DeleteFunc(tools, func(t Tool) bool { return t.Name == pressureTool })
	}
	return tools
}

// maxLine is how much of one log line the model sees.
const maxLine = 300

// logLines is a log's last lines for the model: each cut to maxLine, the newest kept.
func logLines(lines []string) string {
	for i, s := range lines {
		lines[i] = trim(s, maxLine)
	}
	return newestLines(lines)
}

// newestLines joins log lines, leaving out the oldest when they won't all fit in
// what the model sees: the end of a log matters most, and trimming the whole
// result would cut exactly that.
func newestLines(lines []string) string {
	const budget = maxOutput - 40 // room for the note
	first, size := len(lines), 0
	for first > 0 && size+len(lines[first-1])+1 <= budget {
		first--
		size += len(lines[first]) + 1
	}
	out := strings.Join(lines[first:], "\n") + "\n"
	if first > 0 {
		out = fmt.Sprintf("(%d older lines left out)\n", first) + out
	}
	return out
}

// process_trend watches this many samples, this far apart: about 10 seconds,
// within the tool timeout.
const (
	trendSamples = 6
	trendEvery   = 2 * time.Second
)

func signedBytes(n int64) string {
	if n < 0 {
		return "-" + compactBytes(-n)
	}
	return "+" + compactBytes(n)
}

// connectionSummary groups sockets the way an on-call engineer reads them:
// listeners, then counts by state, then the busiest remote addresses.
func connectionSummary(conns []host.Conn) string {
	var b strings.Builder
	b.WriteString("Listening:\n")
	states := map[string]int{}
	remotes := map[string]int{}
	for _, c := range conns {
		if c.State == "LISTEN" {
			fmt.Fprintf(&b, "  %s pid=%d name=%s\n", c.Local, c.PID, cmp.Or(c.Name, "?"))
			continue
		}
		states[c.State]++
		if ip, _, err := net.SplitHostPort(c.Remote); err == nil {
			remotes[ip]++
		}
	}
	b.WriteString("Connections by state:")
	for _, s := range slices.Sorted(maps.Keys(states)) {
		fmt.Fprintf(&b, " %s=%d", s, states[s])
	}
	b.WriteString("\nBusiest remote addresses:\n")
	ips := slices.SortedFunc(maps.Keys(remotes), func(x, y string) int { return cmp.Or(cmp.Compare(remotes[y], remotes[x]), cmp.Compare(x, y)) })
	for _, ip := range ips[:min(10, len(ips))] {
		fmt.Fprintf(&b, "  %s %d\n", ip, remotes[ip])
	}
	return b.String()
}

// compactBytes is humanBytes without the space, for key=value output.
func compactBytes(n int64) string { return strings.ReplaceAll(host.HumanBytes(n), " ", "") }

func processesByPID(ps []host.Process) map[int]host.Process {
	byPID := make(map[int]host.Process, len(ps))
	for _, p := range ps {
		byPID[p.PID] = p
	}
	return byPID
}

func inLogin(p host.Process, byPID map[int]host.Process) bool {
	for range len(byPID) { // a snapshot's parents could form a loop
		parent, ok := byPID[p.PPID]
		if !ok {
			return false
		}
		if safety.Login(parent.Name) {
			return true
		}
		p = parent
	}
	return false
}

// processTable lists ps, one per line. byPID names each row's parent, so it can
// say what started it: a cron job or package manager reads differently from a
// stray script.
func processTable(ps []host.Process, byPID map[int]host.Process, self int) string {
	if len(ps) == 0 {
		return "(none)\n"
	}
	var b strings.Builder
	for _, p := range ps {
		stop := "may-stop"
		switch {
		case p.PID == self:
			stop = "fieldmedic-itself"
		case p.PID == 1 || safety.Protected(p.Name):
			stop = "protected"
		case inLogin(p, byPID):
			stop = "in-login"
		}
		user := cmp.Or(p.User, fmt.Sprintf("uid%d", p.UID))
		// key=value without padding: every token the model reads costs on each later call.
		parent := cmp.Or(byPID[p.PPID].Name, "?")
		fmt.Fprintf(&b, "pid=%d ppid=%d parent=%s user=%s state=%s cpu=%.1f%% rss=%s age=%s threads=%d %s cmd=%q\n",
			p.PID, p.PPID, parent, user, p.State, p.CPUPct, compactBytes(int64(p.RSSBytes)),
			humanAge(p.AgeSeconds), p.Threads, stop, trim(p.Command, 100))
	}
	return b.String()
}

// noParams is the schema of a tool that takes no arguments. The model sometimes
// sends junk such as {"{}":"{}"} anyway; the tool ignores it.
var noParams = schema("")

func schema(props string, required ...string) json.RawMessage {
	req, _ := json.Marshal(append([]string{}, required...))
	return json.RawMessage(fmt.Sprintf(`{"type": "object", "properties": {%s}, "required": %s}`, props, req))
}

func withArgs[A any](f func(context.Context, A) (string, error)) func(context.Context, json.RawMessage) (string, error) {
	return func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a A
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &a); err != nil {
				return "", fmt.Errorf("invalid arguments: %w", err)
			}
		}
		return f(ctx, a)
	}
}

func clamp(n, def, hi int) int {
	if n <= 0 {
		return def
	}
	return min(n, hi)
}

// trim cuts s to at most n bytes, never inside a character.
func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func humanAge(secs float64) string {
	d := time.Duration(secs) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// ContainerReader reads container state; host.Docker is one.
type ContainerReader interface {
	Details(ctx context.Context) ([]host.Container, error)
	Logs(ctx context.Context, name string, n int) ([]string, error)
	Stats(ctx context.Context) ([]host.ContainerStats, error)
}

func ContainerTools(c ContainerReader) []Tool {
	return []Tool{
		{
			Name:        "list_containers",
			Description: "Every container with its image, state, health, exit code, restart count and uptime.",
			Params:      noParams,
			Run: withArgs(func(ctx context.Context, _ struct{}) (string, error) {
				list, err := c.Details(ctx)
				if err != nil {
					return "", err
				}
				var b strings.Builder
				for _, ct := range list {
					fmt.Fprintf(&b, "%s state=%s health=%s exit=%d restarts=%d up=%s problem=%q image=%s\n",
						ct.Name, ct.State, cmp.Or(ct.Health, "none"), ct.ExitCode, ct.Restarts,
						humanAge(time.Since(ct.Started).Seconds()), cmp.Or(ct.Problem(), "none"), ct.Image)
				}
				if len(list) == 0 {
					b.WriteString("(no containers)\n")
				}
				return b.String(), nil
			}),
		},
		{
			Name:        "container_stats",
			Description: "CPU and memory each running container uses now, busiest first.",
			Params:      noParams,
			Run: withArgs(func(ctx context.Context, _ struct{}) (string, error) {
				list, err := c.Stats(ctx)
				if err != nil {
					return "", err
				}
				slices.SortFunc(list, func(x, y host.ContainerStats) int { return cmp.Compare(y.CPUPct, x.CPUPct) })
				var b strings.Builder
				for _, s := range list {
					fmt.Fprintf(&b, "%s cpu=%.1f%% mem=%s of %s\n", s.Name, s.CPUPct, compactBytes(int64(s.MemBytes)), compactBytes(int64(s.MemLimit)))
				}
				return cmp.Or(b.String(), "(no running containers)\n"), nil
			}),
		},
		{
			Name:        "container_logs",
			Description: "Last lines a container wrote to stdout and stderr.",
			Params:      schema(`"name": {"type": "string"}, "lines": {"type": "integer"}`, "name"),
			Run: withArgs(func(ctx context.Context, a struct {
				Name  string `json:"name"`
				Lines int    `json:"lines"`
			}) (string, error) {
				lines, err := c.Logs(ctx, a.Name, clamp(a.Lines, 50, 200))
				if err != nil {
					return "", err
				}
				return logLines(lines), nil
			}),
		},
	}
}
