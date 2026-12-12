//go:build !windows

package picker

import (
	"os"
	"syscall"
	"unsafe"
)

// IsTerminal reports whether f is an interactive terminal.
//
// A character-device check is not enough: /dev/null is a character device too, so
// that test claims a redirected stdin is interactive and the picker then blocks on
// a read nobody can answer. Ask the kernel for the file's termios state instead -
// only a real tty has one.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	var termios syscall.Termios
	_, _, errno := syscall.Syscall6(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(ioctlGetTermios),
		uintptr(unsafe.Pointer(&termios)),
		0, 0, 0,
	)
	return errno == 0
}
