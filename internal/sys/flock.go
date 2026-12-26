// File locks: TryLock is a file's advisory exclusive lock on every platform:
// flock(2) on Unix, LockFileEx on Windows. Lock and LockWithin wait for it.

package sys

import (
	"context"
	"errors"
	"os"
	"time"
)

// ErrLocked: another process holds the lock.
var ErrLocked = errors.New("the file is locked by another process")

// Lock takes f's exclusive lock, trying again every so often while another
// process holds it, until ctx ends (then the error is ctx's). It always
// tries once. Any other error of the lock itself comes back at once: a
// file system without locks, say, where the caller chooses between going
// on unlocked and giving up.
func Lock(ctx context.Context, f *os.File, every time.Duration) error {
	for {
		if err := TryLock(f); !errors.Is(err, ErrLocked) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// LockWithin is Lock for at most d: ErrLocked if another process still
// holds the lock then.
func LockWithin(f *os.File, d, every time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	err := Lock(ctx, f, every)
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrLocked
	}
	return err
}
