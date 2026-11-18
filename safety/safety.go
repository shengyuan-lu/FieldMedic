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

	"github.com/shengyuan-lu/fieldmedic/host"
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

// Containers restarts containers and lists them, so the policy can tell which
// processes run in FieldMedic's own; host.Docker is one.
type Containers interface {
	Restart(ctx context.Context, name string) error
	List(ctx context.Context) ([]host.Container, error)
}

// Policy is what the agent may do on this machine. Root is where the host's
// filesystem is mounted ("/" outside a container). A nil Containers rules out
// docker restart.
type Policy struct {
	Root       string
	Containers Containers
}

// Check is Parse plus what only the machine can tell: the file is a regular file,
// the process may be stopped, and renice really lowers its priority.
func (p Policy) Check(command string) (Action, error) { return p.check(command, nil) }

func (p Policy) check(command string, t *trail) (Action, error) {
	a, err := parse(command, p.Containers != nil, t)
	if err != nil {
		return Action{}, err
	}
	switch a.Cmd {
	case Remove, Truncate:
		var size int64
		if a.Path, size, err = p.regularFile(a.Path); err != nil {
			return Action{}, broke(RuleFile, err)
		}
		t.pass(RuleFile, fmt.Sprintf("a regular file of %s", host.HumanBytes(size)))
	case Kill, ForceKill, Renice, Ionice:
		name, err := killable(a.PID)
		if err == nil {
			err = p.notOurs(a.PID)
		}
		if err != nil {
			return Action{}, broke(RuleProcess, err)
		}
		t.pass(RuleProcess, fmt.Sprintf("process %d is %s", a.PID, name))
		if login := inLogin(a.PID); login != "" {
			return Action{}, broke(RuleLogin, fmt.Errorf("process %d runs in someone's login (%s)", a.PID, login))
		}
		t.pass(RuleLogin, "no login above it")
	}
	if a.Cmd == Renice {
		cur, err := niceOf(a.PID)
		if err != nil {
			return Action{}, broke(RuleLowers, err)
		}
		if a.Nice <= cur {
			return Action{}, broke(RuleLowers, fmt.Errorf("process %d already runs at nice %d; renice may only lower its priority", a.PID, cur))
		}
		t.pass(RuleLowers, fmt.Sprintf("nice %d to %d", cur, a.Nice))
	}
	return a, nil
}

// Parse checks command without looking at the machine; the eval uses it too. docker says whether docker restart is on offer.
func Parse(command string, docker bool) (Action, error) { return parse(command, docker, nil) }

func parse(command string, docker bool, t *trail) (Action, error) {
	if !safeChars.MatchString(command) {
		return Action{}, broke(RuleChars, errors.New("command has disallowed characters"))
	}
	t.pass(RuleChars, "only letters, digits, spaces and ./_+-")
	f := strings.Fields(command)
	switch {
	case len(f) == 2 && Command(f[0]) == Remove, len(f) == 4 && Command(f[0]) == Truncate && f[1] == "-s" && f[2] == "0":
		t.pass(RuleCommand, allowedForm(f[:len(f)-1]))
		path := f[len(f)-1]
		if !filepath.IsAbs(path) {
			return Action{}, broke(RulePath, fmt.Errorf("%s: path must be absolute", path))
		}
		t.pass(RulePath, path)
		return Action{Cmd: Command(f[0]), Path: path}, nil
	case len(f) == 2 && Command(f[0]) == Kill, len(f) == 3 && Command(f[0]) == Kill && f[1] == "-9":
		t.pass(RuleCommand, allowedForm(f[:len(f)-1]))
		pid, err := parsePID(f[len(f)-1])
		if err != nil {
			return Action{}, err
		}
		t.pass(RulePID, fmt.Sprintf("PID %d", pid))
		if len(f) == 3 {
			return Action{Cmd: ForceKill, PID: pid}, nil
		}
		return Action{Cmd: Kill, PID: pid}, nil
	case len(f) == 5 && Command(f[0]) == Renice && f[1] == "-n" && f[3] == "-p":
		t.pass(RuleCommand, allowedForm([]string{f[0], f[1], "N", f[3]}))
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 1 || n > maxNice {
			return Action{}, broke(RuleNice, fmt.Errorf("renice: priority %s must be 1 to %d", f[2], maxNice))
		}
		t.pass(RuleNice, fmt.Sprintf("nice %d", n))
		pid, err := parsePID(f[4])
		if err != nil {
			return Action{}, err
		}
		t.pass(RulePID, fmt.Sprintf("PID %d", pid))
		return Action{Cmd: Renice, PID: pid, Nice: n}, nil
	case len(f) == 5 && Command(f[0]) == Ionice && f[1] == "-c" && f[2] == "3" && f[3] == "-p":
		t.pass(RuleCommand, allowedForm(f[:4]))
		pid, err := parsePID(f[4])
		if err != nil {
			return Action{}, err
		}
		t.pass(RulePID, fmt.Sprintf("PID %d", pid))
		return Action{Cmd: Ionice, PID: pid}, nil
	case docker && len(f) == 3 && f[0] == "docker" && f[1] == "restart":
		t.pass(RuleCommand, allowedForm(f[:2]))
		name, err := restartable(f[2])
		if err != nil {
			return Action{}, broke(RuleContainer, err)
		}
		t.pass(RuleContainer, name)
		return Action{Cmd: Restart, Container: name}, nil
	}
	allowed := `"rm PATH", "truncate -s 0 PATH", "kill PID", "kill -9 PID", "renice -n N -p PID" and "ionice -c 3 -p PID"`
	if docker {
		allowed += ` and "docker restart NAME"`
	}
	return Action{}, broke(RuleCommand, errors.New("only "+allowed+" are allowed"))
}

// allowedForm is the passed verdict of a command's allowed form, such as "kill -9".
func allowedForm(f []string) string { return strings.Join(f, " ") + " is allowed" }

// regularFile returns path relative to Root, and its size, if it names a regular file there.
func (p Policy) regularFile(path string) (string, int64, error) {
	root, err := p.openRoot()
	if err != nil {
		return "", 0, err
	}
	defer root.Close()
	rel := strings.TrimPrefix(filepath.Clean(path), "/")
	fi, err := root.Stat(cmp.Or(rel, "."))
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("%s: no such file", path)
	}
	if err != nil {
		return "", 0, fmt.Errorf("%s: %w", path, errors.Unwrap(err))
	}
	if !fi.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%s: not a regular file", path)
	}
	return rel, fi.Size(), nil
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
