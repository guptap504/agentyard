package main

// Outbox: at-least-once delivery of durable messages (task, cancel, reply)
// across reconnects. Every item has an idempotency key. An item leaves the
// outbox only when the peer's response (the ack) arrives; on a new session
// every unacked item is sent again, in the original order, and the receiver
// dedupes by key. Journal: append-only JSONL, so a daemon restart loses
// nothing either.

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"agentyard-spike/p7/wire"
)

type Journal struct {
	mu    sync.Mutex
	f     *os.File
	fsync bool
}

type jrec struct {
	Op     string          `json:"op"` // out, acked, seen, task, done
	Key    string          `json:"key"`
	Peer   string          `json:"peer,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

func OpenJournal(path string, fsync bool) (*Journal, []jrec, error) {
	if path == "" {
		return nil, nil, nil
	}
	var recs []jrec
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 32<<20)
		for sc.Scan() {
			var r jrec
			if json.Unmarshal(sc.Bytes(), &r) == nil {
				recs = append(recs, r)
			} // a torn last line from a crash is skipped
		}
		f.Close()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return &Journal{f: f, fsync: fsync}, recs, nil
}

func (j *Journal) Append(r jrec) {
	if j == nil {
		return
	}
	b, _ := json.Marshal(r)
	b = append(b, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	j.f.Write(b)
	if j.fsync {
		j.f.Sync()
	}
}

type outItem struct {
	seq    int64
	key    string
	method string
	params json.RawMessage
	enq    time.Time
	sends  int
	acked  bool
}

type Outbox struct {
	name  string
	mu    sync.Mutex
	cond  *sync.Cond
	seq   int64
	items []*outItem // ordered by seq; acked items are compacted away
	byKey map[string]*outItem
	j     *Journal

	OnAck  func(key string, res *wire.Message, it *outItem)
	OnFail func(key string, err *wire.Error)

	Resends atomic.Int64 // sends beyond the first
}

func NewOutbox(name string, j *Journal) *Outbox {
	o := &Outbox{name: name, byKey: map[string]*outItem{}, j: j}
	o.cond = sync.NewCond(&o.mu)
	return o
}

// Restore re-queues unacked items from journal records.
func (o *Outbox) Restore(recs []jrec) int {
	acked := map[string]bool{}
	for _, r := range recs {
		if r.Op == "acked" && r.Peer == o.name {
			acked[r.Key] = true
		}
	}
	n := 0
	for _, r := range recs {
		if r.Op == "out" && r.Peer == o.name && !acked[r.Key] {
			if _, dup := o.byKey[r.Key]; !dup {
				o.put(r.Key, r.Method, r.Params, false)
				n++
			}
		}
	}
	return n
}

// Put queues a message. Putting a key that's already queued is a no-op.
func (o *Outbox) Put(key, method string, params any) {
	raw, _ := json.Marshal(params)
	o.put(key, method, raw, true)
}

func (o *Outbox) put(key, method string, raw json.RawMessage, journal bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.byKey[key]; ok {
		return
	}
	o.seq++
	it := &outItem{seq: o.seq, key: key, method: method, params: raw, enq: time.Now()}
	o.items = append(o.items, it)
	o.byKey[key] = it
	if journal {
		o.j.Append(jrec{Op: "out", Key: key, Peer: o.name, Method: method, Params: raw})
	}
	o.cond.Broadcast()
}

func (o *Outbox) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.byKey)
}

func (o *Outbox) ack(it *outItem, res *wire.Message) {
	o.mu.Lock()
	if it.acked {
		o.mu.Unlock()
		return
	}
	it.acked = true
	delete(o.byKey, it.key)
	if len(o.items) > 64 && len(o.byKey) < len(o.items)/2 {
		live := o.items[:0]
		for _, x := range o.items {
			if !x.acked {
				live = append(live, x)
			}
		}
		o.items = live
	}
	o.cond.Broadcast()
	o.mu.Unlock()
	o.j.Append(jrec{Op: "acked", Key: it.key, Peer: o.name})
	if o.OnAck != nil {
		o.OnAck(it.key, res, it)
	}
}

// Pump sends every unacked item on s, oldest first, with at most window in
// flight, until s closes. An item whose ack didn't arrive stays queued for
// the next session.
func (o *Outbox) Pump(s *Session, window int) {
	go func() { <-s.Done(); o.mu.Lock(); o.cond.Broadcast(); o.mu.Unlock() }()
	var lastSeq int64
	inflight := 0
	var redo []*outItem // answered "retry" on this session: send again after a pause
	o.mu.Lock()
	defer o.mu.Unlock()
	for {
		var next *outItem
		for {
			if s.IsClosed() {
				return
			}
			if inflight < window && len(redo) > 0 && !redo[0].acked {
				next, redo = redo[0], redo[1:]
				break
			} else if len(redo) > 0 && redo[0].acked {
				redo = redo[1:]
				continue
			}
			if inflight < window {
				i := sort.Search(len(o.items), func(i int) bool { return o.items[i].seq > lastSeq })
				for ; i < len(o.items); i++ {
					if !o.items[i].acked {
						next = o.items[i]
						break
					}
				}
				if next != nil {
					break
				}
			}
			o.cond.Wait()
		}
		lastSeq = max(lastSeq, next.seq)
		next.sends++
		if next.sends > 1 {
			o.Resends.Add(1)
		}
		inflight++
		it := next
		o.mu.Unlock()
		s.CallAsync(it.method, it.params, func(m *wire.Message, err error) {
			if err == nil && m.Error != nil && m.Error.Code != codeRetry && m.Error.Code != codeNotReady {
				// Permanent rejection (too long, bad params): resending can't help.
				o.ack(it, m)
				if o.OnFail != nil {
					o.OnFail(it.key, m.Error)
				}
			} else if err == nil && m.Error == nil {
				o.ack(it, m)
			} else if err == nil {
				go func() {
					time.Sleep(100 * time.Millisecond)
					o.mu.Lock()
					redo = append(redo, it)
					o.cond.Broadcast()
					o.mu.Unlock()
				}()
			}
			o.mu.Lock()
			inflight--
			o.cond.Broadcast()
			o.mu.Unlock()
		})
		o.mu.Lock()
	}
}

const (
	codeRetry    = -32001 // receiver busy: keep and resend later
	codeNotReady = -32002 // "hello first": never a reason to drop a message
)
