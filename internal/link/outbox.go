package link

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// MaxMessage is the largest durable message the link takes: the wire's
// line cap, less room for the envelope. The receiver can't answer a line
// over the cap (it never parses its id), so the sender checks at enqueue,
// or the item would wait forever and be resent on every reconnect (P7).
const MaxMessage = wire.DefaultMaxLine - 4096

// ErrTooLarge is a message over MaxMessage.
type ErrTooLarge struct{ Size int }

func (e *ErrTooLarge) Error() string {
	return fmt.Sprintf("the message is %.1f MiB, over the link's %d MiB cap: send a reference (a path, a commit or a URL) instead", float64(e.Size)/(1<<20), wire.DefaultMaxLine>>20)
}

// outbox is one peer's durable messages: ordered, journaled in the Store,
// and an item leaves only on its ack. Every new session resends all
// unacked items in their original order, at most window in flight; the
// receiver dedupes by key.
type outbox struct {
	peer string
	st   *Store

	mu    sync.Mutex
	cond  *sync.Cond
	items []*item // by seq; acked items are compacted away
	byKey map[string]*item

	onAck  func(it *item, res *wire.Message)
	onFail func(it *item, e *wire.Error)

	resends atomic.Int64
}

func newOutbox(peer string, st *Store) (*outbox, error) {
	o := &outbox{peer: peer, st: st, byKey: map[string]*item{}}
	o.cond = sync.NewCond(&o.mu)
	items, err := st.pending(peer)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		o.items = append(o.items, it)
		o.byKey[it.key] = it
	}
	return o, nil
}

// put journals a message and queues it. A key already queued is a no-op.
func (o *outbox) put(key, method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if len(raw) > MaxMessage {
		return &ErrTooLarge{Size: len(raw)}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.byKey[key]; ok {
		return nil
	}
	it := &item{key: key, method: method, params: raw, enq: time.Now()}
	added, err := o.st.put(o.peer, it)
	if err != nil {
		return fmt.Errorf("link: journal: %w", err)
	}
	if !added {
		return nil
	}
	o.items = append(o.items, it)
	o.byKey[key] = it
	o.cond.Broadcast()
	return nil
}

func (o *outbox) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.byKey)
}

// oldest is when the oldest unacked item was queued (zero: none).
func (o *outbox) oldest() time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, it := range o.items {
		if !it.acked {
			return it.enq
		}
	}
	return time.Time{}
}

func (o *outbox) ack(it *item, res *wire.Message, fail *wire.Error) {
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
	_ = o.st.done(o.peer, it.key) // a lost delete only means one more resend, deduped
	if fail != nil {
		if o.onFail != nil {
			o.onFail(it, fail)
		}
		return
	}
	if o.onAck != nil {
		o.onAck(it, res)
	}
}

// pump sends every unacked item on s, oldest first, at most window in
// flight, until s ends. An item whose ack didn't come stays for the next
// session. A retryable error answer sends the item again on this session
// after a pause.
func (o *outbox) pump(s *session, window int) {
	go func() { <-s.done; o.mu.Lock(); o.cond.Broadcast(); o.mu.Unlock() }()
	var cursor int64 // the highest seq sent on this session
	inflight := 0
	var redo []*item
	o.mu.Lock()
	defer o.mu.Unlock()
	for {
		var next *item
		for next == nil {
			if s.closed() {
				return
			}
			for len(redo) > 0 && redo[0].acked {
				redo = redo[1:]
			}
			if inflight < window && len(redo) > 0 {
				next, redo = redo[0], redo[1:]
				break
			}
			if inflight < window {
				for _, it := range o.items {
					if it.seq > cursor && !it.acked {
						next = it
						break
					}
				}
				if next != nil {
					cursor = next.seq
					break
				}
			}
			o.cond.Wait()
		}
		next.sends++
		if next.sends > 1 {
			o.resends.Add(1)
		}
		inflight++
		it := next
		o.mu.Unlock()
		s.callAsync(it.method, it.params, func(m *wire.Message, err error) {
			switch {
			case err != nil: // the session ended: the next one resends it
			case m.Error == nil:
				o.ack(it, m, nil)
			case Retryable(m.Error):
				time.AfterFunc(100*time.Millisecond, func() {
					o.mu.Lock()
					redo = append(redo, it)
					o.cond.Broadcast()
					o.mu.Unlock()
				})
			default: // refused for good: resending can't help
				o.ack(it, m, m.Error)
			}
			o.mu.Lock()
			inflight--
			o.cond.Broadcast()
			o.mu.Unlock()
		})
		o.mu.Lock()
	}
}
