package audit

import (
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

// OnError sets a function called with every failed write (default: none;
// the audit trail must never stop delivery).
func (q *Queue) OnError(f func(error)) {
	q.err.Store(&f)
}

func (q *Queue) run() {
	defer q.wg.Done()
	for o := range q.ch {
		var err error
		switch {
		case o.flush != nil:
			close(o.flush)
			continue
		case o.entry != nil:
			err = q.l.Record(*o.entry)
		default:
			err = q.l.Put(o.key, o.value)
		}
		if f := q.err.Load(); err != nil && f != nil {
			(*f)(err)
		}
	}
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
