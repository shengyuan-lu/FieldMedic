package safety

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// protected are the processes FieldMedic must never stop, whoever owns them: losing
// any of them takes down the host, SSH access, or Docker and the agent with it.
// Names are /proc/PID/comm, which the kernel cuts to 15 characters, so most match by prefix.
var protected = []string{"systemd", "sshd", "dockerd", "containerd", "docker-proxy"}

// Protected reports whether a process with this name is off limits.
func Protected(name string) bool {
	for _, p := range protected {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// killable accepts a PID unless it is init, FieldMedic itself, or a protected process.
// The model decides whether stopping it is the right repair; this only rules out the
// ones that would take the machine down.
func killable(s string) (int, error) {
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 1 {
		return 0, fmt.Errorf("%s: not a process ID FieldMedic may stop", s)
	}
	if pid == os.Getpid() {
		return 0, errors.New("FieldMedic won't stop itself")
	}
	comm, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("process %d doesn't exist", pid)
	}
	if err != nil {
		return 0, err
	}
	if name := strings.TrimSpace(string(comm)); Protected(name) {
		return 0, fmt.Errorf("process %d (%s) is protected", pid, name)
	}
	return pid, nil
}
