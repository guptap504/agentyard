package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/flock"
)

// installs holds a one-place channel per home and program being installed.
var installs sync.Map

// oneInstall waits for its turn to install name in home: agents that start
// at once need the same program, and the later ones find it there.
func oneInstall(ctx context.Context, home, name string) (done func(), err error) {
	v, _ := installs.LoadOrStore([2]string{home, name}, make(chan struct{}, 1))
	turn := v.(chan struct{})
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// alone waits for its turn to set home up, in this program and any other.
func alone(ctx context.Context, home string) (done func(), err error) {
	if err := os.MkdirAll(Dir(home), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(Dir(home), "setup.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		switch err := flock.TryLock(f); {
		case err == nil:
			return func() { _ = flock.Unlock(f); f.Close() }, nil
		case !errors.Is(err, flock.ErrBusy):
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// recording keeps one install's record from undoing another's.
var recording sync.Mutex

// record changes the manifest on disk, if there is one.
func (o Options) record(change func(*Manifest)) error {
	recording.Lock()
	defer recording.Unlock()
	m, ok := o.load()
	if !ok {
		return nil
	}
	change(&m)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(manifestFile(o.Home), append(b, '\n'), 0o644)
}
