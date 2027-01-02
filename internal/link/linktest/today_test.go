package linktest

import (
	"path/filepath"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/link"
)

// All that these tests know of what carries the link is in this file: for
// another carrier, only this one changes.

// openStore has o keep its messages in dir, as the daemon would, and returns
// what closes that once the link has ended.
func openStore(dir string, o *link.Options) (func() error, error) {
	db, aside, err := audit.OpenOrSetAside(filepath.Join(dir, "audit.db"))
	if err != nil {
		return nil, err
	}
	if aside != "" {
		o.Log.Error("the database was damaged, and is set aside", "as", aside)
	}
	if o.Store, err = link.OpenStore(db.DB()); err == nil {
		o.Bus, err = bus.Open(filepath.Join(dir, "bus"), o.Log)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return func() error { o.Bus.Close(); return db.Close() }, nil
}

// ended waits for what's left of m once its Run and Serve have returned:
// nothing is.
func ended(*link.Manager) {}

// quick is a link that notices and retries soon, for a test that breaks it
// often. Without it a link has the daemon's own times.
func quick(o *link.Options) {
	o.Keepalive, o.Misses = 50*time.Millisecond, 5
	o.BackoffBase, o.BackoffMax = 5*time.Millisecond, 50*time.Millisecond
	o.HelloTimeout, o.SyncEvery = 500*time.Millisecond, 50*time.Millisecond
}

// steady is quick to retry only: what it takes for a dead line is one, also on
// a busy computer. For a link that's to stay up.
func steady(o *link.Options) {
	quick(o)
	o.Keepalive, o.Misses, o.HelloTimeout = time.Second, 3, 20*time.Second
}

// quickDead is when a quick link that went silent is given up at the latest,
// and dead when one with the daemon's own times is.
const (
	quickDead = 600 * time.Millisecond
	dead      = 4500 * time.Millisecond
)

// flaws are what this link is known to get wrong, each by the test that shows
// it, which is left out (-strict runs it all the same) or doesn't look at
// that. A new link begins with none.
var flaws = map[string]string{}
