package broker

import "github.com/guptap504/agentyard/internal/wire"

// What an agent's messages may take of the daemon, which keeps them until the
// user clears them, in memory and on disk, and writes them out under the lock
// that everything takes.
const (
	maxMessage = 1 << 20  // a message's bytes, and a reply's
	maxOpen    = 100      // tasks of one sender that aren't done
	maxKept    = 32 << 20 // of one sender's tasks, done or not, and their replies
	perTask    = 4 << 10  // counted for a task whatever it says
)

// noRoom is why from can't send a message of n bytes, "" if it can. Callers
// hold mu.
func (b *Broker) noRoom(from string, n int) string {
	if n > maxMessage {
		return "the message is longer than 1 MB: put the text in a file and say where it is"
	}
	open, kept := 0, n+perTask
	for _, t := range b.tasks {
		if t.From != from {
			continue
		}
		if t.open() {
			open++
		}
		kept += len(t.Message) + len(t.Summary) + artifactBytes(t.Artifact) + perTask
	}
	switch {
	case open >= maxOpen:
		return "you have 100 tasks that aren't done: wait for replies, or cancel some with a2a_cancel_task"
	case kept > maxKept:
		return "your messages and their replies take 32 MB, the most that's kept: the user can clear finished ones in agentyard's Messages"
	}
	return ""
}

func artifactBytes(a *wire.Artifacts) int {
	if a == nil {
		return 0
	}
	n := len(a.Commit) + len(a.Branch) + len(a.Tests) + len(a.Breaking) + len(a.Deviations)
	for _, f := range a.Files {
		n += len(f) + 16
	}
	return n
}
