package sysinfo

import (
	"strings"
	"testing"
)

func TestParseLoadavg(t *testing.T) {
	l, err := parseLoadavg("2.00 0.19 0.10 1/295 312299\n")
	if err != nil || l.Load1 != 2 || l.Load15 != 0.1 {
		t.Fatalf("got %+v, %v", l, err)
	}
	l.CPUs = 4
	if l.PerCPUPct() != 50 {
		t.Fatalf("per-CPU = %.1f", l.PerCPUPct())
	}
	if _, err := parseLoadavg("junk"); err == nil {
		t.Fatal("want error")
	}
}

func TestParseVmstat(t *testing.T) {
	n, err := parseVmstat(strings.NewReader("pgfault 9\noom_kill 3\n"), "oom_kill")
	if err != nil || n != 3 {
		t.Fatalf("got %d, %v", n, err)
	}
	if _, err := parseVmstat(strings.NewReader("pgfault 9\n"), "oom_kill"); err == nil {
		t.Fatal("want error for a missing key")
	}
}

func TestParseFilesystems(t *testing.T) {
	fs, err := parseFilesystems(strings.NewReader(`/dev/vda1 / xfs rw 0 0
proc /proc proc rw 0 0
/dev/vda1 / xfs rw 0 0
/dev/vdb /data ext4 rw 0 0
`))
	if err != nil || len(fs) != 2 || fs[0].Path != "/" || fs[1] != (Filesystem{"/dev/vdb", "/data", "ext4"}) {
		t.Fatalf("got %+v, %v", fs, err)
	}
}
