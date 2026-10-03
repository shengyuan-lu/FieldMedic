package checks

// Thresholds are the limits that raise an alert, keyed by check name.
// A metric is any numeric key in that check's Result.Data.
var Thresholds = map[string][]Threshold{
	"disk":   {{Metric: "used_pct", Max: 80}},
	"cpu":    {{Metric: "used_pct", Max: 90}},
	"memory": {{Metric: "used_pct", Max: 85}},
}

type Threshold struct {
	Metric string
	Max    float64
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
