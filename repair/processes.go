package repair

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shengyuan-lu/fieldmedic/safety"
	"github.com/shengyuan-lu/fieldmedic/sysinfo"
)

type proc struct {
	sysinfo.Process
	cpuPct float64
}

// writeProcesses lists the top processes, by CPU for a CPU alert and by memory
// otherwise, with each one's owner and whether the safety check lets FieldMedic stop it.
func writeProcesses(b *strings.Builder, check string) {
	procs, err := sample(500 * time.Millisecond)
	if err != nil {
		fmt.Fprintf(b, "Processes: unavailable (%v)\n", err)
		return
	}
	by, key := "memory", func(p proc) float64 { return float64(p.RSS) }
	if check == "cpu" {
		by, key = "CPU", func(p proc) float64 { return p.cpuPct }
	}
	slices.SortFunc(procs, func(a, b proc) int { return cmp.Compare(key(b), key(a)) })
	fmt.Fprintf(b, "Top processes by %s:\n", by)
	for _, p := range procs[:min(8, len(procs))] {
		owner := fmt.Sprintf("uid %d", p.UID)
		switch p.UID {
		case 0:
			owner = "root"
		case os.Getuid():
			owner = "fieldmedic"
		}
		stop := "may stop"
		switch {
		case p.PID == os.Getpid():
			stop = "FieldMedic itself"
		case p.PID == 1 || safety.Protected(p.Name):
			stop = "protected"
		}
		fmt.Fprintf(b, "  PID %-7d CPU %5.1f%%  RSS %9s  %-10s %-17s %q\n",
			p.PID, p.cpuPct, human(int64(p.RSS)), owner, stop, trim(p.Command, 80))
	}
}

// sample reads every process twice, wait apart, to get each one's current CPU use.
func sample(wait time.Duration) ([]proc, error) {
	before, err := sysinfo.Processes()
	if err != nil {
		return nil, err
	}
	time.Sleep(wait)
	after, err := sysinfo.Processes()
	if err != nil {
		return nil, err
	}
	ticks := map[int]uint64{}
	for _, p := range before {
		ticks[p.PID] = p.Ticks
	}
	out := make([]proc, len(after))
	for i, p := range after {
		out[i] = proc{Process: p}
		if t, ok := ticks[p.PID]; ok && p.Ticks >= t {
			out[i].cpuPct = float64(p.Ticks-t) / wait.Seconds() // 100 ticks a second, so ticks/s is percent
		}
	}
	return out, nil
}

func trim(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
