// Package safety checks cmd proposed by the LLM and runs the allowed ones.
// NOTE: 2 commands are allowed now for testing large log file err: rm PATH; truncate -s 0 PATH
package safety

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Prevent shell syntax injection
var safeChars = regexp.MustCompile(`^[A-Za-z0-9 ./_+-]+$`)

type Action struct {
	Cmd  string
	Path string // relative to the sandbox
}

// Check returns the Action for command
func Check(command, sandbox string) (Action, error) {
	if !safeChars.MatchString(command) {
		return Action{}, errors.New("command has disallowed characters")
	}
	f := strings.Fields(command)
	switch {
	case len(f) == 2 && f[0] == "rm":
	case len(f) == 4 && f[0] == "truncate" && f[1] == "-s" && f[2] == "0":
	default:
		return Action{}, errors.New(`only "rm PATH" and "truncate -s 0 PATH" are allowed`)
	}
	path, err := inSandbox(f[len(f)-1], sandbox)
	if err != nil {
		return Action{}, err
	}
	return Action{Cmd: f[0], Path: path}, nil
}

// resolves path and symlinks, returns relative to sandbox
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

// Run performs a checked Action inside the sandbox
func Run(a Action, sandbox string) error {
	root, err := os.OpenRoot(sandbox)
	if err != nil {
		return err
	}
	defer root.Close()
	switch a.Cmd {
	case "rm":
		return root.Remove(a.Path)
	case "truncate":
		f, err := root.OpenFile(a.Path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return err
		}
		return f.Close()
	}
	return fmt.Errorf("unknown command %q", a.Cmd)
}
