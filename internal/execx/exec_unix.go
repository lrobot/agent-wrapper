//go:build !windows

package execx

import "syscall"

// syscallExec replaces the process image, so claude inherits the terminal and
// signal handling directly. There is no Go runtime left afterwards, which is
// what we want for a launcher.
func SyscallExec(bin string, args []string, env []string) error {
	return syscall.Exec(bin, append([]string{bin}, args...), env)
}
