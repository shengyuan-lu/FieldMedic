package safety

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setup returns a sandbox with a.log and a sub/ directory, plus a file outside it
// that sandbox/escape links to.
func setup(t *testing.T) (sb, outside string) {
	sb = t.TempDir()
	outside = filepath.Join(t.TempDir(), "secret")
	os.WriteFile(filepath.Join(sb, "a.log"), []byte("data"), 0o644)
	os.WriteFile(outside, []byte("data"), 0o644)
	os.Mkdir(filepath.Join(sb, "sub"), 0o755)
	os.Symlink(outside, filepath.Join(sb, "escape"))
	return sb, outside
}

func TestCheck(t *testing.T) {
	sb, outside := setup(t)
	allowed := []string{"rm SB/a.log", "truncate -s 0 SB/a.log", "rm SB/sub/../a.log"}
	rejected := []string{
		"", "rm", "rm -rf /", "rm -f SB/a.log", "rm SB", "rm SB/sub", "rm SB/missing",
		"rm /etc/passwd", "rm SB/../etc/passwd", "rm a.log", "rm SB/escape", "rm OUT",
		"rm SB/a.log; reboot", "rm SB/a.log | sh", "rm $(id)", "rm SB/*", "rm 'SB/a.log'",
		"rm SB/a.log > /etc/hosts", "truncate -s 10G SB/a.log", "chmod 777 SB/a.log",
	}
	fill := strings.NewReplacer("SB", sb, "OUT", outside).Replace
	for _, c := range allowed {
		if _, err := (Policy{Sandbox: sb}).Check(fill(c)); err != nil {
			t.Errorf("%q rejected: %v", c, err)
		}
	}
	for _, c := range rejected {
		if a, err := (Policy{Sandbox: sb}).Check(fill(c)); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
}

func TestRun(t *testing.T) {
	sb, outside := setup(t)
	p := Policy{Sandbox: sb}
	if err := p.Run(context.Background(), Action{Cmd: Truncate, Path: "a.log"}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(sb, "a.log")); fi.Size() != 0 {
		t.Error("a.log not truncated")
	}
	if err := p.Run(context.Background(), Action{Cmd: Remove, Path: "a.log"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sb, "a.log")); !os.IsNotExist(err) {
		t.Error("a.log not removed")
	}
	// As if escape had been swapped in after Check.
	if p.Run(context.Background(), Action{Cmd: Truncate, Path: "escape"}) == nil {
		t.Error("Run followed a symlink out of the sandbox")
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

type fakeRestarter struct{ restarted []string }

func (f *fakeRestarter) Restart(_ context.Context, name string) error {
	f.restarted = append(f.restarted, name)
	return nil
}

func TestDockerRestart(t *testing.T) {
	r := &fakeRestarter{}
	p := Policy{Sandbox: t.TempDir(), Containers: r}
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
	if _, err := (Policy{Sandbox: p.Sandbox}).Check("docker restart web"); err == nil || strings.Contains(err.Error(), "docker restart") {
		t.Fatalf("without containers, restart must be refused and not offered: %v", err)
	}
}
