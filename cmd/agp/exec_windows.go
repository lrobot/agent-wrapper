//go:build windows

package main

import (
	"os"
)

// launch on Windows cannot replace the current process (no exec on Windows),
// so it runs Antigravity as a child and propagates its exit code through the
// caller. Ctrl-C reaches the child through the shared console.
func launch(bin string, args []string, env []string) error {
	if err := runChild(bin, args, env); err != nil {
		if code, ok := exitCode(err); ok {
			os.Exit(code)
		}
		return err
	}
	os.Exit(0)
	return nil
}

// runChild runs Antigravity as a child process and waits for it.
func runChild(bin string, args []string, env []string) error {
	return runChildProcess(bin, args, env, os.Stdin, os.Stdout, os.Stderr)
}
