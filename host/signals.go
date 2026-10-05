package host

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// errNoPSI means the kernel keeps no pressure stall information; on CentOS and
// RHEL it is off unless the kernel boots with psi=1.
var errNoPSI = errors.New("this kernel keeps no pressure stall information (boot with psi=1 to turn it on)")

func (*Live) Pressure() ([]Pressure, error) {
	var out []Pressure
	for _, r := range []string{"cpu", "memory", "io"} {
		f, err := os.Open("/proc/pressure/" + r)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errNoPSI
		}
		if err != nil {
			return nil, err
		}
		p, err := parsePressure(r, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// parsePressure reads "some avg10=1.50 avg60=0.80 avg300=0.20 total=123" and the
// same for "full".
func parsePressure(resource string, r io.Reader) (Pressure, error) {
	p := Pressure{Resource: resource}
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 4 {
			continue
		}
		dst := &p.Some
		if f[0] == "full" {
			dst = &p.Full
		}
		for i, kv := range f[1:4] {
			_, v, _ := strings.Cut(kv, "=")
			n, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return p, fmt.Errorf("pressure %s: %w", resource, err)
			}
			dst[i] = n
		}
	}
	return p, s.Err()
}

func (*Live) ProcessTrend(ctx context.Context, pid, n int, every time.Duration) ([]TrendPoint, error) {
	prev, err := readProcess(pid)
	if err != nil {
		return nil, fmt.Errorf("no process %d", pid)
	}
	out := []TrendPoint{{RSSBytes: prev.RSS}}
	start := time.Now()
	for len(out) < n {
		select {
		case <-ctx.Done():
			return out, nil
		case <-time.After(every):
		}
		p, err := readProcess(pid)
		if err != nil || p.Start != prev.Start {
			return out, nil // it exited; what we have still shows the trend
		}
		out = append(out, TrendPoint{
			Seconds:  time.Since(start).Seconds(),
			CPUPct:   float64(p.Ticks-prev.Ticks) / every.Seconds(), // 100 ticks a second, so ticks/s is percent
			RSSBytes: p.RSS,
		})
		prev = p
	}
	return out, nil
}

// kernelLines is how many of the newest kernel messages KernelLog keeps.
const kernelLines = 500

func (*Live) KernelLog() ([]KernelLine, error) {
	f, err := os.OpenFile("/dev/kmsg", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrPermission) {
		return nil, errors.New("reading the kernel log needs CAP_SYSLOG")
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	up, err := Uptime()
	if err != nil {
		return nil, err
	}
	boot := time.Now().Add(-up)
	var out []KernelLine
	buf := make([]byte, 8192)
	for {
		n, err := syscall.Read(int(f.Fd()), buf) // one record per read
		if errors.Is(err, syscall.EPIPE) {
			continue // the record was overwritten while we read; the next one is fine
		}
		if err != nil || n == 0 {
			break // EAGAIN: no more records
		}
		if l, ok := parseKmsg(string(buf[:n]), boot); ok {
			out = append(out, l)
			if len(out) > kernelLines {
				out = out[1:]
			}
		}
	}
	return out, nil
}

// parseKmsg reads one /dev/kmsg record: "6,1234,5678901,-;message\n KEY=value\n",
// where 6 is facility*8+level and 5678901 is microseconds since boot.
func parseKmsg(rec string, boot time.Time) (KernelLine, bool) {
	head, text, ok := strings.Cut(rec, ";")
	if !ok {
		return KernelLine{}, false
	}
	text, _, _ = strings.Cut(text, "\n")
	f := strings.Split(head, ",")
	if len(f) < 3 {
		return KernelLine{}, false
	}
	prio, err1 := strconv.Atoi(f[0])
	us, err2 := strconv.ParseInt(f[2], 10, 64)
	if err1 != nil || err2 != nil {
		return KernelLine{}, false
	}
	return KernelLine{Time: boot.Add(time.Duration(us) * time.Microsecond), Level: prio & 7, Text: text}, true
}
