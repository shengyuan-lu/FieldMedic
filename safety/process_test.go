//go:build linux

package safety

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

func TestKill(t *testing.T) {
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	for _, c := range []string{"kill 1", "kill 0", "kill -9 " + strconv.Itoa(pid), "kill " + strconv.Itoa(os.Getpid()), "kill 99999999", "kill abc"} {
		if a, err := (Policy{Sandbox: "/"}).Check(c); err == nil {
			t.Errorf("%q allowed: %+v", c, a)
		}
	}
	p := Policy{Sandbox: t.TempDir()}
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
