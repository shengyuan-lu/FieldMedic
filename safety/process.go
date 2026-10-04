package safety

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
)

// ownProcess accepts a PID only if FieldMedic itself could signal it: same
// unprivileged user, and not FieldMedic or init. Signal 0 asks the kernel that
// question without sending anything.
func ownProcess(s string) (int, error) {
	pid, err := strconv.Atoi(s)
	if err != nil || pid <= 1 {
		return 0, fmt.Errorf("%s: not a process ID FieldMedic may stop", s)
	}
	if pid == os.Getpid() {
		return 0, errors.New("FieldMedic won't stop itself")
	}
	switch err := syscall.Kill(pid, 0); {
	case errors.Is(err, syscall.ESRCH):
		return 0, fmt.Errorf("process %d doesn't exist", pid)
	case errors.Is(err, syscall.EPERM):
		return 0, fmt.Errorf("process %d belongs to another user", pid)
	case err != nil:
		return 0, err
	}
	return pid, nil
}
