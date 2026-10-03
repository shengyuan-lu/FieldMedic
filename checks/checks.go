// Package checks holds the probes FieldMedic runs each tick.
// To add one, implement Check in its own file and list it in All.
package checks

import (
	"context"
	"time"
)

type Check interface {
	Name() string
	Run(ctx context.Context) (Result, error)
}

type Result struct {
	Summary string
	Data    map[string]any
}

func All() []Check {
	return []Check{
		Disk{Path: "/"},
		CPU{Sample: time.Second},
		Memory{},
	}
}
