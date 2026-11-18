package safety

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// protected are the processes FieldMedic must never stop, whoever owns them: losing
// any of them takes down the host, SSH access, or Docker and the agent with it.
// Names are /proc/PID/comm, which the kernel cuts to 15 characters, so most match by prefix.
var protected = []string{"systemd", "sshd", "dockerd", "containerd", "docker-proxy"}

func Protected(name string) bool {
	for _, p := range protected {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// Login is a process holding someone's SSH or console session.
func Login(name string) bool { return strings.HasPrefix(name, "sshd") || name == "login" }

// inLogin returns the login above pid, or "": what someone started is theirs to stop.
func inLogin(pid int) string {
	for range 64 { // a PID reused mid-walk could loop
		stat, _ := os.ReadFile(fmt.Sprintf("%s/%d/stat", proc, pid))
		f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:])) // state, ppid, ...
		if len(f) < 2 {
			return ""
		}
		if pid, _ = strconv.Atoi(f[1]); pid <= 1 {
			return ""
		}
		comm, _ := os.ReadFile(fmt.Sprintf("%s/%d/comm", proc, pid))
		if name := strings.TrimSpace(string(comm)); Login(name) {
			return name
		}
	}
	return ""
}

// parsePID accepts any process ID but init's.
func parsePID(s string) (int, error) {
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 1 {
		return 0, broke(RulePID, fmt.Errorf("%s: not a process ID FieldMedic may stop", s))
	}
	return pid, nil
}

// killable accepts a running process unless it is FieldMedic itself or protected,
// and returns its name.
// The model decides whether stopping it is the right repair; this only rules out the
// ones that would take the machine down.
func killable(pid int) (name string, err error) {
	if pid == os.Getpid() {
		return "", errors.New("FieldMedic won't stop itself")
	}
	comm, err := os.ReadFile(fmt.Sprintf("%s/%d/comm", proc, pid))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("process %d doesn't exist", pid)
	}
	if err != nil {
		return "", err
	}
	if name = strings.TrimSpace(string(comm)); Protected(name) {
		return "", fmt.Errorf("process %d (%s) is protected", pid, name)
	}
	return name, nil
}

var containerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// restartable accepts a container name unless it is one of FieldMedic's own:
// restarting the agent would cut the repair short, and the rest are its tooling.
func restartable(name string) (string, error) {
	if !containerName.MatchString(name) {
		return "", fmt.Errorf("%q: not a container name", name)
	}
	if strings.HasPrefix(name, "fieldmedic") {
		return "", fmt.Errorf("container %s is protected", name)
	}
	return name, nil
}

var containerID = regexp.MustCompile(`[0-9a-f]{64}`)

// proc is where process information is; tests point it at fixtures.
var proc = "/proc"

// injector is the container whose processes are the faults it injects, so
// stopping them is the point, unlike FieldMedic's other containers.
const injector = "fieldmedic-injector"

// notOurs refuses a process in one of FieldMedic's own containers, such as the
// proxy serving the dashboard, as restartable refuses the container. A process
// outside any container, or with no Docker access to check, passes; one whose
// container can't be looked up doesn't.
func (p Policy) notOurs(pid int) error {
	if p.Containers == nil {
		return nil
	}
	cg, err := os.ReadFile(fmt.Sprintf("%s/%d/cgroup", proc, pid))
	id := containerID.Find(cg)
	if err != nil || id == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := p.Containers.List(ctx)
	if err != nil {
		return fmt.Errorf("process %d runs in a container FieldMedic can't look up: %w", pid, err)
	}
	for _, c := range list {
		if c.ID == string(id) && c.Name != injector {
			if _, err := restartable(c.Name); err != nil {
				return fmt.Errorf("process %d runs in FieldMedic's %s container", pid, c.Name)
			}
		}
	}
	return nil
}
