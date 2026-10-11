package host

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shengyuan-lu/fieldmedic/jsonhttp"
)

type Container struct {
	ID       string    `json:"id,omitempty"`
	Name     string    `json:"name"`
	Image    string    `json:"image"`
	State    string    `json:"state"`  // running, restarting, exited, ...
	Health   string    `json:"health"` // healthy, unhealthy, starting, or empty without a health check
	ExitCode int       `json:"exit_code"`
	Restarts int       `json:"restarts"`
	Started  time.Time `json:"started"`
}

// Problem says what is wrong with the container, or "" if nothing is. An exit
// with code 0 is a finished job, not a problem.
func (c Container) Problem() string {
	switch {
	case c.Health == "unhealthy":
		return "unhealthy"
	case c.State == "restarting":
		return "restarting"
	case c.State == "exited" && c.ExitCode != 0:
		return fmt.Sprintf("exited with code %d", c.ExitCode)
	case c.State == "dead":
		return "dead"
	}
	return ""
}

// Docker talks to the Docker Engine API through a socket proxy that allows only
// these calls, never the raw socket, which is root on the host.
type Docker struct {
	URL string // e.g. http://fieldmedic-docker-proxy:2375
}

// List returns every container, running or not, from one API call: enough for a
// health check that runs every second. Restarts and Started need Details.
func (c Docker) List(ctx context.Context) ([]Container, error) {
	var list []struct {
		ID     string `json:"Id"`
		Names  []string
		Image  string
		State  string
		Status string // "Up 2 hours (unhealthy)", "Exited (1) 3 minutes ago", ...
	}
	if err := jsonhttp.Call(ctx, http.MethodGet, c.URL+"/containers/json?all=1", nil, &list); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(list))
	for _, l := range list {
		ct := Container{ID: l.ID, Image: l.Image, State: l.State, Health: healthOf(l.Status)}
		if len(l.Names) > 0 {
			ct.Name = strings.TrimPrefix(l.Names[0], "/")
		}
		if m := exitCode.FindStringSubmatch(l.Status); m != nil {
			ct.ExitCode, _ = strconv.Atoi(m[1])
		}
		out = append(out, ct)
	}
	return out, nil
}

var exitCode = regexp.MustCompile(`^Exited \((\d+)\)`)

func healthOf(status string) string {
	for _, h := range []string{"unhealthy", "healthy", "health: starting"} {
		if strings.Contains(status, "("+h+")") {
			return strings.TrimPrefix(h, "health: ")
		}
	}
	return ""
}

// Details is List plus each container's restart count and start time, one more
// call per container.
func (c Docker) Details(ctx context.Context) ([]Container, error) {
	var ids []struct{ ID string }
	if err := jsonhttp.Call(ctx, http.MethodGet, c.URL+"/containers/json?all=1", nil, &ids); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(ids))
	for _, s := range ids {
		var in struct {
			Name         string
			RestartCount int
			Config       struct{ Image string }
			State        struct {
				Status    string
				ExitCode  int
				StartedAt time.Time
				Health    *struct{ Status string }
			}
		}
		if err := jsonhttp.Call(ctx, http.MethodGet, c.URL+"/containers/"+s.ID+"/json", nil, &in); err != nil {
			continue // removed since the list
		}
		ct := Container{
			Name: strings.TrimPrefix(in.Name, "/"), Image: in.Config.Image, State: in.State.Status,
			ExitCode: in.State.ExitCode, Restarts: in.RestartCount, Started: in.State.StartedAt,
		}
		if in.State.Health != nil {
			ct.Health = in.State.Health.Status
		}
		out = append(out, ct)
	}
	return out, nil
}

// Logs returns the last n lines a container wrote to stdout and stderr.
func (c Docker) Logs(ctx context.Context, name string, n int) ([]string, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(n)}}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/containers/"+url.PathEscape(name)+"/logs?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("logs %s: %s: %s", name, resp.Status, bytes.TrimSpace(msg))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	text := string(demux(raw))
	return strings.Split(strings.TrimRight(text, "\n"), "\n"), nil
}

type ContainerStats struct {
	Name               string
	CPUPct             float64 // of one core
	MemBytes, MemLimit uint64
}

// Stats measures each running container's CPU and memory, all at once: Docker
// takes about a second per container to measure CPU.
func (c Docker) Stats(ctx context.Context) ([]ContainerStats, error) {
	list, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	var running []string
	for _, ct := range list {
		if ct.State == "running" {
			running = append(running, ct.Name)
		}
	}
	out := make([]ContainerStats, len(running))
	errs := make([]error, len(running))
	var wg sync.WaitGroup
	for i, name := range running {
		wg.Go(func() { out[i], errs[i] = c.stats(ctx, name) })
	}
	wg.Wait()
	var ok []ContainerStats
	for i, s := range out {
		if errs[i] == nil {
			ok = append(ok, s)
		}
	}
	if len(ok) == 0 && len(running) > 0 {
		return nil, errors.Join(errs...)
	}
	return ok, nil
}

func (c Docker) stats(ctx context.Context, name string) (ContainerStats, error) {
	type cpu struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs  int    `json:"online_cpus"`
	}
	var s struct {
		CPU    cpu `json:"cpu_stats"`
		PreCPU cpu `json:"precpu_stats"`
		Memory struct {
			Usage uint64            `json:"usage"`
			Limit uint64            `json:"limit"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
	}
	if err := jsonhttp.Call(ctx, http.MethodGet, c.URL+"/containers/"+url.PathEscape(name)+"/stats?stream=false", nil, &s); err != nil {
		return ContainerStats{}, err
	}
	out := ContainerStats{Name: name, MemLimit: s.Memory.Limit}
	// Page cache the kernel can drop doesn't count, as in docker stats.
	out.MemBytes = s.Memory.Usage - min(s.Memory.Usage, s.Memory.Stats["inactive_file"])
	dCPU := float64(s.CPU.CPUUsage.TotalUsage) - float64(s.PreCPU.CPUUsage.TotalUsage)
	dSys := float64(s.CPU.SystemUsage) - float64(s.PreCPU.SystemUsage)
	if dCPU > 0 && dSys > 0 {
		out.CPUPct = dCPU / dSys * float64(max(1, s.CPU.OnlineCPUs)) * 100
	}
	return out, nil
}

func (c Docker) Restart(ctx context.Context, name string) error {
	return jsonhttp.Call(ctx, http.MethodPost, c.URL+"/containers/"+url.PathEscape(name)+"/restart?t=10", nil, nil)
}

// demux strips the 8-byte frame headers Docker puts on the logs of a container
// without a TTY: stream (1 byte), padding (3), length (4, big endian). Output
// that doesn't start with a valid header came from a TTY and is returned as is.
func demux(b []byte) []byte {
	var out []byte
	for len(b) > 0 {
		if len(b) < 8 || b[0] > 2 || b[1] != 0 || b[2] != 0 || b[3] != 0 {
			return append(out, b...)
		}
		n := int(binary.BigEndian.Uint32(b[4:8]))
		b = b[8:]
		n = min(n, len(b))
		out = append(out, b[:n]...)
		b = b[n:]
	}
	return out
}
