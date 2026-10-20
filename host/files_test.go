package host

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseIO(t *testing.T) {
	r, w, err := parseIO(strings.NewReader("rchar: 99\nwchar: 98\nread_bytes: 4096\nwrite_bytes: 8192\ncancelled_write_bytes: 0\n"))
	if err != nil || r != 4096 || w != 8192 {
		t.Fatalf("got %d %d %v", r, w, err)
	}
	if _, _, err := parseIO(strings.NewReader("rchar: 1\n")); err == nil {
		t.Fatal("want error without the counters")
	}
}

// A process keeps a file open after it is deleted; OpenFiles must still see it and its size.
func TestOpenFilesFindsDeletedFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	path := filepath.Join(t.TempDir(), "held.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Write(make([]byte, 5000))
	child := exec.Command("sleep", "30")
	child.ExtraFiles = []*os.File{f}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	f.Close()
	os.Remove(path)

	files, err := (&Live{}).OpenFiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range files {
		if o.PID == child.Process.Pid && o.Path == path {
			if !o.Deleted || o.Size != 5000 || o.Name != "sleep" {
				t.Fatalf("got %+v", o)
			}
			return
		}
	}
	t.Fatalf("held.log not found among %d open files", len(files))
}

func TestProcessIOSeesOtherProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	list, err := (&Live{}).ProcessIO(context.Background())
	if errors.Is(err, errNoAccounting) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.PID == child.Process.Pid && p.Name == "sleep" {
			return
		}
	}
	t.Fatalf("child %d not among %d processes", child.Process.Pid, len(list))
}

func TestProcessTrend(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	child := exec.Command("sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	pts, err := (&Live{}).ProcessTrend(context.Background(), child.Process.Pid, 3, 50*time.Millisecond)
	if err != nil || len(pts) != 3 || pts[2].Seconds <= 0 || pts[2].RSSBytes == 0 {
		t.Fatalf("got %+v, %v", pts, err)
	}
	if _, err := (&Live{}).ProcessTrend(context.Background(), 1<<30, 3, time.Millisecond); err == nil {
		t.Fatal("want error for a missing process")
	}
}
