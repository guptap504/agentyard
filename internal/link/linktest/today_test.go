package linktest

import (
	"path/filepath"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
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
	if o.Store, err = link.OpenStore(db.DB()); err != nil {
		db.Close()
		return nil, err
	}
	return db.Close, nil
}

// ended waits for what's left of m once its Run and Serve have returned. This
// one doesn't say when that is (flaws: TestStoppedWhileAtATask).
func ended(*link.Manager) { time.Sleep(50 * time.Millisecond) }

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
var flaws = map[string]string{
	"TestBannersLikeALink":              "a line of a banner that reads as the answer to the first request is taken for the far daemon's hello",
	"TestBusyTaskStaysAheadOfItsCancel": "a task that's answered busy is sent again behind its cancel, which finds nothing to cancel: the task then runs",
	"TestAnswerOverTheCap":              "an answer over the wire's cap is dropped by who asked, which then waits until its time is up",
	"TestKilledAsItHears":               "a message leaves the outbox before its sender is told what became of it: killed in between, the sender is never told",
	"TestPanics":                        "a message that makes the daemon panic is sent again at every start: the daemon never gets past it",
	"TestRenamed":                       "what's kept goes by the host's name in mesh.yaml: renamed, it's never sent, and its sender isn't told",
	"TestBothDialAndAsk":                "of two hosts that dial each other only the one whose line stayed may open the other's agents; the other is told to give a url that it has",
	"TestCardsListedSlowly":             "cards listed as the link comes up are sent after a newer list if they took longer: the other side keeps the old ones until something changes again",
	"TestCardsWhenTheLineIsFull":        "a card's change that's dropped as the line is full counts as sent: the other side keeps the old card until it changes again",
	"TestNothingIsLeftOfAStranger":      "a connection that hasn't said hello outlives the link, until its time to say so is up (20 s)",
	"damage that ends a link":           "with the outbox's page damaged the host has no link any more, and what's sent to it fails with \"no host under hosts:\"",
	"damage that isn't told":            "the store has no checksums: a kept message that's damaged is lost, or changed, and nothing says so",
	"told twice after a full disk":      "on a full disk an answered message can't be taken from the outbox, which isn't tried again: after the next start it's sent, and its sender told, once more",
	"taken again on a full disk":        "a message whose answer can't be written is answered busy after it was handled: it's handled again each time it's sent, ten times a second",
	"the clock put back":                "how long a line has been silent goes by the computer's clock: put back an hour, a dead line is noticed after an hour (-long)",
	"forgotten after a week":            "what was answered is forgotten after 7 days by the computer's clock: a message whose answer was lost before that is handled again (-long)",
	"TestAskedWhileItHangs":             "control, login and browse wait behind the tasks of their line: nothing is answered while the daemon is at one",
	"TestStoppedWhileAtATask":           "Run returns while messages are still being handled: with the store closed their answers aren't kept, and they're handled again after the start",
}
