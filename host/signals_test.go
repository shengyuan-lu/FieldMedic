package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePressure(t *testing.T) {
	p, err := parsePressure("io", strings.NewReader("some avg10=12.50 avg60=3.00 avg300=1.00 total=99\nfull avg10=4.00 avg60=1.00 avg300=0.50 total=9\n"))
	if err != nil || p.Some != [3]float64{12.5, 3, 1} || p.Full != [3]float64{4, 1, 0.5} {
		t.Fatalf("got %+v, %v", p, err)
	}
}

func TestParseKmsg(t *testing.T) {
	boot := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	l, ok := parseKmsg("3,1200,5000000,-;Out of memory: Killed process 812 (java)\n SUBSYSTEM=mem\n", boot)
	if !ok || l.Level != 3 || l.Text != "Out of memory: Killed process 812 (java)" || !l.Time.Equal(boot.Add(5*time.Second)) {
		t.Fatalf("got %+v", l)
	}
	if _, ok := parseKmsg("garbage", boot); ok {
		t.Fatal("parsed garbage")
	}
}

func TestParseTCP(t *testing.T) {
	table := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 7882 1 0 100 0 0 10 0
   1: 050012AC:0016 0B00A8C0:D431 01 00000000:00000000 02:000004D1 00000000     0        0 9001 2 0 20 4 24 10 -1
`
	got, err := parseTCP(strings.NewReader(table), map[string]owner{"7882": {800, "sshd"}})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got[0] != (Conn{Local: "0.0.0.0:22", Remote: "0.0.0.0:0", State: "LISTEN", PID: 800, Name: "sshd"}) {
		t.Errorf("listener %+v", got[0])
	}
	if got[1].Local != "172.18.0.5:22" || got[1].Remote != "192.168.0.11:54321" || got[1].State != "ESTABLISHED" || got[1].PID != 0 {
		t.Errorf("connection %+v", got[1])
	}
	if a, err := parseAddr("00000000000000000000000001000000:0050"); err != nil || a != "[::1]:80" {
		t.Errorf("ipv6: %q %v", a, err)
	}
}

func TestDiskActivity(t *testing.T) {
	stats, err := parseDiskstats(strings.NewReader(" 252 0 vda 100 0 800 50 200 0 1600 150 0 300 400 0 0 0 0\n"))
	b := stats["vda"]
	if err != nil || b != (diskCounters{reads: 100, readSectors: 800, readMs: 50, writes: 200, writeSectors: 1600, writeMs: 150, busyMs: 300}) {
		t.Fatalf("got %+v, %v", stats, err)
	}
	a := diskCounters{reads: 110, readSectors: 880, readMs: 60, writes: 230, writeSectors: 2080, writeMs: 270, busyMs: 800}
	got := diskActivity("vda", b, a, time.Second)
	want := DiskActivity{Device: "vda", UtilPct: 50, ReadsPerSec: 10, WritesPerSec: 30, ReadBytesPerSec: 80 * 512, WriteBytesPerSec: 480 * 512, AwaitMs: 130.0 / 40}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestScheduledJobs(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string, mode os.FileMode) {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), mode)
	}
	write("etc/crontab", "SHELL=/bin/bash\n# comment\n17 * * * * root cd / && run-parts /etc/cron.hourly\n", 0o644)
	write("etc/cron.d/backup", "@daily backup /usr/local/bin/backup --all\n", 0o644)
	write("etc/cron.d/secret", "* * * * * root curl -u admin:pw x\n", 0o600) // not every user's to read
	write("usr/lib/systemd/system/logrotate.timer", "[Timer]\nOnCalendar=daily\nAccuracySec=1h\n", 0o644)
	write("usr/lib/systemd/system/fstrim.timer", "[Timer]\nOnCalendar=weekly\n", 0o644) // not enabled
	write("etc/systemd/system/timers.target.wants/logrotate.timer", "", 0o644)
	write("var/lib/systemd/timers/stamp-logrotate.timer", "", 0o644)

	jobs, err := (&Live{Root: root}).ScheduledJobs()
	if err != nil || len(jobs) != 3 {
		t.Fatalf("got %+v, %v", jobs, err)
	}
	if j := jobs[0]; j.Schedule != "17 * * * *" || j.Command != "cd / && run-parts /etc/cron.hourly" {
		t.Errorf("crontab %+v", j)
	}
	if j := jobs[1]; j.Schedule != "@daily" || j.Command != "/usr/local/bin/backup --all" {
		t.Errorf("cron.d %+v", j)
	}
	if j := jobs[2]; j.Source != "logrotate.timer" || j.Schedule != "OnCalendar=daily" || j.Command != "logrotate.service" || j.LastRun.IsZero() {
		t.Errorf("timer %+v", j)
	}
}
