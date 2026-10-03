//go:build !linux

package faults

import (
	"errors"
	"os"
)

func allocate(*os.File, int64) error {
	return errors.New("disk fill needs fallocate (linux only)")
}
