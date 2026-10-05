package safety

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// niceOf reads a process's nice value from /proc/PID/stat (field 19).
func niceOf(pid int) (int, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, fmt.Errorf("process %d doesn't exist", pid)
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]) // f[0] is field 3
	if len(f) < 17 {
		return 0, fmt.Errorf("process %d: unexpected stat", pid)
	}
	return strconv.Atoi(f[16])
}

// ioniceIdle puts a process in the idle I/O class: it gets the disk only when no
// one else wants it.
func ioniceIdle(pid int) error {
	const whoProcess, classIdle, classShift = 1, 3, 13
	_, _, errno := syscall.Syscall(syscall.SYS_IOPRIO_SET, whoProcess, uintptr(pid), classIdle<<classShift)
	if errno != 0 {
		return errno
	}
	return nil
}
