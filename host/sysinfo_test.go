package host

import (
	"os"
	"strings"
	"testing"
)

func TestParseMeminfo(t *testing.T) {
	m, err := parseMeminfo(strings.NewReader("MemTotal:       2000 kB\nMemFree:         100 kB\nMemAvailable:    500 kB\nSwapTotal:      1000 kB\nSwapFree:        250 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalBytes != 2000*1024 || m.AvailableBytes != 500*1024 || m.UsedPct() != 75 || m.SwapUsedPct() != 75 {
		t.Fatalf("got %+v (%.1f%%)", m, m.UsedPct())
	}
	if _, err := parseMeminfo(strings.NewReader("junk\n")); err == nil {
		t.Fatal("want error without MemTotal")
	}
}

func TestParseCPUStat(t *testing.T) {
	a, _, err := parseProcStat(strings.NewReader("cpu  10 0 10 70 10 0 0 0 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, q, err := parseProcStat(strings.NewReader("cpu  30 10 20 90 30 5 5 10 0 0\ncpu0 1 1 1 1 1 1 1 1\nintr 5\nprocs_running 3\nprocs_blocked 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	c := b.since(a)
	if q != (RunQueue{Running: 3, Blocked: 1}) || c.User != 30 || c.System != 20 || c.Idle != 20 || c.IOWait != 20 || c.Steal != 10 || c.Busy() != 60 {
		t.Fatalf("got %+v, %+v", c, q)
	}
	if _, _, err := parseProcStat(strings.NewReader("intr 1 2 3\n")); err == nil {
		t.Fatal("want error for non-cpu line")
	}
}

func TestReadDisk(t *testing.T) {
	d, err := ReadDisk("/")
	if err != nil {
		t.Fatal(err)
	}
	if p := d.UsedPct(); p <= 0 || p > 100 {
		t.Fatalf("used = %.1f%%", p)
	}
}

func TestParseStat(t *testing.T) {
	// Field 2 holds spaces and a ")"; utime=7, stime=3, rss=5 pages.
	line := "42 (my (odd) app) S 1 42 42 0 -1 4194560 100 0 0 0 7 3 0 0 20 0 1 0 100 4096 5 18446744073709551615"
	p, err := parseStat(line)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "my (odd) app" || p.PPID != 1 || p.State != "S" || p.Threads != 1 || p.Start != 100 || p.Command != "[my (odd) app]" || p.Ticks != 10 || p.RSS != 5*uint64(os.Getpagesize()) {
		t.Fatalf("got %+v", p)
	}
	if _, err := parseStat("42 broken"); err == nil {
		t.Fatal("want error without a command")
	}
}
