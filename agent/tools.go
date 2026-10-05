package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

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

// Tools returns the investigation tools over m. self is FieldMedic's PID (0 if none),
// shown so the model doesn't try to stop it.
func Tools(m host.Machine, self int) []Tool {
	return []Tool{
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
				names := processNames(ps)
				slices.SortFunc(ps, func(x, y host.Process) int { return cmp.Compare(key(y), key(x)) })
				return processTable(ps[:min(clamp(a.Limit, 8, 30), len(ps))], names, self), nil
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
				names := processNames(ps)
				byPID := map[int]host.Process{}
				for _, p := range ps {
					byPID[p.PID] = p
				}
				p, ok := byPID[a.PID]
				if !ok {
					return "", fmt.Errorf("no process %d", a.PID)
				}
				var b strings.Builder
				b.WriteString("Process:\n" + processTable([]host.Process{p}, names, self))
				var chain []host.Process
				for q, ok := byPID[p.PPID]; ok && len(chain) < 10; q, ok = byPID[q.PPID] {
					chain = append(chain, q)
				}
				b.WriteString("Parents, nearest first:\n" + processTable(chain, names, self))
				var kids []host.Process
				for _, q := range ps {
					if q.PPID == p.PID {
						kids = append(kids, q)
					}
				}
				b.WriteString(fmt.Sprintf("Children (%d):\n", len(kids)) + processTable(kids[:min(20, len(kids))], names, self))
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
					fmt.Fprintf(&b, "%-20s %-6s %5.1f%% used, %s free, inodes %.1f%% used (%s)\n",
						f.Path, f.Type, d.UsedPct(), humanBytes(int64(f.AvailBytes)), d.InodesUsedPct(), f.Device)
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
					humanBytes(int64(mem.TotalBytes)), humanBytes(int64(mem.AvailableBytes)), mem.UsedPct(),
					humanBytes(int64(mem.SwapTotalBytes)), mem.SwapUsedPct(), ooms), nil
			}),
		},
		{
			Name:        "load",
			Description: "Load averages over 1, 5 and 15 minutes, against the number of cores.",
			Params:      noParams,
			Run: withArgs(func(context.Context, struct{}) (string, error) {
				l, err := m.Load()
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("load %.2f %.2f %.2f (1/5/15 min) on %d CPU(s); %.0f%% of capacity over 1 min\n",
					l.Load1, l.Load5, l.Load15, l.CPUs, l.PerCPUPct()), nil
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
					fmt.Fprintf(&b, "%10s  modified %s ago  %q\n", humanBytes(f.Size), humanAge(time.Since(f.Modified).Seconds()), f.Path)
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
					fmt.Fprintf(&b, "%10s  %d entries  %q\n", humanBytes(d.Bytes), d.Entries, d.Path)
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
				return strings.Join(lines, "\n") + "\n", nil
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
}

// compactBytes is humanBytes without the space, for key=value output.
func compactBytes(n int64) string { return strings.ReplaceAll(humanBytes(n), " ", "") }

func processNames(ps []host.Process) map[int]string {
	names := make(map[int]string, len(ps))
	for _, p := range ps {
		names[p.PID] = p.Name
	}
	return names
}

// processTable lists ps, one per line. names maps PIDs to process names, so each
// row can say what started it: a cron job or package manager reads differently
// from a stray script.
func processTable(ps []host.Process, names map[int]string, self int) string {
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
		}
		user := cmp.Or(p.User, fmt.Sprintf("uid%d", p.UID))
		// key=value without padding: every token the model reads costs on each later call.
		parent := cmp.Or(names[p.PPID], "?")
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

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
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
					problem := cmp.Or(ct.Problem(), "ok")
					fmt.Fprintf(&b, "%-28s %-10s health %-9s exit %-3d restarts %-3d up %-6s %-22s image %s\n",
						ct.Name, ct.State, cmp.Or(ct.Health, "none"), ct.ExitCode, ct.Restarts,
						humanAge(time.Since(ct.Started).Seconds()), problem, ct.Image)
				}
				if len(list) == 0 {
					b.WriteString("(no containers)\n")
				}
				return b.String(), nil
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
				for i, s := range lines {
					lines[i] = trim(s, 300)
				}
				return strings.Join(lines, "\n") + "\n", nil
			}),
		},
	}
}
