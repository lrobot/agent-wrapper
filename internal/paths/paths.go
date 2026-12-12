// Package paths resolves the per-user locations cld and cdx share: the user bin
// directory, executable lookups, and the platform suffix used for mirrored
// binaries.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// BinDirs returns the platform's user bin directories.
func BinDirs() []string {
	var out []string
	home, err := os.UserHomeDir()
	if err != nil {
		return out
	}
	out = append(out, filepath.Join(home, ".local", "bin"))
	return out
}

// BinDir returns the primary user bin directory, or "" when home is unknown.
func BinDir() string {
	if dirs := BinDirs(); len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

// ExeName appends the platform suffix.
func ExeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

// Join appends a file name to a directory without doubling the separator.
func Join(dir, name string) string {
	if strings.HasSuffix(dir, string(os.PathSeparator)) {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}

// FindInPath looks up an executable, honouring PATHEXT on Windows.
func FindInPath(name string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = strings.Split(os.Getenv("PATHEXT"), ";")
		if len(exts) == 0 || exts[0] == "" {
			exts = []string{".EXE", ".CMD", ".BAT", ".COM"}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			if FileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// FileExists reports whether p is an existing non-directory file.
func FileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// EnvOr resolves an override, then a default.
func EnvOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// HomeDir returns the user's home directory, or "." when it cannot be resolved.
func HomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}
