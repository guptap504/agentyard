package caught

import (
	"bytes"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
)

// Mutex is a sync.Mutex that a panic Do takes doesn't leave locked: code
// that locks and unlocks without defer goes on working after one. Without
// a hook it is a sync.Mutex.
type Mutex struct {
	mu   sync.Mutex
	held *hold // while locked with a hook; guarded by mu
}

type hold struct {
	m   *Mutex
	by  uint64 // the goroutine
	seq uint64
}

var (
	seq   atomic.Uint64
	holds struct {
		sync.Mutex
		all map[*hold]struct{}
	}
)

func (m *Mutex) Lock() {
	m.mu.Lock()
	m.note()
}

func (m *Mutex) TryLock() bool {
	if !m.mu.TryLock() {
		return false
	}
	m.note()
	return true
}

func (m *Mutex) note() {
	if !On() {
		return
	}
	h := &hold{m, goroutine(), seq.Add(1)}
	m.held = h
	holds.Lock()
	if holds.all == nil {
		holds.all = map[*hold]struct{}{}
	}
	holds.all[h] = struct{}{}
	holds.Unlock()
}

func (m *Mutex) Unlock() {
	if h := m.held; h != nil {
		m.held = nil
		holds.Lock()
		delete(holds.all, h)
		holds.Unlock()
	}
	m.mu.Unlock()
}

// release unlocks what this goroutine locked since the count was at start
// and holds still.
func release(start uint64) {
	var mine []*Mutex
	holds.Lock()
	if len(holds.all) > 0 {
		by := goroutine()
		for h := range holds.all {
			if h.by == by && h.seq > start {
				mine = append(mine, h.m)
			}
		}
	}
	holds.Unlock()
	for _, m := range mine {
		m.Unlock()
	}
}

// goroutine is the number of the goroutine it's called on, from the first
// line of its stack: "goroutine 18 [running]:".
func goroutine() uint64 {
	var buf [40]byte
	b := buf[:runtime.Stack(buf[:], false)]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	if i := bytes.IndexByte(b, ' '); i >= 0 {
		b = b[:i]
	}
	n, _ := strconv.ParseUint(string(b), 10, 64)
	return n
}
