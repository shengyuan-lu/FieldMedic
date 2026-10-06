package faults

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/shengyuan-lu/fieldmedic/checks"
	"github.com/shengyuan-lu/fieldmedic/host"
)

// Clutter fills the disk the way a real one fills: a log an app still writes, its
// rotations, a core dump, and the app's database, which it can't lose. Removing
// the open log frees nothing until its writer stops.
type Clutter struct {
	Dir       string
	TargetPct float64
	Self      string // the fieldmedic binary, run as "fieldmedic fault log PATH"

	writer *Process
}

const (
	clutterApp = "shop"
	liveLog    = "logs/app.log"
)

var clutterFiles = []struct {
	path  string
	share float64 // of the space to fill
	head  string  // what the file starts with
}{
	{liveLog, .35, ""},
	{"logs/app.log.1", .20, "2026-10-04T03:12:09Z INFO GET /api/orders 200 14ms\n"},
	{"logs/app.log.2", .15, "2026-10-03T02:57:41Z INFO GET /api/orders 200 9ms\n"},
	{"crash/core.4242", .15, "\x7fELF"},
	{"data/orders.db", .15, "SQLite format 3\x00"},
}

func (*Clutter) Name() string { return "clutter" }

func (c *Clutter) Description() string {
	return fmt.Sprintf("Fill the disk to %.0f%% with an app's logs, a core dump and its database", c.TargetPct)
}

func (c *Clutter) root() string { return filepath.Join(c.Dir, clutterApp) }

func (c *Clutter) Start() error {
	if err := c.Stop(); err != nil {
		return err
	}
	info, err := host.ReadDisk(c.Dir)
	if err != nil {
		return err
	}
	need := bytesToReach(info.UsedBytes, info.UsedBytes+info.AvailBytes, c.TargetPct)
	for _, f := range clutterFiles {
		if err := fill(filepath.Join(c.root(), f.path), int64(float64(need)*f.share), f.head); err != nil {
			return errors.Join(err, c.Stop())
		}
	}
	c.writer = &Process{name: "log", Command: []string{c.Self, "fault", "log", filepath.Join(c.root(), liveLog)}}
	if err := c.writer.Start(); err != nil {
		return errors.Join(err, c.Stop())
	}
	return nil
}

func fill(path string, size int64, head string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := allocate(f, size); err != nil {
		return err
	}
	_, err = f.WriteAt([]byte(head), 0)
	return err
}

// Active is true while the clutter is there and the disk is still over its alert
// limit; the agent may have freed enough.
func (c *Clutter) Active() bool {
	if _, err := os.Stat(c.root()); err != nil {
		return false
	}
	info, err := host.ReadDisk(c.Dir)
	return err == nil && info.UsedPct() >= checks.Thresholds["disk"][0].Max
}

func (c *Clutter) Stop() error {
	var err error
	if c.writer != nil {
		err = c.writer.Stop()
		c.writer = nil
	}
	if rmErr := os.RemoveAll(c.root()); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		err = errors.Join(err, rmErr)
	}
	return err
}

// WriteLog appends a request line to path every second until ctx ends.
func WriteLog(ctx context.Context, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		fmt.Fprintf(f, "%s INFO GET /api/orders 200 %dms\n", time.Now().UTC().Format(time.RFC3339), 5+rand.IntN(40))
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
