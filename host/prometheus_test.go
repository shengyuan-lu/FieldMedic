package host

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPrometheusRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" || r.URL.Query().Get("query") != "node_load1" || r.URL.Query().Get("step") != "60" {
			t.Errorf("request %s", r.URL)
		}
		w.Write([]byte(`{"status":"success","data":{"result":[{"values":[[1760150400,"0.5"],[1760150460,"2.25"]]}]}}`))
	}))
	defer srv.Close()
	end := time.Unix(1760150460, 0)
	pts, err := Prometheus{URL: srv.URL}.Range(context.Background(), "node_load1", end.Add(-time.Minute), end, time.Minute)
	if err != nil || len(pts) != 2 || pts[1].Value != 2.25 || !pts[1].Time.Equal(end) {
		t.Fatalf("got %v, %v", pts, err)
	}
}

func TestPrometheusNoSeries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	defer srv.Close()
	if pts, err := (Prometheus{URL: srv.URL}).Range(context.Background(), "x", time.Now(), time.Now(), time.Minute); err != nil || pts != nil {
		t.Fatalf("got %v, %v", pts, err)
	}
}
