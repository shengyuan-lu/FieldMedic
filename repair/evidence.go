package repair

import (
	"cmp"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

type file struct {
	path string
	size int64
}

// evidence is what the model sees: the alert, the busiest processes, and the
// biggest sandbox files. Names are quoted so a crafted one can't pose as instructions.
func evidence(sandbox, check, alert string, limit float64, last string) (string, error) {
	files, err := largest(sandbox, 10)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Alert: %s (limit %.0f%%).\n", alert, limit)
	writeProcesses(&b, check)
	fmt.Fprintf(&b, "Largest files under %s:\n", sandbox)
	if len(files) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, f := range files {
		fmt.Fprintf(&b, "  %9s  %q\n", human(f.size), f.path)
	}
	if last != "" {
		fmt.Fprintf(&b, "Previous attempt: %s\n", last)
	}
	return b.String(), nil
}

// largest returns the n biggest regular files under dir. Symlinks are not followed.
func largest(dir string, n int) ([]file, error) {
	var files []file
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				files = append(files, file{path, info.Size()})
			}
		}
		return nil
	})
	slices.SortFunc(files, func(a, b file) int { return cmp.Compare(b.size, a.size) })
	return files[:min(n, len(files))], err
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
