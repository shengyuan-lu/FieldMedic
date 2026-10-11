package faults

import (
	"sync"
	"time"
)

// Respawn is a CPU hog that comes back a second after anything stops it, as under
// a supervisor, so no repair FieldMedic may make lasts and it has to escalate.
type Respawn struct {
	Command []string

	mu   sync.Mutex
	proc *Process
	quit chan struct{}
}

func (*Respawn) Name() string { return "respawn" }

func (*Respawn) Description() string {
	return "Spin the CPU from a process that restarts whenever it's stopped, so FieldMedic has to escalate"
}

func (r *Respawn) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.quit != nil {
		return nil
	}
	r.proc = &Process{name: "respawn", Command: r.Command}
	if err := r.proc.Start(); err != nil {
		return err
	}
	r.quit = make(chan struct{})
	go r.supervise(r.proc, r.quit)
	return nil
}

func (r *Respawn) supervise(p *Process, quit chan struct{}) {
	for {
		select {
		case <-quit:
			return
		case <-p.exited():
		}
		select {
		case <-quit:
			return
		case <-time.After(time.Second):
		}
		r.mu.Lock()
		if r.quit == quit { // not stopped while waiting
			p.Start()
		}
		r.mu.Unlock()
	}
}

func (r *Respawn) Active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.quit != nil
}

func (r *Respawn) Stop() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.quit == nil {
		return nil
	}
	close(r.quit)
	r.quit = nil
	return r.proc.Stop()
}
