package checks

import (
	"context"
	"fmt"
	"time"

	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

// RecentKills is the OOM check's metric: kills inside the window.
const RecentKills = "recent_kills"

// OOM counts processes the kernel's out-of-memory killer stopped within Window.
// A kill is a single moment, so the window keeps the alert up long enough to
// investigate. Only one tick runs it at a time.
type OOM struct {
	Window time.Duration
	Count  func() (uint64, error) // nil reads the host

	last  uint64
	kills []time.Time
	init  bool
}

func (*OOM) Name() string { return "oom" }

func (o *OOM) Run(context.Context) (Result, error) {
	count := o.Count
	if count == nil {
		count = sysinfo.OOMKills
	}
	n, err := count()
	if err != nil {
		return Result{}, err
	}
	now := time.Now()
	if o.init && n > o.last {
		for range n - o.last {
			o.kills = append(o.kills, now)
		}
	}
	o.last, o.init = n, true
	for len(o.kills) > 0 && now.Sub(o.kills[0]) > o.Window {
		o.kills = o.kills[1:]
	}
	recent := float64(len(o.kills))
	return Result{
		Summary: fmt.Sprintf("%.0f OOM kills in the last %.0f minutes", recent, o.Window.Minutes()),
		Data:    map[string]any{RecentKills: recent},
	}, nil
}
