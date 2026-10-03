package checks

import (
	"context"
	"fmt"
	"syscall"
)

type Disk struct{ Path string }

func (d Disk) Name() string { return "disk" }

func (d Disk) Run(context.Context) (Result, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(d.Path, &st); err != nil {
		return Result{}, err
	}
	used := st.Blocks - st.Bfree
	pct := float64(used) / float64(used+st.Bavail) * 100
	return Result{
		Summary: fmt.Sprintf("%s %.1f%% used", d.Path, pct),
		Data:    map[string]any{"path": d.Path, "used_pct": pct},
	}, nil
}
