//go:build windows

package main

import "os/exec"

// syscallExec does not exist on Windows; fall back to a child process and mirror
// its exit code through the returned error.
func syscallExec(bin string, args []string, env []string) error {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	return cmd.Run()
}
