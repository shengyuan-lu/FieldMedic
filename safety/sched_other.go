//go:build !linux

package safety

import "errors"

var errLinuxOnly = errors.New("renice and ionice need Linux")

func niceOf(int) (int, error) { return 0, errLinuxOnly }
func ioniceIdle(int) error    { return errLinuxOnly }
