package checks

import (
	"fmt"
	"time"
)

// Thresholds are the limits that raise an alert, keyed by check name.
// A metric is any numeric key in that check's Result.Data. For is how long a
// check must stay over the limit before an incident opens: noisy metrics wait
// longer, and a filling disk barely waits. Load is already a one-minute average,
// so it waits longest, and counts only while something is contended.
var Thresholds = map[string][]Threshold{
	"cpu":    {{Metric: UsedPct, Max: 90, For: 10 * time.Second}},
	"memory": {{Metric: UsedPct, Max: 85, For: 10 * time.Second}},
	"disk":   {{Metric: UsedPct, Max: 80, For: 5 * time.Second}},
	"load":   {{Metric: UsedPct, Max: 200, For: 30 * time.Second, Only: contended}},
	"swap":   {{Metric: UsedPct, Max: 80, For: 15 * time.Second}},
	"inodes": {{Metric: UsedPct, Max: 90, For: 5 * time.Second}},
	"oom":    {{Metric: RecentKills, Max: 1}}, // a kill already happened

	"containers": {{Metric: Failing, Max: 1, For: 10 * time.Second}},
}

type Threshold struct {
	Metric string
	Max    float64
	For    time.Duration
	Only   func(Result) bool `json:"-"` // if set, the limit counts only while it holds
}

func contended(r Result) bool { return r.Data[Contended] == 1.0 }

// String is the limit as people read it: "90%" for a percentage, else the number.
func (t Threshold) String() string {
	if t.Metric == UsedPct {
		return fmt.Sprintf("%.0f%%", t.Max)
	}
	return fmt.Sprintf("%g", t.Max)
}

type Breach struct {
	Threshold
	Value float64
}

// Breaches returns the thresholds that r meets or exceeds.
func Breaches(check string, r Result) []Breach {
	var out []Breach
	for _, t := range Thresholds[check] {
		if v, ok := r.Data[t.Metric].(float64); ok && v >= t.Max && (t.Only == nil || t.Only(r)) {
			out = append(out, Breach{t, v})
		}
	}
	return out
}
