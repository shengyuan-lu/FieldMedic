package safety

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/shengyuan-lu/fieldmedic/host"
)

// setup returns a root standing in for the host's filesystem, holding
// var/log/a.log, a var/log/sub/ directory, and var/log/escape linking to a file
// outside the root.
func setup(t *testing.T) (root, outside string) {
	root = t.TempDir()
	outside = filepath.Join(t.TempDir(), "secret")
	logs := filepath.Join(root, "var/log")
	os.MkdirAll(filepath.Join(logs, "sub"), 0o755)
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	os.WriteFile(filepath.Join(logs, "a.log"), []byte("data"), 0o644)
	os.WriteFile(filepath.Join(root, "etc/app.conf"), []byte("data"), 0o644)
	os.WriteFile(outside, []byte("data"), 0o644)
	os.Symlink(outside, filepath.Join(logs, "escape"))
	return root, outside
}

func TestCheck(t *testing.T) {
	root, outside := setup(t)
	p := Policy{Root: root}
	allowed := map[string]string{
		"rm /var/log/a.log":            "var/log/a.log",
		"truncate -s 0 /var/log/a.log": "var/log/a.log",
		"rm /var/log/sub/../a.log":     "var/log/a.log",
		"rm /etc/app.conf":             "etc/app.conf", // anywhere on the host; the model judges what is safe to delete
	}
	for c, want := range allowed {
		if a, err := p.Check(c); err != nil || a.Path != want {
			t.Errorf("%q: got %+v, %v; want path %s", c, a, err, want)
		}
	}
	rejected := []string{
		"", "rm", "rm /", "rm -rf /", "rm -f /var/log/a.log", "rm /var/log", "rm /var/log/sub", "rm /var/log/missing",
		"rm var/log/a.log", "rm /var/log/escape", "rm OUT", "rm /../../OUT",
		"rm /var/log/a.log; reboot", "rm /var/log/a.log | sh", "rm $(id)", "rm /var/log/*", "rm '/var/log/a.log'",
		"rm /var/log/a.log > /etc/hosts", "truncate -s 10G /var/log/a.log", "chmod 777 /var/log/a.log",
	}
	fill := strings.NewReplacer("OUT", outside).Replace
	for _, c := range rejected {
		if a, err := p.Check(fill(c)); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
}

func TestRun(t *testing.T) {
	root, outside := setup(t)
	p := Policy{Root: root}
	log := filepath.Join(root, "var/log/a.log")
	if err := p.Run(context.Background(), Action{Cmd: Truncate, Path: "var/log/a.log"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(log); fi.Size() != 0 {
		t.Error("a.log not truncated")
	}
	if err := p.Run(context.Background(), Action{Cmd: Remove, Path: "var/log/a.log"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("a.log not removed")
	}
	// As if escape had been swapped in after Check.
	if p.Run(context.Background(), Action{Cmd: Truncate, Path: "var/log/escape"}) == nil {
		t.Error("Run followed a symlink out of the root")
	}
	if b, _ := os.ReadFile(outside); string(b) != "data" {
		t.Error("outside file changed")
	}
}

func TestProtected(t *testing.T) {
	for _, name := range []string{"systemd", "systemd-journal", "sshd", "sshd-session", "dockerd", "containerd-shim", "docker-proxy"} {
		if !Protected(name) {
			t.Errorf("%s not protected", name)
		}
	}
	for _, name := range []string{"dnf", "fieldmedic", "python3", "stress-ng"} {
		if Protected(name) {
			t.Errorf("%s protected", name)
		}
	}
}

type fakeRestarter struct {
	restarted []string
	list      []host.Container
	err       error
}

func (f *fakeRestarter) List(context.Context) ([]host.Container, error) { return f.list, f.err }

func (f *fakeRestarter) Restart(_ context.Context, name string) error {
	f.restarted = append(f.restarted, name)
	return nil
}

func TestDockerRestart(t *testing.T) {
	r := &fakeRestarter{}
	p := Policy{Root: t.TempDir(), Containers: r}
	a, err := p.Check("docker restart web-1")
	if err != nil || a.Cmd != Restart || a.Container != "web-1" {
		t.Fatalf("got %+v, %v", a, err)
	}
	if err := p.Run(context.Background(), a); err != nil || len(r.restarted) != 1 || r.restarted[0] != "web-1" {
		t.Fatalf("restarted %v, %v", r.restarted, err)
	}
	for _, c := range []string{
		"docker restart fieldmedic", "docker restart fieldmedic-injector", "docker restart",
		"docker restart a b", "docker restart -t0 web", "docker stop web", "docker restart .web", "docker rm web",
	} {
		if a, err := p.Check(c); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
	if _, err := (Policy{Root: p.Root}).Check("docker restart web"); err == nil || strings.Contains(err.Error(), "docker restart") {
		t.Fatalf("without containers, restart must be refused and not offered: %v", err)
	}
}

func TestExplain(t *testing.T) {
	root, _ := setup(t)
	p := Policy{Root: root}
	for cmd, want := range map[string]string{
		"truncate -s 0 /var/log/a.log": "No shell syntax ✓, An allowed command ✓, An absolute path ✓, An existing regular file ✓",
		"rm /var/log/sub":              "No shell syntax ✓, An allowed command ✓, An absolute path ✓, An existing regular file ✗",
		"rm var/log/a.log":             "No shell syntax ✓, An allowed command ✓, An absolute path ✗",
		"rm -rf /":                     "No shell syntax ✓, An allowed command ✗",
		"rm /var/log/a.log; reboot":    "No shell syntax ✗",
		"renice -n 0 -p 42":            "No shell syntax ✓, An allowed command ✓, Priority 1 to 19 ✗",
		"kill 1":                       "No shell syntax ✓, An allowed command ✓, Not init (PID 1) ✗",
		"docker restart web":           "No shell syntax ✓, An allowed command ✗", // no Docker access
	} {
		var got []string
		for _, v := range p.Explain(cmd) {
			got = append(got, map[bool]string{true: string(v.Rule) + " ✓", false: string(v.Rule) + " ✗"}[v.Passed])
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%q:\n got %s\nwant %s", cmd, strings.Join(got, ", "), want)
		}
	}
	if vs := p.Explain("rm /var/log/sub"); vs[3].Why != "/var/log/sub: not a regular file" {
		t.Errorf("why: %+v", vs[3])
	}
	var why []string
	for _, v := range p.Explain("truncate -s 0 /var/log/a.log") {
		why = append(why, v.Why)
	}
	if want := []string{"only letters, digits, spaces and ./_+-", "truncate -s 0 is allowed", "/var/log/a.log", "a regular file of 4 B"}; !slices.Equal(why, want) {
		t.Errorf("evidence %q, want %q", why, want)
	}
}

func TestFieldMedicsOwnProcessesAreProtected(t *testing.T) {
	proc = t.TempDir()
	t.Cleanup(func() { proc = "/proc" })
	ours, theirs, faults := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	for pid, cgroup := range map[int]string{
		101: "0::/system.slice/docker-" + ours + ".scope\n",
		102: "0::/system.slice/docker-" + theirs + ".scope\n",
		103: "0::/user.slice/user-1000.slice/session-3.scope\n",
		104: "0::/system.slice/docker-" + faults + ".scope\n",
	} {
		os.MkdirAll(filepath.Join(proc, strconv.Itoa(pid)), 0o755)
		os.WriteFile(filepath.Join(proc, strconv.Itoa(pid), "cgroup"), []byte(cgroup), 0o644)
	}
	c := &fakeRestarter{list: []host.Container{{ID: ours, Name: "fieldmedic-caddy"}, {ID: theirs, Name: "shop-web"}, {ID: faults, Name: "fieldmedic-injector"}}}
	p := Policy{Containers: c}
	if err := p.notOurs(101); err == nil || !strings.Contains(err.Error(), "FieldMedic's fieldmedic-caddy container") {
		t.Errorf("a process in FieldMedic's proxy: %v", err)
	}
	if err := p.notOurs(102); err != nil {
		t.Errorf("a process in someone else's container: %v", err)
	}
	if err := p.notOurs(104); err != nil {
		t.Errorf("an injected fault is there to be stopped: %v", err)
	}
	if err := p.notOurs(103); err != nil {
		t.Errorf("a process outside any container: %v", err)
	}
	c.err = errors.New("proxy down")
	if err := p.notOurs(102); err == nil {
		t.Error("a container that can't be looked up should be refused")
	}
	if err := (Policy{}).notOurs(101); err != nil {
		t.Errorf("without Docker access there's nothing to check: %v", err)
	}
}

func TestInLogin(t *testing.T) {
	proc = t.TempDir()
	t.Cleanup(func() { proc = "/proc" })
	// 40 and 41 are each other's parent, as a reused PID could make them.
	for pid, p := range map[int]struct {
		comm string
		ppid int
	}{
		800: {"sshd", 1}, 810: {"sshd-session", 800}, 820: {"bash", 810}, 830: {"node", 820},
		700: {"login", 1}, 720: {"bash", 700},
		900: {"python3", 1}, 40: {"a", 41}, 41: {"b", 40},
	} {
		dir := filepath.Join(proc, strconv.Itoa(pid))
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "comm"), []byte(p.comm+"\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "stat"), []byte(strconv.Itoa(pid)+" ("+p.comm+") S "+strconv.Itoa(p.ppid)+" 0 0"), 0o644)
	}
	for pid, want := range map[int]string{830: "sshd-session", 820: "sshd-session", 720: "login", 900: "", 40: "", 12345: ""} {
		if got := inLogin(pid); got != want {
			t.Errorf("inLogin(%d) = %q, want %q", pid, got, want)
		}
	}
	for cmd, want := range map[string]bool{"kill 830": false, "ionice -c 3 -p 720": false, "kill 900": true} {
		verdicts := Policy{}.Explain(cmd)
		last := verdicts[len(verdicts)-1]
		if last.Rule != RuleLogin || last.Passed != want {
			t.Errorf("%s: %+v, want %s passed=%v", cmd, last, RuleLogin, want)
		}
	}
}
