package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
	"time"
)

// maxSpool caps the spool. Past it, new hooks are dropped: a broker that is
// gone this long sees the agent as unknown anyway, and the next live hook
// settles its state.
const maxSpool = 8 << 20

// spool is the guest's queue of hooks whose ack didn't arrive: one
// wire.HookParams per line, flagged Replayed, oldest first. It lives in the
// agent's state dir, so it survives the VM. Hook processes serialise on an
// flock for the whole of their run, which keeps hooks in order: a hook that
// finds the spool non-empty replays it before sending its own, and a hook
// that fails goes to the back. (Host and guest don't share locks over
// virtio-fs, but only guest processes touch this file.)
type spool struct {
	f     *os.File
	lines [][]byte // what's queued, oldest first
	dirty bool
}

// openSpool opens and locks the spool at path, waiting until deadline for
// the lock. It returns nil if the spool can't be used (no state dir, or
// another hook holds the lock too long).
func openSpool(path string, deadline time.Time) (*spool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break // a filesystem without flock: go on unlocked
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("spool: another hook holds the lock")
		}
		time.Sleep(2 * time.Millisecond)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSpool+1<<20))
	if err != nil {
		f.Close()
		return nil, err
	}
	s := &spool{f: f}
	for _, l := range bytes.Split(b, []byte("\n")) {
		l = bytes.TrimSpace(l)
		if len(l) == 0 {
			continue
		}
		if !json.Valid(l) { // a torn write from a killed hook
			s.dirty = true
			continue
		}
		s.lines = append(s.lines, l)
	}
	return s, nil
}

func (s *spool) size() int {
	n := 0
	for _, l := range s.lines {
		n += len(l) + 1
	}
	return n
}

// push queues one hook at the back. It reports false if the spool is full.
func (s *spool) push(line []byte) bool {
	if s.size()+len(line)+1 > maxSpool {
		return false
	}
	s.lines = append(s.lines, line)
	s.dirty = true
	return true
}

// drop removes the first n lines (they were acked).
func (s *spool) drop(n int) {
	if n > 0 {
		s.lines = s.lines[n:]
		s.dirty = true
	}
}

// close writes the spool back if it changed, and releases the lock.
func (s *spool) close() error {
	defer s.f.Close() // closing releases the flock
	if !s.dirty {
		return nil
	}
	var buf bytes.Buffer
	for _, l := range s.lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	if err := s.f.Truncate(0); err != nil {
		return err
	}
	_, err := s.f.WriteAt(buf.Bytes(), 0)
	return err
}
