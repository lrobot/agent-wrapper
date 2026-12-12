//go:build windows

package picker

import (
	"os"
	"syscall"
)

// IsTerminal reports whether f is a character device. Windows has no termios
// equivalent; the console handle check below is what distinguishes a real console
// from a redirected pipe or NUL.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var mode uint32
	if err := syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode); err == nil {
		return true
	}
	return false
}
