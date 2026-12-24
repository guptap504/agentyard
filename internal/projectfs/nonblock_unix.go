//go:build !windows

package projectfs

import "syscall"

// nonblock has the open of a named pipe return at once.
const nonblock = syscall.O_NONBLOCK
