//go:build linux

package picker

import "syscall"

// ioctlGetTermios is TCGETS on Linux.
const ioctlGetTermios = syscall.TCGETS
