// Package checks holds the probes FieldMedic runs each tick.
// To add one, implement Check and append it to All.
package checks

import "context"

type Check interface {
	Name() string
	Run(ctx context.Context) (Result, error)
}

type Result struct {
	Summary string
	Data    map[string]any
}

func All() []Check {
	return []Check{Disk{Path: "/"}}
}
