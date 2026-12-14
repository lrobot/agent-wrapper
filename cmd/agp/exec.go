package main

import (
	"errors"
	"io"
	"os/exec"
)

// runChildProcess is the portable half of child execution: both platform files
// call it, and only the process-replacement path differs.
func runChildProcess(bin string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// exitCode extracts the child's exit status, if it has one.
func exitCode(err error) (int, bool) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), true
	}
	return 0, false
}
