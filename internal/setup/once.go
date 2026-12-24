package setup

import (
	"context"
	"encoding/json"
	"sync"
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
