package link

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/wire"
)

// MaxMessage is the largest message that's kept: what the message server
// takes, less room for what it adds.
const MaxMessage = wire.DefaultMaxLine - 4096

// ErrTooLarge is a message over MaxMessage.
type ErrTooLarge struct{ Size int }

func (e *ErrTooLarge) Error() string {
	return fmt.Sprintf("the message is %.1f MiB, over the link's %d MiB cap: send a reference (a path, a commit or a URL) instead", float64(e.Size)/(1<<20), wire.DefaultMaxLine>>20)
}

const (
	// maxFlying is how much may be on its way at once. The link's messages
	// for now wait behind it.
	maxFlying = 32 << 20
	// A task isn't taken any more when this much of the queue is used: how
	// those sent before it ended must still fit.
	maxTasksBytes = bus.QueueBytes / 4 * 3
	maxTasks      = bus.QueueMessages / 4 * 3
)

// outgoing is the kept messages for one host: in its bus.Queue until the
// host has answered each. They go out in order, many at once; only those
// about one task wait for each other.
type outgoing struct {
	host   string
	window int
	log    *slog.Logger
	acked  func(method string, params, result json.RawMessage)
	failed func(method string, params json.RawMessage, e *wire.Error)

	putting sync.Mutex // one at a time, so that they're in items in the queue's order
	q       *bus.Queue
	b       *bus.Bus
	loaded  bool // what was in the queue at the start is in items

	mu      sync.Mutex
	change  *sync.Cond
	over    bool
	s       *session
	last    int // item.n
	seq     uint64
	items   map[int]*item
	byKey   map[string]*item
	lanes   map[string]*item // the last one about a task, and the last kill of a trace
	ready   itemHeap
	size    int64 // of items
	flying  int
	flyingB int64
	telling map[string]*item     // by key: answered, and their sender is being told
	done    map[uint64]time.Time // their sender knows, and they're still in the queue
	resends int64

	trim chan struct{}
	end  chan struct{}
	all  sync.WaitGroup
}

// item is one message.
type item struct {
	n      int // its place among all
	seq    uint64
	key    string
	method string
	task   string // what it's about, "" for a kill
	trace  string
	size   int
	at     time.Time

	state  state
	before int     // how many it waits for
	after  []*item // those that wait for it
	sent   int
	busy   int
	params json.RawMessage // while it's on its way
}

type state int

const (
	waiting state = iota // for others, or a moment as the host was busy
	ready
	flying
)

type itemHeap []*item

func (h itemHeap) Len() int           { return len(h) }
func (h itemHeap) Less(i, j int) bool { return h[i].n < h[j].n }
func (h itemHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *itemHeap) Push(x any)        { *h = append(*h, x.(*item)) }
func (h *itemHeap) Pop() any {
	old := *h
	it := old[len(old)-1]
	*h = old[:len(old)-1]
	return it
}

func newOutgoing(b *bus.Bus, host string, window int, log *slog.Logger) *outgoing {
	o := &outgoing{host: host, window: window, log: log, b: b, q: b.Queue(host), items: map[int]*item{}, byKey: map[string]*item{}, lanes: map[string]*item{},
		telling: map[string]*item{}, done: map[uint64]time.Time{}, trim: make(chan struct{}, 1), end: make(chan struct{})}
	o.change = sync.NewCond(&o.mu)
	return o
}

// start begins to read what the queue has, and to send it.
func (o *outgoing) start() {
	o.all.Go(o.send)
	o.all.Go(o.tidy)
}

// stop ends it. What's answered is then off the disk, or its sender would be
// told again after the next start.
func (o *outgoing) stop() {
	o.mu.Lock()
	o.over, o.s = true, nil
	o.change.Broadcast()
	o.mu.Unlock()
	close(o.end)
	o.all.Wait()
}

// The headers of a message in the queue.
const (
	hdrKey   = "Key"
	hdrTask  = "Task"
	hdrTrace = "Trace"
)

// put keeps a message, and queues it. One whose key is queued already is the
// same one.
func (o *outgoing) put(key, method, task, trace string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if len(raw) > MaxMessage {
		return &ErrTooLarge{Size: len(raw)}
	}
	o.putting.Lock()
	defer o.putting.Unlock()
	if !o.loaded {
		if err := o.load(); err != nil {
			return err
		}
	}
	o.mu.Lock()
	_, queued := o.byKey[key]
	n, size := len(o.items), o.size
	o.mu.Unlock()
	if queued {
		return nil
	}
	full := fmt.Errorf("%d messages (%d MiB) wait for %s already, and no more are kept for a machine that's away: %w", n, size>>20, o.host, bus.ErrFull)
	if method == MethodTask && (n >= maxTasks || size+int64(len(raw)) > maxTasksBytes) {
		return full
	}
	head := map[string]string{hdrKey: key, hdrTask: task, hdrTrace: trace}
	seq, err := o.q.Put(method, head, raw)
	if errors.Is(err, bus.ErrReopened) {
		if err = o.load(); err == nil {
			seq, err = o.q.Put(method, head, raw)
		}
	}
	switch {
	case errors.Is(err, bus.ErrFull):
		return full
	case err != nil:
		return err
	}
	o.mu.Lock()
	o.add(bus.Kept{Seq: seq, What: method, Header: head, Size: len(raw), At: time.Now()})
	o.mu.Unlock()
	return nil
}

// load matches items with what's in the queue: at the start, and when the
// store was opened again, as what it has then may be less. Callers hold
// putting.
func (o *outgoing) load() error {
	list, err := o.q.List()
	if err != nil {
		return err
	}
	o.mu.Lock()
	was := o.byKey
	lost := maps.Clone(was)
	o.seq, o.done = 0, map[uint64]time.Time{}
	for _, k := range list {
		key := k.Header[hdrKey]
		o.seq = k.Seq
		switch it := was[key]; {
		case it != nil && lost[key] != nil:
			it.seq = k.Seq
			delete(lost, key)
		case o.telling[key] != nil:
			o.telling[key].seq = k.Seq
		case it != nil || o.loaded:
			// There twice, answered, or one whose sender was told that it
			// couldn't be kept.
			o.done[k.Seq] = time.Time{}
		default:
			o.add(k)
		}
	}
	o.loaded = true
	o.mu.Unlock()
	o.kickTrim()
	for _, it := range lost {
		o.lost(it)
	}
	return nil
}

// lost is that the store doesn't have a message any more.
func (o *outgoing) lost(it *item) {
	o.finish(it, answer{Error: &wire.Error{Code: codeLost, Message: "it was lost on this computer, maybe before " + o.host + " had it: the store of the messages for other machines was damaged"}})
}

// add queues a message that's in the queue on disk. Callers hold mu.
func (o *outgoing) add(k bus.Kept) {
	o.last++
	it := &item{n: o.last, seq: k.Seq, key: k.Header[hdrKey], method: k.What, task: k.Header[hdrTask], trace: k.Header[hdrTrace], size: k.Size, at: k.At}
	wait := func(for_ *item) {
		if for_ != nil {
			for_.after = append(for_.after, it)
			it.before++
		}
	}
	if it.method == MethodKill {
		// What it's to end must be there.
		for _, x := range o.items {
			if x.trace == it.trace {
				wait(x)
			}
		}
		o.lanes["kill "+it.trace] = it
	} else {
		wait(o.lanes[it.lane()])
		o.lanes[it.lane()] = it
		if it.trace != "" {
			wait(o.lanes["kill "+it.trace])
		}
	}
	o.items[it.n], o.byKey[it.key] = it, it
	o.size += int64(it.size)
	o.seq = it.seq
	if it.before == 0 {
		o.makeReady(it)
	}
}

// lane is the same for messages that are to stay in order. A reply is about
// a task of the other end's, whose name may be that of one of ours.
func (it *item) lane() string {
	switch it.method {
	case MethodKill:
		return "kill " + it.trace
	case MethodReply:
		return "reply " + it.task
	}
	return "task " + it.task
}

func (o *outgoing) makeReady(it *item) {
	it.state = ready
	heap.Push(&o.ready, it)
	o.change.Broadcast()
}

// on sends over s from now on (nil: the link is down). What was on its way
// and isn't answered goes again.
func (o *outgoing) on(s *session) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.s = s
	o.flying, o.flyingB = 0, 0
	for _, it := range o.items {
		if it.state == flying {
			it.params = nil
			o.makeReady(it)
		}
	}
	o.change.Broadcast()
}

// off is that s has ended.
func (o *outgoing) off(s *session) {
	o.mu.Lock()
	mine := o.s == s
	o.mu.Unlock()
	if mine {
		o.on(nil)
	}
}

// send sends what's ready while there's a link.
func (o *outgoing) send() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for {
		for !o.over && (o.s == nil || len(o.ready) == 0 || o.flying >= o.window || o.flying > 0 && o.flyingB+int64(o.ready[0].size) > maxFlying) {
			o.change.Wait()
		}
		if o.over {
			return
		}
		it, s := heap.Pop(&o.ready).(*item), o.s
		if o.items[it.n] != it {
			continue // lost meanwhile, with the store
		}
		it.state = flying
		if it.sent++; it.sent > 1 {
			o.resends++
		}
		o.flying++
		o.flyingB += int64(it.size)
		seq := it.seq
		o.mu.Unlock()
		params, err := o.q.Get(seq)
		o.mu.Lock()
		if o.s != s || it.state != flying {
			continue // it's ready again, for the next link
		}
		if err != nil { // the store is in trouble, or was: then the place is another
			o.land(it)
			o.again(it, time.Second)
			continue
		}
		if params == nil {
			o.mu.Unlock()
			o.lost(it)
			o.mu.Lock()
			continue
		}
		it.params = params
		m := &nats.Msg{Subject: bus.To(s.id, s.me, it.method), Reply: s.inbox + "." + strconv.Itoa(it.n), Data: params}
		o.mu.Unlock()
		_ = s.nc.PublishMsg(m) // it fails only as the link ends
		o.mu.Lock()
	}
}

// land takes it off what's on its way. Callers hold mu.
func (o *outgoing) land(it *item) {
	it.state, it.params = waiting, nil
	o.flying--
	o.flyingB -= int64(it.size)
	o.change.Broadcast()
}

// again makes it ready after a while. Callers hold mu.
func (o *outgoing) again(it *item, after time.Duration) {
	time.AfterFunc(after, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.items[it.n] == it && it.state == waiting && it.before == 0 {
			o.makeReady(it)
		}
	})
}

// A host that's too busy for a message is sent it again after busyFirst, and
// then each time after twice as long, up to busyMost.
const (
	busyFirst = 100 * time.Millisecond
	busyMost  = 2 * time.Second
)

// answered takes the answer to one of ours.
func (m *Manager) answered(s *session, msg *nats.Msg) {
	if !m.begin() {
		return
	}
	defer m.busy.Done()
	p := m.peer(s.peer)
	n, err := strconv.Atoi(what(msg))
	if p == nil || err != nil {
		return
	}
	o := p.out
	a := answer{Error: &wire.Error{Code: CodeBusy}} // nobody there took it
	if msg.Header.Get("Status") == "" {
		a = readAnswer(msg)
	}
	o.mu.Lock()
	it := o.items[n]
	if it == nil || it.state != flying || o.s != s {
		o.mu.Unlock()
		return
	}
	if Retryable(a.Error) {
		o.land(it)
		o.again(it, min(busyFirst<<min(it.busy, 10), busyMost))
		it.busy++
		o.mu.Unlock()
		return
	}
	o.mu.Unlock()
	o.finish(it, a)
}

// finish lets go of a message that's answered, and tells its sender. It stays
// on the disk until the sender knows: should the daemon die before, it's sent,
// and answered, again.
func (o *outgoing) finish(it *item, a answer) {
	o.mu.Lock()
	if o.items[it.n] != it {
		o.mu.Unlock()
		return
	}
	delete(o.items, it.n)
	delete(o.byKey, it.key)
	if o.lanes[it.lane()] == it {
		delete(o.lanes, it.lane())
	}
	o.size -= int64(it.size)
	lost := a.Error != nil && a.Error.Code == codeLost
	if !lost {
		o.telling[it.key] = it
	}
	for _, x := range it.after {
		if x.before--; x.before == 0 {
			o.makeReady(x)
		}
	}
	params := it.params
	if it.state == flying {
		o.land(it)
	}
	o.mu.Unlock()
	if params == nil { // what it was about, if not what it said
		params = asJSON(CancelParams{Key: it.key, TaskID: it.task})
	}
	if a.Error != nil {
		o.log.Warn("link: refused by "+o.host, "method", it.method, "key", it.key, "error", a.Error.Message)
		o.failed(it.method, params, a.Error)
	} else {
		o.acked(it.method, params, a.Result)
	}
	if !lost {
		o.mu.Lock()
		if o.telling[it.key] == it {
			delete(o.telling, it.key)
		}
		o.done[it.seq] = time.Now()
		o.mu.Unlock()
	}
	o.kickTrim()
}

func (o *outgoing) kickTrim() {
	select {
	case o.trim <- struct{}{}:
	default:
	}
}

// Messages that are answered leave the disk together, as each time takes as
// long for one as for all before a place. Those behind one that isn't
// answered wait for it, for at most stragglersAfter: should the daemon die
// meanwhile, they're sent again, and only answered again.
const (
	tidyEvery       = 50 * time.Millisecond
	stragglersAfter = 5 * time.Second
)

// tidy takes the answered messages off the disk, and reads the queue again
// after the store was opened again.
func (o *outgoing) tidy() {
	o.stale()
	t := time.NewTicker(stragglersAfter / 2)
	defer t.Stop()
	for {
		select {
		case <-o.end:
			o.drop(0)
			return
		case <-o.trim:
			select {
			case <-o.end:
				o.drop(0)
				return
			case <-time.After(tidyEvery):
			}
		case <-t.C:
		}
		if !o.stale() {
			o.drop(stragglersAfter)
		}
	}
}

// drop takes the answered messages off the disk: those before all that
// aren't, and of the others those answered that long ago. It's tried again
// if it fails.
func (o *outgoing) drop(after time.Duration) {
	o.mu.Lock()
	before := o.seq + 1
	for _, it := range o.items {
		before = min(before, it.seq)
	}
	for _, it := range o.telling {
		before = min(before, it.seq)
	}
	var also []uint64
	some := false
	for seq, at := range o.done {
		some = some || seq < before
		if seq > before && time.Since(at) >= after {
			also = append(also, seq)
		}
	}
	o.mu.Unlock()
	if !some {
		before = 0
	}
	if !some && len(also) == 0 || o.q.Drop(before, also) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for seq := range o.done {
		if seq < before || slices.Contains(also, seq) {
			delete(o.done, seq)
		}
	}
}

// stale reads the queue again if it's to be, and says whether that's still
// to be done.
func (o *outgoing) stale() bool {
	o.putting.Lock()
	defer o.putting.Unlock()
	if o.loaded && !o.q.Reopened() {
		return false
	}
	if o.b.Trouble() != nil {
		return true
	}
	if err := o.load(); err != nil {
		o.log.Warn("link: the messages kept for "+o.host+" can't be read now", "error", err.Error())
		return true
	}
	return false
}

// waiting is how many messages aren't answered, and since when the oldest.
func (o *outgoing) waiting() (n int, oldest time.Time, resends int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	first := 0
	for _, it := range o.items {
		if first == 0 || it.n < first {
			first, oldest = it.n, it.at
		}
	}
	return len(o.items), oldest, o.resends
}
