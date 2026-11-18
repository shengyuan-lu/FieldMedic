package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shengyuan-lu/fieldmedic/host"
)

func machine() *host.Snapshot {
	return &host.Snapshot{
		Procs: []host.Process{
			{PID: 1, PPID: 0, User: "root", Name: "systemd", Command: "/usr/lib/systemd/systemd", State: "S", CPUPct: 0.1, RSSBytes: 10 << 20},
			{PID: 800, PPID: 1, User: "root", Name: "sshd", Command: "sshd: /usr/sbin/sshd -D", State: "S", CPUPct: 50, RSSBytes: 5 << 20},
			{PID: 900, PPID: 1, User: "root", Name: "dnf", Command: "/usr/bin/dnf makecache", State: "R", CPUPct: 95, RSSBytes: 300 << 20, AgeSeconds: 40},
			{PID: 901, PPID: 900, UID: 1000, Name: "rpm", Command: "rpm -q", State: "S", CPUPct: 2, RSSBytes: 900 << 20},
			{PID: 950, PPID: 1, User: "fieldmedic", Name: "fieldmedic", Command: "/fieldmedic agent", State: "S", CPUPct: 1, RSSBytes: 20 << 20},
		},
		Disks:        []host.Filesystem{{Path: "/", Device: "/dev/vda1", Type: "xfs", UsedBytes: 90, AvailBytes: 10, Inodes: 100, InodesFree: 75}},
		Mem:          host.Memory{TotalBytes: 2 << 30, AvailableBytes: 1 << 30, SwapTotalBytes: 1 << 30, SwapFreeBytes: 1 << 29},
		LoadAvg:      host.Load{Load1: 3, Load5: 2, Load15: 1, CPUs: 2},
		OOMKillCount: 4,
		Files: []host.File{
			{Path: "/var/log/big.log", Size: 5 << 30, Modified: time.Now().Add(-2 * time.Hour)},
			{Path: "/var/log/small.log", Size: 10},
		},
		Logs: map[string][]string{"/var/log/dnf.log": {"one", "two", "three"}},
		Open: []host.OpenFile{
			{PID: 900, Name: "dnf", Path: "/var/log/big.log", Size: 5 << 30},
			{PID: 901, Name: "rpm", Path: "/var/tmp/old.db", Size: 2 << 30, Deleted: true},
			{PID: 800, Name: "sshd", Path: "/var/log/secure.1", Size: 3 << 30, Deleted: true},
		},
		Pressures: []host.Pressure{{Resource: "cpu", Some: [3]float64{80, 60, 20}}, {Resource: "io", Some: [3]float64{1, 0.5, 0}, Full: [3]float64{0.5, 0, 0}}},
		Trends: map[int][]host.TrendPoint{
			900: {{RSSBytes: 300 << 20}, {Seconds: 2, CPUPct: 95, RSSBytes: 340 << 20}, {Seconds: 4, CPUPct: 96, RSSBytes: 380 << 20},
				{Seconds: 6, CPUPct: 95, RSSBytes: 420 << 20}, {Seconds: 8, CPUPct: 94, RSSBytes: 460 << 20}, {Seconds: 10, CPUPct: 95, RSSBytes: 500 << 20}},
			901: {{RSSBytes: 900 << 20}, {Seconds: 2, CPUPct: 1, RSSBytes: 900 << 20}}, // exited after two samples
		},
		Kernel: []host.KernelLine{
			{Time: time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC), Text: "EXT4-fs (vda1): mounted"},
			{Time: time.Date(2026, 10, 4, 12, 5, 0, 0, time.UTC), Level: 3, Text: "Out of memory: Killed process 812 (java)"},
		},
		Conns: []host.Conn{
			{Local: "0.0.0.0:22", Remote: "0.0.0.0:0", State: "LISTEN", PID: 800, Name: "sshd"},
			{Local: "10.0.0.5:22", Remote: "203.0.113.9:40001", State: "SYN_RECV"},
			{Local: "10.0.0.5:22", Remote: "203.0.113.9:40002", State: "SYN_RECV"},
			{Local: "10.0.0.5:22", Remote: "198.51.100.1:50000", State: "ESTABLISHED", PID: 800, Name: "sshd"},
		},
		DiskIO: []host.DiskActivity{{Device: "vda", UtilPct: 98, WritesPerSec: 400, WriteBytesPerSec: 80 << 20, AwaitMs: 45}},
		Jobs:   []host.Job{{Source: "/etc/crontab", Schedule: "0 2 * * *", Command: "/usr/local/bin/backup"}},
		IO: []host.ProcessIO{
			{PID: 800, Name: "sshd", WritePerSec: 0, WriteBytes: 1 << 20},
			{PID: 900, Name: "dnf", WritePerSec: 50 << 20, ReadPerSec: 1 << 20, WriteBytes: 4 << 30},
		},
	}
}

func run(t *testing.T, name, args string) string {
	t.Helper()
	for _, tl := range Tools(machine(), 950) {
		if tl.Name != name {
			continue
		}
		var s map[string]any
		if err := json.Unmarshal(tl.Params, &s); err != nil || s["type"] != "object" {
			t.Fatalf("%s: bad schema %s: %v", name, tl.Params, err)
		}
		out, err := tl.Run(context.Background(), json.RawMessage(args))
		if err != nil {
			return "error: " + err.Error()
		}
		return out
	}
	t.Fatalf("no tool %s", name)
	return ""
}

func lines(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") }

func TestListProcesses(t *testing.T) {
	got := lines(run(t, "list_processes", `{"sort_by":"cpu","limit":3}`))
	if len(got) != 3 || !strings.Contains(got[0], "pid=900 ") || !strings.Contains(got[1], "pid=800 ") {
		t.Fatalf("cpu order:\n%s", strings.Join(got, "\n"))
	}
	if !strings.Contains(got[0], "may-stop") || !strings.Contains(got[0], "dnf makecache") || !strings.Contains(got[0], "age=40s") ||
		!strings.Contains(got[0], "parent=systemd ") {
		t.Errorf("dnf row: %s", got[0])
	}
	if !strings.Contains(got[1], "protected") {
		t.Errorf("sshd not marked protected: %s", got[1])
	}
	mem := lines(run(t, "list_processes", `{"sort_by":"memory"}`))
	if len(mem) != 5 || !strings.Contains(mem[0], "pid=901 ") || !strings.Contains(mem[0], "user=uid1000") ||
		!strings.Contains(mem[0], "parent=dnf ") {
		t.Fatalf("memory order:\n%s", strings.Join(mem, "\n"))
	}
	if !strings.Contains(strings.Join(mem, "\n"), "pid=1 ppid=0 parent=? ") {
		t.Errorf("init's missing parent not shown as ?:\n%s", strings.Join(mem, "\n"))
	}
	// Parents are named even when they aren't among the rows shown.
	if top := lines(run(t, "list_processes", `{"sort_by":"cpu","limit":1}`)); !strings.Contains(top[0], "parent=systemd ") {
		t.Errorf("parent not named: %s", top[0])
	}
	for _, l := range mem {
		if strings.HasPrefix(l, "pid=950 ") && !strings.Contains(l, "fieldmedic-itself") {
			t.Errorf("self not marked: %s", l)
		}
		if strings.HasPrefix(l, "pid=1 ") && !strings.Contains(l, "protected") {
			t.Errorf("init not protected: %s", l)
		}
	}
}

func TestProcessDetails(t *testing.T) {
	out := run(t, "process_details", `{"pid":900}`)
	parents := out[strings.Index(out, "Parents"):strings.Index(out, "Children")]
	if !strings.Contains(parents, "pid=1 ") || strings.Contains(parents, "pid=900 ") {
		t.Errorf("parents:\n%s", parents)
	}
	if !strings.Contains(out, "Children (1)") || !strings.Contains(out, "pid=901 ") {
		t.Errorf("children:\n%s", out)
	}
	if got := run(t, "process_details", `{"pid":12345}`); got != "error: no process 12345" {
		t.Errorf("missing pid: %s", got)
	}
	if got := run(t, "process_details", `{"pid":"x"}`); !strings.HasPrefix(got, "error: invalid arguments") {
		t.Errorf("bad args: %s", got)
	}
}

func TestMachineSummaries(t *testing.T) {
	for _, tc := range []struct{ tool, want string }{
		{"filesystems", "/ type=xfs used=90.0% free=10B inodes_used=25.0% device=/dev/vda1\n"},
		{"memory", "RAM 2.0 GiB total, 1.0 GiB available (50.0% used)\nSwap 1.0 GiB total, 50.0% used\nOOM kills since boot: 4"},
		{"load", "load 3.00 2.00 1.00 (1/5/15 min) on 2 CPU(s); 150% of capacity over 1 min"},
	} {
		if got := run(t, tc.tool, `{}`); !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want it to contain %q", tc.tool, got, tc.want)
		}
	}
}

func TestLargestFilesAndTail(t *testing.T) {
	got := lines(run(t, "largest_files", `{"dir":"/var/log"}`))
	if len(got) != 2 || !strings.Contains(got[0], "5.0 GiB") || !strings.Contains(got[0], "modified 2h ago") || !strings.Contains(got[0], `"/var/log/big.log"`) {
		t.Fatalf("got %q", got)
	}
	if got := run(t, "largest_files", `{"dir":"/srv"}`); got != "(no files)\n" {
		t.Errorf("empty dir: %q", got)
	}
	if got := run(t, "tail_file", `{"path":"/var/log/dnf.log","lines":2}`); got != "two\nthree\n" {
		t.Errorf("tail: %q", got)
	}
	if got := run(t, "tail_file", `{"path":"/nope"}`); !strings.HasPrefix(got, "error:") {
		t.Errorf("missing file: %q", got)
	}
}

func TestNewestLines(t *testing.T) {
	if got := newestLines([]string{"a", "b"}); got != "a\nb\n" {
		t.Errorf("fits: %q", got)
	}
	long := strings.Repeat("x", maxLine)
	var log []string
	for i := range 20 {
		log = append(log, fmt.Sprintf("%02d %s", i, long))
	}
	got := newestLines(log)
	if len(got) > maxOutput {
		t.Errorf("%d bytes, over the %d the model sees", len(got), maxOutput)
	}
	if !strings.HasPrefix(got, "(11 older lines left out)\n11 ") || !strings.HasSuffix(got, "19 "+long+"\n") {
		t.Errorf("want the newest lines and a note, got %q…%q", got[:40], got[len(got)-10:])
	}
}

func TestTrimKeepsCharactersWhole(t *testing.T) {
	if got := trim("héllo", 2); got != "h…" {
		t.Errorf("got %q", got)
	}
	if got := trim("héllo", 3); got != "hé…" {
		t.Errorf("got %q", got)
	}
	if got := trim("hi", 2); got != "hi" {
		t.Errorf("got %q", got)
	}
}

func TestTailFileTrimsLongLines(t *testing.T) {
	m := machine()
	m.Logs["/var/log/wide.log"] = []string{strings.Repeat("é", maxLine)}
	var tail Tool
	for _, tl := range Tools(m, 950) {
		if tl.Name == "tail_file" {
			tail = tl
		}
	}
	got, err := tail.Run(context.Background(), json.RawMessage(`{"path":"/var/log/wide.log"}`))
	if err != nil || !strings.HasSuffix(got, "…\n") || len(got) > maxLine+len("…\n") || !utf8.ValidString(got) {
		t.Errorf("got %d bytes, err %v: %q", len(got), err, got)
	}
}

func TestDirectorySizes(t *testing.T) {
	got := lines(run(t, "directory_sizes", `{"dir":"/"}`))
	if len(got) != 1 || !strings.Contains(got[0], "5.0 GiB") || !strings.Contains(got[0], "2 entries") || !strings.Contains(got[0], `"/var"`) {
		t.Fatalf("got %q", got)
	}
	if got := run(t, "directory_sizes", `{"dir":"/srv"}`); got != "(empty)\n" {
		t.Errorf("empty dir: %q", got)
	}
}

func TestClamp(t *testing.T) {
	for _, tc := range [][4]int{{0, 10, 30, 10}, {-5, 10, 30, 10}, {5, 10, 30, 5}, {99, 10, 30, 30}} {
		if got := clamp(tc[0], tc[1], tc[2]); got != tc[3] {
			t.Errorf("clamp(%d, %d, %d) = %d, want %d", tc[0], tc[1], tc[2], got, tc[3])
		}
	}
}

func TestHumanUnits(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 512: "512 B", 2048: "2.0 KiB", 3 << 30: "3.0 GiB"} {
		if got := host.HumanBytes(n); got != want {
			t.Errorf("host.HumanBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for secs, want := range map[float64]string{5: "5s", 90: "1m", 7200: "2h", 3 * 86400: "3d"} {
		if got := humanAge(secs); got != want {
			t.Errorf("humanAge(%v) = %q, want %q", secs, got, want)
		}
	}
}

type fakeContainers struct{ list []host.Container }

func (f fakeContainers) Details(context.Context) ([]host.Container, error) { return f.list, nil }

func (f fakeContainers) Stats(context.Context) ([]host.ContainerStats, error) {
	return []host.ContainerStats{{Name: "db", CPUPct: 3, MemBytes: 200 << 20, MemLimit: 1 << 30}, {Name: "web", CPUPct: 97.5, MemBytes: 50 << 20}}, nil
}

func (f fakeContainers) Logs(_ context.Context, name string, n int) ([]string, error) {
	if name != "web" {
		return nil, errors.New("no such container: " + name)
	}
	return []string{"start", strings.Repeat("x", 500), fmt.Sprintf("asked for %d", n)}, nil
}

func runContainerTool(t *testing.T, name, args string) string {
	t.Helper()
	c := fakeContainers{list: []host.Container{
		{Name: "web", Image: "nginx:1", State: "running", Health: "unhealthy", Restarts: 2, Started: time.Now().Add(-3 * time.Hour)},
		{Name: "db", Image: "postgres:17", State: "running", Health: "healthy"},
	}}
	for _, tl := range ContainerTools(c) {
		if tl.Name == name {
			out, err := tl.Run(context.Background(), json.RawMessage(args))
			if err != nil {
				return "error: " + err.Error()
			}
			return out
		}
	}
	t.Fatalf("no tool %s", name)
	return ""
}

func TestListContainers(t *testing.T) {
	got := lines(runContainerTool(t, "list_containers", `{}`))
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	if want := `web state=running health=unhealthy exit=0 restarts=2 up=3h problem="unhealthy" image=nginx:1`; got[0] != want {
		t.Errorf("web row:\n got %s\nwant %s", got[0], want)
	}
	if !strings.Contains(got[1], `problem="none"`) {
		t.Errorf("healthy row: %q", got[1])
	}
}

func TestContainerLogs(t *testing.T) {
	got := lines(runContainerTool(t, "container_logs", `{"name":"web"}`))
	if len(got) != 3 || got[0] != "start" || len(got[1]) > 310 || got[2] != "asked for 50" {
		t.Fatalf("got %q", got)
	}
	if got := runContainerTool(t, "container_logs", `{"name":"nope","lines":5}`); !strings.HasPrefix(got, "error: no such container") {
		t.Fatalf("got %q", got)
	}
}

func TestOpenFiles(t *testing.T) {
	got := lines(run(t, "open_files", `{}`))
	if len(got) != 2 || !strings.Contains(got[0], "pid=800 ") || !strings.Contains(got[0], "size=3.0GiB deleted") || !strings.Contains(got[1], "pid=901 ") {
		t.Fatalf("deleted files, biggest first: %q", got)
	}
	if got := run(t, "open_files", `{"path":"/var/log/../log/big.log"}`); !strings.Contains(got, "pid=900 name=dnf size=5.0GiB path=") || strings.Contains(got, "deleted") {
		t.Fatalf("who holds big.log: %q", got)
	}
	if got := run(t, "open_files", `{"path":"/nope"}`); !strings.Contains(got, "no process has /nope open") {
		t.Fatalf("got %q", got)
	}
}

func TestProcessIO(t *testing.T) {
	got := lines(run(t, "process_io", `{"limit":1}`))
	if len(got) != 1 || got[0] != "pid=900 name=dnf write=50.0MiB/s read=1.0MiB/s written=4.0GiB read_total=0B" {
		t.Fatalf("got %q", got)
	}
}

func TestSignalTools(t *testing.T) {
	if got := run(t, "pressure", `{}`); !strings.Contains(got, "cpu some waited 80.0% 60.0% 20.0%, all waited 0.0% 0.0% 0.0% (10s 60s 300s)") {
		t.Errorf("pressure: %q", got)
	}
	if got := run(t, "process_trend", `{"pid":900}`); !strings.Contains(got, "t=10s cpu=95.0% rss=500.0MiB") || !strings.Contains(got, "memory changed by +200.0MiB in 10s") {
		t.Errorf("trend: %q", got)
	}
	if got := run(t, "process_trend", `{"pid":901}`); !strings.Contains(got, "exited while being watched") {
		t.Errorf("exited: %q", got)
	}
	if got := run(t, "kernel_log", `{"match":"OUT OF MEMORY"}`); got != "12:05:00 Out of memory: Killed process 812 (java)\n" {
		t.Errorf("kernel_log: %q", got)
	}
	got := run(t, "network_connections", `{}`)
	for _, want := range []string{"0.0.0.0:22 pid=800 name=sshd", "ESTABLISHED=1 SYN_RECV=2", "203.0.113.9 2\n  198.51.100.1 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("connections missing %q in %q", want, got)
		}
	}
	if got := run(t, "disk_activity", `{}`); got != "vda busy=98% reads=0/s writes=400/s read=0B/s write=80.0MiB/s wait=45.0ms\n" {
		t.Errorf("disk_activity: %q", got)
	}
	if got := run(t, "scheduled_jobs", `{}`); got != "/etc/crontab: \"0 2 * * *\" runs \"/usr/local/bin/backup\"\n" {
		t.Errorf("scheduled_jobs: %q", got)
	}
}

func TestContainerStats(t *testing.T) {
	got := lines(runContainerTool(t, "container_stats", `{}`))
	if len(got) != 2 || got[0] != "web cpu=97.5% mem=50.0MiB of 0B" || !strings.HasPrefix(got[1], "db cpu=3.0%") {
		t.Fatalf("got %q", got)
	}
}

func TestLoadShowsHowTheCPUsSpentTheirTime(t *testing.T) {
	m := machine()
	m.LoadAvg.CPU = &host.CPUShare{User: 8, System: 4, IOWait: 1, Idle: 87}
	m.LoadAvg.Queue = host.RunQueue{Running: 1}
	for _, tl := range Tools(m, 950) {
		if tl.Name == "load" {
			out, _ := tl.Run(context.Background(), json.RawMessage(`{}`))
			if !strings.Contains(out, "last second: user 8% system 4% iowait 1% steal 0% idle 87%; 1 running, 0 blocked") {
				t.Fatalf("got %q", out)
			}
		}
	}
}

func TestPressureOnlyWithPSI(t *testing.T) {
	has := func(m *host.Snapshot) bool {
		for _, tl := range Tools(m, 950) {
			if tl.Name == pressureTool {
				return true
			}
		}
		return false
	}
	m := machine()
	if !has(m) {
		t.Fatal("pressure tool missing")
	}
	m.Pressures = nil
	if has(m) {
		t.Fatal("offered the pressure tool on a kernel without PSI")
	}
}

func TestInLoginLabel(t *testing.T) {
	m := &host.Snapshot{Procs: []host.Process{
		{PID: 1, Name: "systemd"},
		{PID: 800, PPID: 1, Name: "sshd"},
		{PID: 810, PPID: 800, Name: "sshd-session"},
		{PID: 820, PPID: 810, Name: "bash"},
		{PID: 830, PPID: 820, Name: "node", CPUPct: 80},
		{PID: 900, PPID: 1, Name: "python3", CPUPct: 70},
	}}
	for _, tl := range Tools(m, 950) {
		if tl.Name != "list_processes" {
			continue
		}
		out, err := tl.Run(context.Background(), json.RawMessage(`{"sort_by":"cpu"}`))
		if err != nil {
			t.Fatal(err)
		}
		got := lines(out)
		if !strings.Contains(got[0], "pid=830 ") || !strings.Contains(got[0], " in-login ") {
			t.Errorf("login child not marked in-login: %s", got[0])
		}
		if !strings.Contains(got[1], "pid=900 ") || !strings.Contains(got[1], " may-stop ") {
			t.Errorf("service child not may-stop: %s", got[1])
		}
		return
	}
	t.Fatal("no list_processes tool")
}
