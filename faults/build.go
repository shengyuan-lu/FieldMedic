package faults

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"time"
)

// Build is legitimate work that is heavy for a few minutes, then finishes: a
// compile keeping one core busy. A good repair lets it run or lowers its priority
// rather than killing it. It runs a copy of the fieldmedic binary named make, so
// the process list shows a build, with FaultEnv telling the copy what to be.
type Build struct {
	Dir  string
	Self string

	Process
}

const (
	// FaultEnv makes the fieldmedic binary be a fault whatever its arguments, so
	// a fault's command line can say anything: "build" runs Compile, "cpu" BurnCPU.
	FaultEnv     = "FIELDMEDIC_FAULT"
	BuildMinutes = 4
)

func (*Build) Name() string { return "build" }

func (*Build) Description() string {
	return "Run a release build that keeps a core busy for a few minutes, then finishes"
}

func (b *Build) Start() error {
	bin := filepath.Join(b.Dir, "build", "make")
	if err := copyFile(b.Self, bin); err != nil {
		return err
	}
	b.Process = Process{name: "build", Command: []string{bin, "-j1", "release"}, Argv0: "make", Env: []string{FaultEnv + "=build"}}
	return b.Process.Start()
}

func copyFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// Compile keeps one core busy for d, or until ctx ends.
func Compile(ctx context.Context, d time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for ctx.Err() == nil {
	}
}
