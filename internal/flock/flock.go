// Package flock is a file's advisory exclusive lock on every platform:
// flock(2) on Unix, LockFileEx on Windows.
package flock

import "errors"

// ErrBusy: another process holds the lock.
var ErrBusy = errors.New("the file is locked by another process")
