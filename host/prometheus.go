package host

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

// Prometheus reads metric history from a Prometheus server.
type Prometheus struct{ URL string }

type Point struct {
	Time  time.Time
	Value float64
}

// Range evaluates query from start to end, every step. A query with several
// series returns the first.
func (p Prometheus) Range(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]Point, error) {
	q := url.Values{"query": {query}, "start": {unix(start)}, "end": {unix(end)}, "step": {strconv.Itoa(int(step.Seconds()))}}
	var out struct {
		Data struct {
			Result []struct {
				Values [][2]any `json:"values"` // [unix seconds, "value"]
			} `json:"result"`
		} `json:"data"`
	}
	if err := jsonhttp.Call(ctx, "GET", p.URL+"/api/v1/query_range?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	if len(out.Data.Result) == 0 {
		return nil, nil
	}
	var pts []Point
	for _, v := range out.Data.Result[0].Values {
		secs, ok := v[0].(float64)
		s, ok2 := v[1].(string)
		if !ok || !ok2 {
			return nil, fmt.Errorf("prometheus: unexpected sample %v", v)
		}
		val, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, err
		}
		pts = append(pts, Point{Time: time.Unix(int64(secs), 0).UTC(), Value: val})
	}
	return pts, nil
}

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }
