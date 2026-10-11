package faults

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// stopWait is how long a fault process gets to exit after SIGTERM.
const stopWait = 5 * time.Second

// Process is a fault that runs in a child process of its own ("fieldmedic fault
// cpu"), so the agent can stop one culprit without ending the other faults, and
// the process list shows the culprit as it is.
type Process struct {
	name, desc string
	Command    []string // the child's path and arguments
	Argv0      string   // if set, the name the child sees itself run as
	Env        []string // added to the injector's environment

	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{} // closed when the child exits
}

func (p *Process) Name() string        { return p.name }
func (p *Process) Description() string { return p.desc }

func (p *Process) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cmd := exec.Command(p.Command[0], p.Command[1:]...)
	if p.Argv0 != "" {
		cmd.Args[0] = p.Argv0
	}
	cmd.Env = append(os.Environ(), p.Env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	p.cmd, p.done = cmd, done
	return nil
}

// exited is closed when the current child exits.
func (p *Process) exited() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done
}

// Active is true while the child runs; the agent may have stopped it.
func (p *Process) Active() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *Process) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil {
		return nil
	}
	defer func() { p.cmd = nil }()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-p.done:
	case <-time.After(stopWait):
		p.cmd.Process.Kill()
		<-p.done
	}
	return nil
}
