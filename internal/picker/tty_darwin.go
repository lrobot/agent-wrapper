//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package picker

import "syscall"

// ioctlGetTermios is TIOCGETA on the BSD family, including macOS.
const ioctlGetTermios = syscall.TIOCGETA
