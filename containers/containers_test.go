package containers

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
func engine(t *testing.T) (Client, *[]string) {
	var restarted []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Error("list without all=1")
		}
		w.Write([]byte(`[{"Id":"a1"},{"Id":"b2"},{"Id":"gone"},{"Id":"c3"}]`))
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
	mux.HandleFunc("POST /containers/{name}/restart", func(w http.ResponseWriter, r *http.Request) {
		restarted = append(restarted, r.PathValue("name"))
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return Client{URL: srv.URL}, &restarted
}

func TestList(t *testing.T) {
	c, _ := engine(t)
	list, err := c.List(context.Background())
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
