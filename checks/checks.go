// Package checks holds the probes FieldMedic runs each tick.
// To add one, implement Check in its own file and list it in All.
package checks

import (
	"context"
	"math"
	"time"
)

// UsedPct is the Result.Data key every check reports, in percent.
const UsedPct = "used_pct"

type Check interface {
	Name() string
	Run(ctx context.Context) (Result, error)
}

type Result struct {
	Summary string
	Data    map[string]any
}

// round1 keeps one decimal: more precision is noise in logs and on the dashboard.
func round1(v float64) float64 { return math.Round(v*10) / 10 }

// All returns every check. root is where the host's filesystem is mounted ("" or
// "/" outside a container), so disks are measured on the host, not the container.
func All(root string) []Check {
	return []Check{
		CPU{Sample: time.Second},
		Memory{},
		Disk{Path: "/", Root: root},
		Load{},
		Swap{},
		Inodes{Path: "/", Root: root},
		&OOM{Window: 10 * time.Minute},
	}
}
