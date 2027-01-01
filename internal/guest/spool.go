package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/wire"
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
	late  []string // late files taken in, removed once the spool is written
}

// errSpoolBusy: another hook held the spool's lock past the deadline.
var errSpoolBusy = errors.New("spool: another hook holds the lock")

// lateDir holds the hooks that couldn't wait for the spool's lock (a burst
// of them while the broker is away, on a slow machine): each one a file of
// its own, so none is lost or torn. The next hook that holds the lock moves
// them to the back of the spool, oldest first.
func lateDir(path string) string { return path + wire.SpoolLate }

// spoolLate keeps one hook in lateDir: written under a temporary name and
// renamed, so a reader never sees half of it.
func spoolLate(path string, line []byte) error {
	dir := lateDir(path)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err // the state dir itself is there: the spool file is
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	name := fmt.Sprintf("%020d-%s.jsonl", lateStamp(dir, time.Now().UnixNano()), strings.TrimPrefix(filepath.Base(f.Name()), ".tmp-"))
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// lateStamp is what a late hook written now is ordered by: the clock, or
// one more than the newest late hook's stamp where the clock hasn't passed
// it. Windows' clock can stand still for milliseconds, and two hooks in
// one tick would otherwise be ordered by the random part of their names.
func lateStamp(dir string, now int64) int64 {
	ents, _ := os.ReadDir(dir) // by name: the newest last
	for _, ent := range slices.Backward(ents) {
		name := ent.Name()
		if !strings.HasSuffix(name, ".jsonl") || len(name) < 20 {
			continue
		}
		if last, err := strconv.ParseInt(name[:20], 10, 64); err == nil {
			return max(now, last+1)
		}
	}
	return now
}

// takeLate moves the late hooks to the back of the spool (the lock held).
func (s *spool) takeLate(path string) {
	ents, _ := os.ReadDir(lateDir(path)) // by name: oldest first
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		p := filepath.Join(lateDir(path), e.Name())
		s.late = append(s.late, p)
		s.dirty = true
		b, err := os.ReadFile(p)
		if l := bytes.TrimSpace(b); err == nil && json.Valid(l) {
			s.push(l) // full: dropped, as a new hook would be
		}
	}
}

// openSpool opens and locks the spool at path, waiting until deadline for
// the lock. It returns nil if the spool can't be used (no state dir, or
// another hook holds the lock too long).
func openSpool(path string, deadline time.Time) (*spool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Any other error is a filesystem without flock: go on unlocked.
	if errors.Is(sys.LockWithin(f, time.Until(deadline), 2*time.Millisecond), sys.ErrLocked) {
		f.Close()
		return nil, errSpoolBusy
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSpool+1<<20))
	if err != nil {
		f.Close()
		return nil, err
	}
	s := &spool{f: f}
	for l := range bytes.SplitSeq(b, []byte("\n")) {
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
	s.takeLate(path)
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
	if _, err := s.f.WriteAt(buf.Bytes(), 0); err != nil {
		return err // the late files stay: replayed twice rather than lost
	}
	for _, p := range s.late {
		os.Remove(p)
	}
	return nil
}
