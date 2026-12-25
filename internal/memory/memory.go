// Package memory says how much memory programs can still have, and runs the
// check before a template build: a VM that doesn't fit is said so, with the
// numbers, instead of the build being killed halfway.
package memory

import "fmt"

// Room is the memory that can still be had, in bytes: Free without anything
// else being ended, swap counted, of Total.
type Room struct {
	Free, Total int64
	// Limited: a limit on agentyard and what it starts (a service manager's
	// or a container's), not the machine.
	Limited bool
}

// Now measures it. ok is false where it can't be told: on a Mac, which
// compresses memory and makes swap as it needs it.
func Now() (r Room, ok bool) { return now() }

// ErrNoRoom is a VM that doesn't fit.
type ErrNoRoom struct {
	What string // what needs it: "building template 1a2b"
	Need int64
	Room Room
	now  func() (Room, bool)
}

// Enough looks again.
func (e *ErrNoRoom) Enough() bool {
	if e.now == nil {
		return false
	}
	r, ok := e.now()
	return !ok || r.Free >= e.Need
}

// Hint says what to do, for the agent's start.
func (e *ErrNoRoom) Hint() string {
	return "stop something there, or choose another isolation in its settings"
}

func (e *ErrNoRoom) Error() string {
	of := "this machine has %d MB free of %d MB, swap counted"
	if e.Room.Limited {
		of = "the limit that agentyard runs under here leaves %d MB free of %d MB"
	}
	return fmt.Sprintf("%s takes a microVM with %d MB of memory, and "+of,
		e.What, e.Need>>20, max(e.Room.Free, 0)>>20, e.Room.Total>>20)
}

// Need is an *ErrNoRoom when need bytes for what aren't there. Where it can't
// be told, they are.
func Need(room func() (Room, bool), what string, need int64) error {
	if room == nil {
		return nil
	}
	if r, ok := room(); ok && r.Free < need {
		return &ErrNoRoom{What: what, Need: need, Room: r, now: room}
	}
	return nil
}
