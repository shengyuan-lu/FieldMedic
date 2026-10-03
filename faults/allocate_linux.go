package faults

import (
	"os"
	"syscall"
)

// allocate reserves real blocks; a sparse file would not consume disk space.
func allocate(f *os.File, size int64) error {
	return syscall.Fallocate(int(f.Fd()), 0, 0, size)
}
