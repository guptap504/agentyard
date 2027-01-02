package bus

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// QueueBytes is the most that's kept for one host, so that one that never
// comes back can't fill the disk.
const (
	QueueBytes    = 256 << 20
	QueueMessages = 100_000
)

// answerWait is how long the store may take. A disk that's slower is treated
// as one that doesn't work.
const answerWait = 30 * time.Second

var (
	// ErrFull is a message too many for a host.
	ErrFull = errors.New("the queue is full")
	// ErrReopened is that the store was opened again since List, and may
	// have less, at other places: List says what.
	ErrReopened = errors.New("the store was opened again")
)

// Queue is the messages kept for one host, in the order they were put. What's
// in it stays until it's dropped, whoever dies when: each is on the disk
// before Put returns.
type Queue struct {
	b    *Bus
	host string

	mu sync.Mutex
	st jetstream.Stream
	of int // the opening of the store its places are of
}

// Queue is the messages kept for host, by its name here.
func (b *Bus) Queue(host string) *Queue { return &Queue{b: b, host: host, of: b.openings()} }

func (q *Queue) stream() string { return "out-" + q.host }

// Kept is a message in a Queue.
type Kept struct {
	Seq    uint64
	What   string
	Header map[string]string
	Size   int
	At     time.Time
}

// Reopened is whether every call but List is ErrReopened now.
func (q *Queue) Reopened() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.of != q.b.openings()
}

func (q *Queue) open(ctx context.Context, anew bool) (jetstream.Stream, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.b.openings()
	switch {
	case q.of != now && !anew:
		return nil, ErrReopened
	case q.st != nil && q.of == now:
		return q.st, nil
	}
	st, err := q.b.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{Name: q.stream(), Subjects: []string{"out." + q.host + ".*"}, Storage: jetstream.FileStorage,
		Discard: jetstream.DiscardNew, MaxBytes: QueueBytes, MaxMsgs: QueueMessages, AllowDirect: true, Duplicates: time.Second})
	if err == nil {
		q.st, q.of = st, now
	}
	return st, err
}

// do runs f unless the store is in trouble, and takes it for one that is if
// f fails or hangs.
func (q *Queue) do(anew bool, f func(context.Context, jetstream.Stream) error) error {
	if err := q.b.Trouble(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerWait)
	defer cancel()
	down := q.b.whenDown() // the server doesn't answer a write that failed
	go func() {
		select {
		case <-down:
			cancel()
		case <-ctx.Done():
		}
	}()
	st, err := q.open(ctx, anew)
	if err == nil {
		err = f(ctx, st)
	}
	if err == nil || errors.Is(err, ErrFull) || errors.Is(err, ErrReopened) {
		return err
	}
	if t := q.b.Trouble(); t != nil {
		return t
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("the disk didn't answer within %s", answerWait)
	}
	q.b.fail(err)
	return q.b.Trouble()
}

// Put keeps a message, and returns its place. One whose Put failed may be
// there nevertheless, after the store was opened again.
func (q *Queue) Put(what string, header map[string]string, data []byte) (seq uint64, err error) {
	err = q.do(false, func(ctx context.Context, _ jetstream.Stream) error {
		m := nats.NewMsg("out." + q.host + "." + what)
		m.Data = data
		for k, v := range header {
			m.Header.Set(k, v)
		}
		ack, err := q.b.js.PublishMsg(ctx, m, jetstream.WithExpectStream(q.stream()))
		if api, ok := errors.AsType[*jetstream.APIError](err); ok && strings.HasPrefix(api.Description, "maximum ") {
			return ErrFull
		}
		if err == nil {
			seq = ack.Sequence
		}
		return err
	})
	return seq, err
}

// Queues are the hosts that messages were kept for, and maybe still are.
func (b *Bus) Queues() (hosts []string) {
	if b.Trouble() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), answerWait)
	defer cancel()
	for name := range b.js.StreamNames(ctx).Name() {
		if host, ok := strings.CutPrefix(name, "out-"); ok {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// Delete takes the queue off the disk, with what's in it.
func (q *Queue) Delete() error {
	return q.do(false, func(ctx context.Context, _ jetstream.Stream) error { return q.b.js.DeleteStream(ctx, q.stream()) })
}

// List is what's kept, in order. Its places are good until the store is
// opened again.
func (q *Queue) List() (out []Kept, err error) {
	err = q.do(true, func(ctx context.Context, st jetstream.Stream) error {
		info, err := st.Info(ctx)
		if err != nil || info.State.Msgs == 0 {
			return err
		}
		c, err := st.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{HeadersOnly: true})
		if err != nil {
			return err
		}
		all, err := c.Messages()
		if err != nil {
			return err
		}
		defer all.Stop()
		for {
			m, err := all.Next(jetstream.NextContext(ctx))
			if err != nil {
				return err
			}
			meta, err := m.Metadata()
			if err != nil {
				return err
			}
			k := Kept{Seq: meta.Sequence.Stream, What: m.Subject()[strings.LastIndexByte(m.Subject(), '.')+1:], At: meta.Timestamp, Header: map[string]string{}}
			for h := range m.Headers() {
				switch v := m.Headers().Get(h); h {
				case "Nats-Msg-Size":
					k.Size, _ = strconv.Atoi(v)
				default:
					k.Header[h] = v
				}
			}
			if out = append(out, k); meta.NumPending == 0 {
				return nil
			}
		}
	})
	return out, err
}

// Get is the message at seq (nil: it isn't there).
func (q *Queue) Get(seq uint64) (data []byte, err error) {
	err = q.do(false, func(ctx context.Context, st jetstream.Stream) error {
		m, err := st.GetMsg(ctx, seq)
		switch {
		case errors.Is(err, jetstream.ErrMsgNotFound):
			return nil
		case err != nil:
			return err
		}
		data = append([]byte{}, m.Data...)
		return nil
	})
	return data, err
}

// Drop lets go of all before seq, and of those at the places in also.
func (q *Queue) Drop(before uint64, also []uint64) error {
	return q.do(false, func(ctx context.Context, st jetstream.Stream) error {
		if before > 1 {
			if err := st.Purge(ctx, jetstream.WithPurgeSequence(before)); err != nil {
				return err
			}
		}
		for _, seq := range also {
			if err := st.DeleteMsg(ctx, seq); err != nil {
				if _, gone := st.GetMsg(ctx, seq); !errors.Is(gone, jetstream.ErrMsgNotFound) {
					return err
				}
			}
		}
		return nil
	})
}
