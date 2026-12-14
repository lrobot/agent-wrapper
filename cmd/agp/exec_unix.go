//go:build !windows

package main

import (
	"os"
	"syscall"
)

// launch replaces the current process with Antigravity, so signals, exit codes
// and terminal ownership behave exactly as if the user ran it directly.
func launch(bin string, args []string, env []string) error {
	argv := append([]string{bin}, args...)
	return syscall.Exec(bin, argv, env)
}

// runChild runs Antigravity as a child process and waits for it.
func runChild(bin string, args []string, env []string) error {
	return runChildProcess(bin, args, env, os.Stdin, os.Stdout, os.Stderr)
}
