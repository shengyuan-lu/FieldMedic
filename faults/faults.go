// Package faults injects controlled failures for FieldMedic to detect and repair.
// To add one, implement Fault in its own file and list it in Defaults.
package faults

import (
	"errors"
	"fmt"
	"sync"
)

// Name identifies a fault in the API, the CLI, and the dashboard.
type Name string

const (
	NameCPU    Name = "cpu"
	NameMemory Name = "memory"
	NameDisk   Name = "disk"
)

type Fault interface {
	Name() Name
	Description() string
	Start() error
	Stop() error
}

func Defaults(sandbox string) []Fault {
	return []Fault{
		&CPUBurn{},
		&MemoryHog{TargetPct: 90, MaxBytes: 1 << 30},
		&DiskFill{Dir: sandbox, TargetPct: 90},
	}
}

// Repairable is a fault the agent may fix on its own, so it reports whether it's
// still in effect rather than the injector remembering that it was started.
type Repairable interface {
	Active() bool
}

var ErrUnknown = errors.New("unknown fault")

type Status struct {
	Name        Name   `json:"name"`
	Description string `json:"description"`
	Active      bool   `json:"active"`
}

// Injector tracks which faults are active and serializes Start/Stop.
type Injector struct {
	mu     sync.Mutex
	faults []Fault
	active map[Name]bool
}

func NewInjector(faults ...Fault) *Injector {
	return &Injector{faults: faults, active: map[Name]bool{}}
}

func (in *Injector) List() []Status {
	in.mu.Lock()
	defer in.mu.Unlock()
	out := make([]Status, len(in.faults))
	for i, s := range in.faults {
		out[i] = Status{Name: s.Name(), Description: s.Description(), Active: in.isActive(s)}
	}
	return out
}

func (in *Injector) Start(name Name) error {
	return in.set(name, true)
}

func (in *Injector) Stop(name Name) error {
	return in.set(name, false)
}

// StopAll stops every fault, including leftovers from a previous process.
func (in *Injector) StopAll() error {
	in.mu.Lock()
	defer in.mu.Unlock()
	var errs []error
	for _, f := range in.faults {
		if err := f.Stop(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.Name(), err))
		}
		in.active[f.Name()] = false
	}
	return errors.Join(errs...)
}

func (in *Injector) isActive(f Fault) bool {
	if r, ok := f.(Repairable); ok {
		return r.Active()
	}
	return in.active[f.Name()]
}

func (in *Injector) set(name Name, on bool) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, s := range in.faults {
		if s.Name() != name {
			continue
		}
		if in.isActive(s) == on {
			return nil
		}
		var err error
		if on {
			err = s.Start()
		} else {
			err = s.Stop()
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		in.active[name] = on
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUnknown, name)
}
