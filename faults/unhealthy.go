package faults

import (
	"errors"
	"io/fs"
	"os"
)

// Unhealthy fails a container's health check, which passes while Path doesn't
// exist. The container deletes Path when it starts, so a restart fixes it;
// scripts/deploy.sh runs the container.
type Unhealthy struct {
	Container string
	Path      string
}

func (*Unhealthy) Name() string { return "unhealthy" }

func (u *Unhealthy) Description() string {
	return "Make the " + u.Container + " container fail its health check"
}

func (u *Unhealthy) Start() error { return os.WriteFile(u.Path, nil, 0o644) }

// Active is true until the container restarts or the file is removed.
func (u *Unhealthy) Active() bool {
	_, err := os.Stat(u.Path)
	return err == nil
}

func (u *Unhealthy) Stop() error {
	if err := os.Remove(u.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
