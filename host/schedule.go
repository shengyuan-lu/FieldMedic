package host

import (
	"bufio"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Where the host keeps cron jobs and systemd timers. Enabled timers are linked
// from timers.target.wants; /etc overrides /usr/lib.
var (
	cronFiles  = []string{"/etc/crontab"}
	cronDirs   = []string{"/etc/cron.d"}
	unitDirs   = []string{"/etc/systemd/system", "/usr/lib/systemd/system"}
	timerStamp = "/var/lib/systemd/timers/stamp-"
)

const maxConfig = 64 << 10 // bytes of one cron or unit file read

func (l *Live) ScheduledJobs() ([]Job, error) {
	root, _, err := l.open("/")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	fsys := root.FS()
	read := func(p string) (string, error) {
		rel := strings.TrimPrefix(p, "/")
		info, err := fs.Stat(fsys, rel)
		if err != nil {
			return "", err
		}
		if err := public(p, info); err != nil {
			return "", err
		}
		f, err := fsys.Open(rel)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxConfig))
		return string(b), err
	}

	var jobs []Job
	files := slices.Clone(cronFiles)
	for _, dir := range cronDirs {
		entries, _ := fs.ReadDir(fsys, strings.TrimPrefix(dir, "/"))
		for _, e := range entries {
			files = append(files, path.Join(dir, e.Name()))
		}
	}
	for _, p := range files {
		if text, err := read(p); err == nil {
			jobs = append(jobs, parseCron(p, text)...)
		}
	}

	seen := map[string]bool{}
	for _, dir := range unitDirs {
		wants, _ := fs.ReadDir(fsys, strings.TrimPrefix(dir+"/timers.target.wants", "/"))
		for _, w := range wants {
			name := w.Name()
			if seen[name] || !strings.HasSuffix(name, ".timer") {
				continue
			}
			seen[name] = true
			for _, d := range unitDirs {
				if text, err := read(path.Join(d, name)); err == nil {
					j := parseTimer(name, text)
					if info, err := fs.Stat(fsys, strings.TrimPrefix(timerStamp+name, "/")); err == nil {
						j.LastRun = info.ModTime()
					}
					jobs = append(jobs, j)
					break
				}
			}
		}
	}
	return jobs, nil
}

// parseCron reads a system crontab: "m h dom mon dow user command" or
// "@daily user command", skipping comments and variable settings.
func parseCron(source, text string) []Job {
	var out []Job
	s := bufio.NewScanner(strings.NewReader(text))
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Fields(line)
		n := 5 // schedule fields
		if strings.HasPrefix(f[0], "@") {
			n = 1
		} else if strings.Contains(f[0], "=") {
			continue // MAILTO=root and the like
		}
		if len(f) < n+2 {
			continue
		}
		out = append(out, Job{Source: source, Schedule: strings.Join(f[:n], " "), Command: strings.Join(f[n+1:], " ")})
	}
	return out
}

// parseTimer reads the schedule and the unit a systemd timer starts.
func parseTimer(name, text string) Job {
	j := Job{Source: name, Command: strings.TrimSuffix(name, ".timer") + ".service"}
	var when []string
	s := bufio.NewScanner(strings.NewReader(text))
	for s.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
		switch {
		case !ok:
		case k == "Unit":
			j.Command = v
		case strings.HasPrefix(k, "On"):
			when = append(when, k+"="+v)
		}
	}
	j.Schedule = strings.Join(when, " ")
	return j
}
