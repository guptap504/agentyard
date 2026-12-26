// File locks: TryLock is a file's advisory exclusive lock on every platform:
// flock(2) on Unix, LockFileEx on Windows.

package sys

import "errors"

// ErrLocked: another process holds the lock.
var ErrLocked = errors.New("the file is locked by another process")
