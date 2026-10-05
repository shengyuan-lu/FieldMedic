package host

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func frame(stream byte, s string) []byte {
	h := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

// engine fakes the Docker Engine API with three containers.
func engine(t *testing.T) (Docker, *[]string) {
	var restarted []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Error("list without all=1")
		}
		w.Write([]byte(`[
			{"Id":"a1","Names":["/web"],"Image":"nginx:1","State":"running","Status":"Up 2 hours (unhealthy)"},
			{"Id":"b2","Names":["/worker"],"Image":"app:2","State":"restarting","Status":"Restarting (1) 5 seconds ago"},
			{"Id":"gone","Names":["/gone"],"Image":"x","State":"exited","Status":"Exited (137) 1 minute ago"},
			{"Id":"c3","Names":["/backup"],"Image":"restic","State":"exited","Status":"Exited (0) 2 hours ago"}]`))
	})
	mux.HandleFunc("GET /containers/a1/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Name":"/web","RestartCount":0,"Config":{"Image":"nginx:1"},"State":{"Status":"running","ExitCode":0,"StartedAt":"2026-10-03T12:00:00Z","Health":{"Status":"unhealthy"}}}`))
	})
	mux.HandleFunc("GET /containers/b2/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Name":"/worker","RestartCount":7,"Config":{"Image":"app:2"},"State":{"Status":"restarting","ExitCode":1,"StartedAt":"2026-10-03T12:00:00Z"}}`))
	})
	mux.HandleFunc("GET /containers/c3/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Name":"/backup","Config":{"Image":"restic"},"State":{"Status":"exited","ExitCode":0,"StartedAt":"2026-10-03T12:00:00Z"}}`))
	})
	mux.HandleFunc("GET /containers/gone/json", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no such container", http.StatusNotFound)
	})
	mux.HandleFunc("GET /containers/web/logs", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("tail") != "2" || q.Get("stdout") != "1" || q.Get("stderr") != "1" {
			t.Errorf("logs query %v", q)
		}
		w.Write(append(frame(1, "GET / 200\n"), frame(2, "upstream timed out\n")...))
	})
	mux.HandleFunc("GET /containers/web/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":3000},"system_cpu_usage":20000,"online_cpus":2},
			"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":10000},
			"memory_stats":{"usage":500,"limit":1000,"stats":{"inactive_file":100}}}`))
	})
	mux.HandleFunc("POST /containers/{name}/restart", func(w http.ResponseWriter, r *http.Request) {
		restarted = append(restarted, r.PathValue("name"))
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return Docker{URL: srv.URL}, &restarted
}

func TestListUsesOneCall(t *testing.T) {
	c, _ := engine(t)
	list, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("got %+v", list)
	}
	want := []string{"web unhealthy", "worker restarting", "gone exited with code 137", "backup "}
	for i, ct := range list {
		if got := ct.Name + " " + ct.Problem(); got != want[i] {
			t.Errorf("%d: %q, want %q", i, got, want[i])
		}
	}
	if list[0].Health != "unhealthy" || list[0].Image != "nginx:1" || list[3].ExitCode != 0 {
		t.Errorf("parsed %+v", list)
	}
}

func TestHealthOf(t *testing.T) {
	for status, want := range map[string]string{
		"Up 2 hours (healthy)": "healthy", "Up 1 second (health: starting)": "starting",
		"Up 3 days (unhealthy)": "unhealthy", "Up 3 days": "", "Exited (0) 1 hour ago": "",
	} {
		if got := healthOf(status); got != want {
			t.Errorf("%q: %q, want %q", status, got, want)
		}
	}
}

func TestDetails(t *testing.T) {
	c, _ := engine(t)
	list, err := c.Details(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("got %+v", list)
	}
	web, worker, backup := list[0], list[1], list[2]
	if web.Name != "web" || web.Image != "nginx:1" || web.Health != "unhealthy" || web.Problem() != "unhealthy" {
		t.Errorf("web %+v", web)
	}
	if worker.Restarts != 7 || worker.Health != "" || worker.Problem() != "restarting" {
		t.Errorf("worker %+v", worker)
	}
	if backup.Problem() != "" {
		t.Errorf("a clean exit is not a problem: %+v", backup)
	}
}

func TestProblem(t *testing.T) {
	for c, want := range map[Container]string{
		{State: "running", Health: "healthy"}:    "",
		{State: "running"}:                       "",
		{State: "exited", ExitCode: 137}:         "exited with code 137",
		{State: "dead"}:                          "dead",
		{State: "running", Health: "starting"}:   "",
		{State: "restarting", Health: "healthy"}: "restarting",
	} {
		if got := c.Problem(); got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
}

func TestLogsAndRestart(t *testing.T) {
	c, restarted := engine(t)
	lines, err := c.Logs(context.Background(), "web", 2)
	if err != nil || !slices.Equal(lines, []string{"GET / 200", "upstream timed out"}) {
		t.Fatalf("logs %q, %v", lines, err)
	}
	if _, err := c.Logs(context.Background(), "nope", 2); err == nil {
		t.Fatal("want error for an unknown container")
	}
	if err := c.Restart(context.Background(), "worker"); err != nil || !slices.Equal(*restarted, []string{"worker"}) {
		t.Fatalf("restart %v, %v", *restarted, err)
	}
}

func TestDemux(t *testing.T) {
	if got := string(demux([]byte("plain tty output\n"))); got != "plain tty output\n" {
		t.Errorf("tty: %q", got)
	}
	short := frame(1, "hello world")[:12] // length says 11, only 4 bytes follow
	if got := string(demux(short)); got != "hell" {
		t.Errorf("truncated frame: %q", got)
	}
	if got := string(demux(nil)); got != "" {
		t.Errorf("empty: %q", got)
	}
}

// Only running containers are measured: CPU is the share of the host's CPU
// time, times its cores; memory leaves out page cache the kernel can drop.
func TestStats(t *testing.T) {
	d, _ := engine(t)
	got, err := d.Stats(context.Background())
	if err != nil || len(got) != 1 || got[0].Name != "web" || got[0].CPUPct != 40 || got[0].MemBytes != 400 || got[0].MemLimit != 1000 {
		t.Fatalf("got %+v, %v", got, err)
	}
}
