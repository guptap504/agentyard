//go:build !windows

package projectfs

import "syscall"

const nonblock = syscall.O_NONBLOCK
