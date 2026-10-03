package sysinfo

import (
	"strings"
	"testing"
)

func TestParseMeminfo(t *testing.T) {
	m, err := parseMeminfo(strings.NewReader("MemTotal:       2000 kB\nMemFree:         100 kB\nMemAvailable:    500 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalBytes != 2000*1024 || m.AvailableBytes != 500*1024 || m.UsedPct() != 75 {
		t.Fatalf("got %+v (%.1f%%)", m, m.UsedPct())
	}
	if _, err := parseMeminfo(strings.NewReader("junk\n")); err == nil {
		t.Fatal("want error without MemTotal")
	}
}

func TestParseCPUStat(t *testing.T) {
	c, err := parseCPUStat(strings.NewReader("cpu  10 0 10 70 10 0 0 0 0 0\ncpu0 10 0 10 70 10 0 0 0 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.total != 100 || c.busy != 20 {
		t.Fatalf("got %+v", c)
	}
	if _, err := parseCPUStat(strings.NewReader("intr 1 2 3\n")); err == nil {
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
