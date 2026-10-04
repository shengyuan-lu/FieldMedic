// Package checks holds the probes FieldMedic runs each tick.
// To add one, implement Check in its own file and list it in All.
package checks

import (
	"context"
	"math"
	"time"
)

// Name identifies a check; it's also the "check" field on its events.
type Name string

const (
	NameCPU    Name = "cpu"
	NameMemory Name = "memory"
	NameDisk   Name = "disk"
)

// UsedPct is the Result.Data key every check reports, in percent.
const UsedPct = "used_pct"

type Check interface {
	Name() Name
	Run(ctx context.Context) (Result, error)
}

type Result struct {
	Summary string
	Data    map[string]any
}

// round1 keeps one decimal: more precision is noise in logs and on the dashboard.
func round1(v float64) float64 { return math.Round(v*10) / 10 }

func All() []Check {
	return []Check{
		CPU{Sample: time.Second},
		Memory{},
		Disk{Path: "/"},
	}
}
