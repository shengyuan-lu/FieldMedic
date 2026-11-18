//go:build linux

package safety

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func skipInLogin(t *testing.T) {
	if login := inLogin(os.Getpid()); login != "" {
		t.Skipf("run from a login (%s), so its children are protected", login)
	}
}

func TestKill(t *testing.T) {
	skipInLogin(t)
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	for _, c := range []string{"kill 1", "kill 0", "kill -9 1", "kill " + strconv.Itoa(os.Getpid()), "kill 99999999", "kill abc"} {
		if a, err := (Policy{}).Check(c); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
	p := Policy{}
	a, err := p.Check("kill " + strconv.Itoa(pid))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("child exited normally; want killed")
	}
}

func TestReniceIoniceAndForceKill(t *testing.T) {
	skipInLogin(t)
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(child.Process.Pid)
	p := Policy{}
	for _, c := range []string{
		"renice -n 0 -p " + pid, "renice -n 20 -p " + pid, "renice -n -5 -p " + pid, "renice 10 " + pid,
		"renice -n 10 -p 1", "ionice -c 1 -p " + pid, "ionice -c 3 -p 1", "kill -9 1", "kill -15 " + pid,
	} {
		if a, err := p.Check(c); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
	run := func(cmd string) {
		t.Helper()
		a, err := p.Check(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Run(context.Background(), a); err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
	}
	run("renice -n 10 -p " + pid)
	if n, _ := niceOf(child.Process.Pid); n != 10 {
		t.Fatalf("nice %d, want 10", n)
	}
	if _, err := p.Check("renice -n 5 -p " + pid); err == nil {
		t.Fatal("renice raised a priority back up")
	}
	run("ionice -c 3 -p " + pid)
	run("kill -9 " + pid)
	if err := child.Wait(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("child exited with %v, want killed", err)
	}
}
