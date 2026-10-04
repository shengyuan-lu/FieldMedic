package checks

import "fmt"

// Thresholds are the limits that raise an alert, keyed by check name.
// A metric is any numeric key in that check's Result.Data.
var Thresholds = map[string][]Threshold{
	"cpu":    {{Metric: UsedPct, Max: 90}},
	"memory": {{Metric: UsedPct, Max: 85}},
	"disk":   {{Metric: UsedPct, Max: 80}},
	"load":   {{Metric: UsedPct, Max: 200}},
	"swap":   {{Metric: UsedPct, Max: 80}},
	"inodes": {{Metric: UsedPct, Max: 90}},
	"oom":    {{Metric: RecentKills, Max: 1}},

	"containers": {{Metric: Failing, Max: 1}},
}

type Threshold struct {
	Metric string
	Max    float64
}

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
		if v, ok := r.Data[t.Metric].(float64); ok && v >= t.Max {
			out = append(out, Breach{t, v})
		}
	}
	return out
}
