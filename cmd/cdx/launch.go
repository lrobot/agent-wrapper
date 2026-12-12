// cdx environment and exec helpers.
package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/lrobot/cld/internal/execx"
)

// BuildEnv returns a copy of the process environment with the given overrides
// applied. A nil pointer means "ensure this name is absent", not "leave it": a
// stale CDX_*_KEY from a parent launcher must not reach the child.
//
// Names are matched case-insensitively so a Windows-inherited spelling of the same
// variable cannot survive alongside the override.
func BuildEnv(overrides map[string]*string) []string {
	env := os.Environ()

	managed := map[string]bool{}
	for name := range overrides {
		managed[strings.ToUpper(name)] = true
	}

	out := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			out = append(out, entry)
			continue
		}
		if managed[strings.ToUpper(entry[:idx])] {
			continue
		}
		out = append(out, entry)
	}
	for name, value := range overrides {
		if value == nil {
			continue
		}
		out = append(out, name+"="+*value)
	}
	return out
}

// Launch replaces the current process image on Unix and waits on Windows, where
// exec has no direct equivalent.
func Launch(bin string, args []string, env []string) error {
	if runtime.GOOS != "windows" {
		return execx.SyscallExec(bin, args, env)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
