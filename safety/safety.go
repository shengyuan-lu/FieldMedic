// Package safety checks commands proposed by the model and runs the allowed ones.
// The model may touch files in the sandbox and stop processes that aren't protected,
// nothing else.
package safety

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// No quotes, globs, redirects or separators, so nothing can smuggle in a second command.
var safeChars = regexp.MustCompile(`^[A-Za-z0-9 ./_+-]+$`)

type Command string

const (
	Remove   Command = "rm"
	Truncate Command = "truncate"
	Kill     Command = "kill"
)

type Action struct {
	Cmd  Command
	Path string // rm and truncate: relative to the sandbox
	PID  int    // kill
}

func Check(command, sandbox string) (Action, error) {
	if !safeChars.MatchString(command) {
		return Action{}, errors.New("command has disallowed characters")
	}
	f := strings.Fields(command)
	switch {
	case len(f) == 2 && Command(f[0]) == Remove, len(f) == 4 && Command(f[0]) == Truncate && f[1] == "-s" && f[2] == "0":
		path, err := inSandbox(f[len(f)-1], sandbox)
		if err != nil {
			return Action{}, err
		}
		return Action{Cmd: Command(f[0]), Path: path}, nil
	case len(f) == 2 && Command(f[0]) == Kill:
		pid, err := killable(f[1])
		if err != nil {
			return Action{}, err
		}
		return Action{Cmd: Kill, PID: pid}, nil
	}
	return Action{}, errors.New(`only "rm PATH", "truncate -s 0 PATH" and "kill PID" are allowed`)
}

// inSandbox resolves symlinks so a link inside the sandbox can't point outside it.
func inSandbox(path, sandbox string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s: path must be absolute", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(sandbox)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s: outside the sandbox", path)
	}
	if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: not a regular file", path)
	}
	return rel, nil
}

// Run performs a checked action. File commands go through the sandbox opened as a
// root, so a symlink swapped in after Check still can't escape.
func Run(a Action, sandbox string) error {
	if a.Cmd == Kill {
		return syscall.Kill(a.PID, syscall.SIGTERM) // other users' processes need CAP_KILL, granted in the Dockerfile
	}
	root, err := os.OpenRoot(sandbox)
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
