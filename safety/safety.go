// Package safety checks commands proposed by the model and runs the allowed ones.
// The model may delete or empty regular files, stop processes or lower their
// priority, and restart containers, all unless protected, and nothing else.
package safety

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// No quotes, globs, redirects or separators, so nothing can smuggle in a second command.
var safeChars = regexp.MustCompile(`^[A-Za-z0-9 ./_+-]+$`)

type Command string

const (
	Remove    Command = "rm"
	Truncate  Command = "truncate"
	Kill      Command = "kill"
	ForceKill Command = "kill -9"
	Renice    Command = "renice"
	Ionice    Command = "ionice"
	Restart   Command = "docker restart"
)

// maxNice is the lowest CPU priority; renice may only lower a process toward it.
const maxNice = 19

type Action struct {
	Cmd       Command
	Path      string // rm and truncate: relative to Policy.Root
	PID       int    // kill, renice, ionice
	Nice      int    // renice
	Container string // docker restart
}

// Restarter restarts containers; host.Docker is one.
type Restarter interface {
	Restart(ctx context.Context, name string) error
}

// Policy is what the agent may do on this machine. Root is where the host's
// filesystem is mounted ("/" outside a container). A nil Containers rules out
// docker restart.
type Policy struct {
	Root       string
	Containers Restarter
}

func (p Policy) Check(command string) (Action, error) {
	if !safeChars.MatchString(command) {
		return Action{}, errors.New("command has disallowed characters")
	}
	f := strings.Fields(command)
	switch {
	case len(f) == 2 && Command(f[0]) == Remove, len(f) == 4 && Command(f[0]) == Truncate && f[1] == "-s" && f[2] == "0":
		path, err := p.regularFile(f[len(f)-1])
		if err != nil {
			return Action{}, err
		}
		return Action{Cmd: Command(f[0]), Path: path}, nil
	case len(f) == 2 && Command(f[0]) == Kill, len(f) == 3 && f[0] == "kill" && f[1] == "-9":
		pid, err := killable(f[len(f)-1])
		if err != nil {
			return Action{}, err
		}
		if len(f) == 3 {
			return Action{Cmd: ForceKill, PID: pid}, nil
		}
		return Action{Cmd: Kill, PID: pid}, nil
	case len(f) == 5 && Command(f[0]) == Renice && f[1] == "-n" && f[3] == "-p":
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 1 || n > maxNice {
			return Action{}, fmt.Errorf("renice: priority %s must be 1 to %d", f[2], maxNice)
		}
		pid, err := killable(f[4])
		if err != nil {
			return Action{}, err
		}
		if cur, err := niceOf(pid); err != nil {
			return Action{}, err
		} else if n <= cur {
			return Action{}, fmt.Errorf("process %d already runs at nice %d; renice may only lower its priority", pid, cur)
		}
		return Action{Cmd: Renice, PID: pid, Nice: n}, nil
	case len(f) == 5 && Command(f[0]) == Ionice && f[1] == "-c" && f[2] == "3" && f[3] == "-p":
		pid, err := killable(f[4])
		if err != nil {
			return Action{}, err
		}
		return Action{Cmd: Ionice, PID: pid}, nil
	case len(f) == 3 && f[0] == "docker" && f[1] == "restart" && p.Containers != nil:
		name, err := restartable(f[2])
		if err != nil {
			return Action{}, err
		}
		return Action{Cmd: Restart, Container: name}, nil
	}
	allowed := `"rm PATH", "truncate -s 0 PATH", "kill PID", "kill -9 PID", "renice -n N -p PID" and "ionice -c 3 -p PID"`
	if p.Containers != nil {
		allowed += ` and "docker restart NAME"`
	}
	return Action{}, errors.New("only " + allowed + " are allowed")
}

// regularFile returns path relative to Root if it names a regular file there.
func (p Policy) regularFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s: path must be absolute", path)
	}
	root, err := p.openRoot()
	if err != nil {
		return "", err
	}
	defer root.Close()
	rel := strings.TrimPrefix(filepath.Clean(path), "/")
	fi, err := root.Stat(cmp.Or(rel, "."))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s: no such file", path)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, errors.Unwrap(err))
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: not a regular file", path)
	}
	return rel, nil
}

// openRoot opens Root so symlinks and ".." can't lead outside it: inside a
// container, out of the host's filesystem.
func (p Policy) openRoot() (*os.Root, error) {
	return os.OpenRoot(cmp.Or(p.Root, "/"))
}

// Run performs a checked action.
func (p Policy) Run(ctx context.Context, a Action) error {
	switch a.Cmd {
	// Other users' processes need CAP_KILL and CAP_SYS_NICE, granted in the Dockerfile.
	case Kill:
		return syscall.Kill(a.PID, syscall.SIGTERM)
	case ForceKill:
		return syscall.Kill(a.PID, syscall.SIGKILL)
	case Renice:
		return syscall.Setpriority(syscall.PRIO_PROCESS, a.PID, a.Nice)
	case Ionice:
		return ioniceIdle(a.PID)
	case Restart:
		return p.Containers.Restart(ctx, a.Container)
	}
	root, err := p.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	switch a.Cmd {
	case Remove:
		return root.Remove(a.Path)
	case Truncate:
		f, err := root.OpenFile(a.Path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return err
		}
		return f.Close()
	}
	return fmt.Errorf("unknown command %q", a.Cmd)
}
