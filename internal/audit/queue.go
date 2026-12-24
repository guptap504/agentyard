package audit

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Queue writes entries and key/value puts to a Log in order, on one
// goroutine, so callers (the broker, under its lock) never wait on SQLite.
// When the buffer is full a call blocks rather than drop a write.
type Queue struct {
	l  *Log
	ch chan op
	wg sync.WaitGroup

	mu     sync.Mutex // guards closed and sends, so Close can't race a send
	closed bool
	err    atomic.Pointer[func(error)]

	failing bool // run's: the last write failed
}

type op struct {
	entry *Entry
	key   string
	value []byte
	flush chan struct{}
}

// NewQueue starts a queue in front of l.
func NewQueue(l *Log) *Queue {
	q := &Queue{l: l, ch: make(chan op, 4096)}
	q.wg.Add(1)
	go q.run()
	return q
}

// OnError sets a function called when writes begin to fail, with why, and
// with nil once they go through again (default: none; the audit trail must
// never stop delivery).
func (q *Queue) OnError(f func(error)) {
	q.err.Store(&f)
}

// maxWaiting is how many entries wait for a database that can't be written.
const maxWaiting = 20000

// run writes in order. What can't be written for now (the disk is full,
// another program has the database) waits, a key's last value alone, and is
// tried again.
func (q *Queue) run() {
	defer q.wg.Done()
	var waiting []op
	write := func() {
		for len(waiting) > 0 {
			err := q.write(waiting[0])
			if err != nil && passing(err) {
				return
			}
			waiting = waiting[1:]
		}
		waiting = nil
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			write()
		case o, ok := <-q.ch:
			switch {
			case !ok:
				write()
				return
			case o.flush != nil:
				write()
				close(o.flush)
				continue
			case len(waiting) == 0:
				if err := q.write(o); err == nil || !passing(err) {
					continue
				}
			case o.entry == nil:
				waiting = slices.DeleteFunc(waiting, func(w op) bool { return w.entry == nil && w.key == o.key })
			}
			if waiting = append(waiting, o); len(waiting) > maxWaiting {
				if i := slices.IndexFunc(waiting, func(w op) bool { return w.entry != nil }); i >= 0 {
					waiting = slices.Delete(waiting, i, i+1)
				}
			}
		}
	}
}

func (q *Queue) write(o op) error {
	var err error
	if o.entry != nil {
		err = q.l.Record(*o.entry)
	} else {
		err = q.l.Put(o.key, o.value)
	}
	if f := q.err.Load(); f != nil && (err != nil) != q.failing {
		(*f)(err)
	}
	q.failing = err != nil
	return err
}

func (q *Queue) send(o op) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.ch <- o
	return true
}

// Record queues an entry. Its time is taken now if unset.
func (q *Queue) Record(e Entry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	q.send(op{entry: &e})
	return nil
}

// Put queues a key/value write.
func (q *Queue) Put(key string, value []byte) {
	q.send(op{key: key, value: append([]byte(nil), value...)})
}

// Flush waits until everything queued so far is written.
func (q *Queue) Flush() {
	done := make(chan struct{})
	if q.send(op{flush: done}) {
		<-done
	}
}

// Load flushes, then reads the key/values under prefix.
func (q *Queue) Load(prefix string) (map[string][]byte, error) {
	q.Flush()
	return q.l.Load(prefix)
}

// Close writes what's queued and stops the queue. It doesn't close the Log.
func (q *Queue) Close() error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil
	}
	q.closed = true
	close(q.ch)
	q.mu.Unlock()
	q.wg.Wait()
	return nil
}
