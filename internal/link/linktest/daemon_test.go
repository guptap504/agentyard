package linktest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"os"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

var (
	seedFlag = flag.Uint64("seed", 0, "run with this seed, as a failure names it (0: a new one)")
	long     = flag.Duration("long", 0, "how long each of the random tests goes on, a seed after the other")
	strict   = flag.Bool("strict", false, "also run what this link is known to get wrong (flaws)")
)

// flawed says whether the link is known to get what wrong, and logs why.
func flawed(t testing.TB, what string) bool {
	why, ok := flaws[what]
	if !ok || *strict {
		return false
	}
	t.Helper()
	t.Logf("known to be wrong (%s): %s", what, why)
	return true
}

// whole leaves the test out if the link is known to fail it.
func whole(t *testing.T) {
	t.Helper()
	if why, ok := flaws[t.Name()]; ok && !*strict {
		t.Skip("known to be wrong: " + why)
	}
}

// seeded runs f with a seed of its own, which its failure names; with -long,
// with one after another for that long.
func seeded(t *testing.T, f func(t *testing.T, r *rand.Rand)) {
	t.Helper()
	name := t.Name()
	for at, seed := time.Now(), cmp.Or(*seedFlag, rand.Uint64N(1e9)+1); ; seed++ {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			defer func() {
				if t.Failed() {
					t.Logf("again: go test ./internal/link/linktest -run '^%s$' -seed %d", name, seed)
				}
			}()
			f(t, rand.New(rand.NewPCG(seed, 1)))
		})
		if t.Failed() || time.Since(at) >= *long {
			return
		}
	}
}

// pick is one of n sizes: for -short, as usual, and for -long.
func pick(short, usual, long_ int) int {
	switch {
	case testing.Short():
		return short
	case *long > 0:
		return long_
	}
	return usual
}

// msg is one message that must arrive. Its text is all that it says.
type msg struct{ From, To, What, ID, Text string }

func (m msg) String() string { return m.What + " " + m.ID + " from " + m.From + " to " + m.To }

// arrival is what became of a message where it was sent to.
type arrival struct {
	times int // it was taken or refused; busy doesn't count
	nth   int // the order of its first time
	text  string
	mine  string // what it's called there
}

// book is what a daemon has on its disk: it outlives the link's stops.
type book struct {
	name string
	mu   sync.Mutex
	got  map[string]*arrival // by who sent it and what it is
	said map[string][]string // by whom it went to and what it is: how Acked and Failed told of it
	ups  []change
	// what came without being kept
	progress []link.ProgressParams
	steps    []string
	told     map[string]bool // Forwarding
	agents   map[string][]string
	cards    map[string][]link.Card
	shares   func(host string, owner bool) []link.Card
	n        int
	late     []string // calls after the link had ended
	wrong    []string // what no test lets pass

	disk func(record) // nil, or keeps what happens, for a daemon that's killed (locked)

	forwards atomic.Bool

	// How it behaves. All but reply run with nothing locked.
	reply  bool                                 // it answers each task
	answer func(host, what, id string) error    // nil: takes all
	peek   func(host string, cards []link.Card) // sees each list of cards (locked)
	hears  func(what, id string)
	raw    func(params any)                                    // sees each message (locked)
	ask    func(ctx context.Context, what string) (any, error) // control, login, browse
}

type change struct {
	host string
	up   bool
	at   time.Time
}

func newBook(name string) *book {
	b := &book{name: name, got: map[string]*arrival{}, said: map[string][]string{}, told: map[string]bool{}, agents: map[string][]string{}, cards: map[string][]link.Card{}}
	b.forwards.Store(true)
	return b
}

// local is a book as one life of the link sees it.
type local struct {
	*book
	d    *daemon
	over atomic.Bool
}

func (l *local) note(call string) {
	if l.over.Load() {
		l.mu.Lock()
		l.late = append(l.late, call)
		l.mu.Unlock()
	}
}

func (l *local) take(host, what, id, text string) (string, error) {
	l.note(what + " " + id)
	l.mu.Lock()
	answer := l.answer
	l.mu.Unlock()
	var err error
	if answer != nil {
		if err = answer(host, what, id); err != nil {
			if we, ok := errors.AsType[*wire.Error](err); ok && link.Retryable(we) {
				return "", err
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	key := host + " " + what + " " + id
	a := l.got[key]
	if a == nil {
		a = &arrival{nth: l.n, text: text, mine: fmt.Sprintf("t-%d", l.n)}
		l.got[key] = a
		if what == "task" && err == nil && l.reply {
			l.d.postLocked(l.replyTo(host, id, a.mine, text))
		}
	}
	a.times++
	l.write(record{Kind: "got", Key: key, Text: text, Mine: a.mine, Refused: err != nil})
	return a.mine, err
}

func (b *book) replyTo(host, id, mine, text string) msg {
	return msg{b.name, host, "reply", id, "completed " + mine + " done: " + strings.ToValidUTF8(text[:min(len(text), 40)], "")}
}

func taskText(p link.TaskParams) string { return p.From + " → " + p.To + ": " + p.Text }

func (l *local) see(p any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.raw != nil {
		l.raw(p)
	}
}

func (l *local) Task(host string, p link.TaskParams) (link.TaskAck, error) {
	l.see(p)
	if want := "tr-" + p.TaskID + "@" + host; p.Trace.Local != want && l.raw == nil {
		l.bad("task %s came with the trace %q, not %q", p.TaskID, p.Trace.Local, want)
	}
	id, err := l.take(host, "task", p.TaskID, taskText(p))
	return link.TaskAck{TaskID: id, Status: wire.TaskSubmitted}, err
}

func (l *local) Cancel(host string, p link.CancelParams) error {
	l.see(p)
	_, err := l.take(host, "cancel", p.TaskID, p.Why)
	return err
}

func replyText(p link.ReplyParams) string { return p.Status + " " + p.RemoteID + " " + p.Summary }

func (l *local) Reply(host string, p link.ReplyParams) error {
	l.see(p)
	_, err := l.take(host, "reply", p.TaskID, replyText(p))
	return err
}

func (l *local) Kill(host string, p link.KillParams) error {
	id, from, _ := strings.Cut(p.Trace.Local, "@")
	if from != host {
		l.bad("a kill of %q came from %s", p.Trace.Local, host)
	}
	_, err := l.take(host, "kill", id, "")
	return err
}

func (l *local) bad(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.wrong = append(l.wrong, fmt.Sprintf(format, args...))
}

func (l *local) Acked(host, method string, params, result json.RawMessage) {
	how := "ok"
	if method == link.MethodTask {
		var a link.TaskAck
		if err := json.Unmarshal(result, &a); err != nil {
			l.bad("a task's ack is %q", result)
		}
		how += " " + a.TaskID
	}
	l.hear(host, method, params, how)
}

func (l *local) Failed(host, method string, params json.RawMessage, e *wire.Error) {
	l.hear(host, method, params, "refused "+e.Message)
}

func (b *book) write(r record) {
	if b.disk != nil {
		b.disk(r)
	}
}

func (l *local) hear(host, method string, params json.RawMessage, how string) {
	var p struct {
		TaskID string     `json:"task_id"`
		Trace  link.Trace `json:"trace"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		l.bad("%s: %v", method, err)
	}
	id := p.TaskID
	if method == link.MethodKill {
		id = p.Trace.ID
	}
	l.note("the answer to " + method + " " + id)
	if l.hears != nil {
		l.hears(method, id)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	key := host + " " + method + " " + id
	l.said[key] = append(l.said[key], how)
	l.write(record{Kind: "said", Key: key, Text: how})
}

func (l *local) Progress(_ string, p link.ProgressParams) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.progress = append(l.progress, p)
}

func (l *local) Step(host string, p link.StepParams) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.steps = append(l.steps, host+" "+p.Agent+" "+p.Step)
}

func (l *local) asked(ctx context.Context, what string) (any, error) {
	l.note(what)
	l.mu.Lock()
	ask := l.ask
	l.mu.Unlock()
	if ask == nil {
		return nil, errors.New(l.name + " wasn't to be asked for " + what)
	}
	return ask(ctx, what)
}

func (l *local) Control(ctx context.Context, host string, p link.ControlParams) (any, error) {
	return l.asked(ctx, "control "+host+" "+p.Method+" "+string(p.Params))
}

func (l *local) Login(ctx context.Context, host string, p link.LoginParams) (r link.LoginResult, err error) {
	v, err := l.asked(ctx, "login "+host+" "+p.Harness)
	if err == nil {
		r.AccessToken = v.(string)
	}
	return r, err
}

func (l *local) Browse(ctx context.Context, host string, c wire.BrowseCall) (a wire.BrowseAnswer, err error) {
	v, err := l.asked(ctx, "browse "+host+" "+c.Agent)
	if err == nil {
		a.Text = v.(string)
	}
	return a, err
}

func (l *local) Forwards(string) bool { return l.forwards.Load() }
func (l *local) Forwarding(host string, on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.told[host] = on
}

func (l *local) Cards(host string, owner bool) []link.Card {
	l.mu.Lock()
	shares := l.shares
	l.mu.Unlock()
	if shares == nil {
		return nil
	}
	return shares(host, owner)
}

func (l *local) PeerCards(host string, cards []link.Card) {
	l.note("cards")
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cards[host] = cards
	if l.peek != nil {
		l.peek(host, cards)
	}
}

func (l *local) Agents() []string { return []string{l.name + "-one", l.name + "-two"} }
func (l *local) PeerAgents(host string, names []string, _ bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.agents[host] = names
}

func (l *local) Account(context.Context, string, bool, connectors.FarCall) (connectors.FarAnswer, error) {
	return connectors.FarAnswer{}, nil
}

func (l *local) LinkChanged(host string, up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ups = append(l.ups, change{host, up, time.Now()})
}

// downs is how often a link with host went down since at.
func (b *book) downs(host string, since time.Time) (n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.ups {
		if c.host == host && !c.up && c.at.After(since) {
			n++
		}
	}
	return n
}

// daemon is one of the computers: a book and a folder, and a link that can be
// ended and begun again on them.
type daemon struct {
	*book
	t    *testing.T
	net  *network
	id   string // its computer's
	self string // what it calls itself
	dir  string
	tune []func(*link.Options)
	log  logs

	hmu   sync.Mutex
	hosts []config.Host

	lmu  sync.Mutex
	m    *link.Manager
	life *local
	stop func()

	posts []msg // all that were posted; under book.mu
	queue [4][]msg
	more  *sync.Cond // on book.mu
}

// add makes a daemon that links with hosts, each "b" for one that links in,
// or ">b" for one that it dials. It isn't started.
func (n *network) add(t *testing.T, name string, hosts ...string) *daemon {
	t.Helper()
	d := &daemon{book: newBook(name), t: t, net: n, id: "computer-" + name, self: name, dir: testkit.ShortDir(t), tune: []func(*link.Options){steady}}
	d.more = sync.NewCond(&d.book.mu)
	d.hosts = hostsOf(hosts...)
	n.mu.Lock()
	n.at[name] = d
	n.mu.Unlock()
	t.Cleanup(func() {
		d.close()
		if t.Failed() {
			t.Logf("%s's log ends:\n%s", name, d.log.tail(12))
		}
	})
	return d
}

func hostsOf(hosts ...string) (out []config.Host) {
	for _, h := range hosts {
		if to, dials := strings.CutPrefix(h, ">"); dials {
			out = append(out, config.Host{Name: to, URL: "ssh://" + to})
		} else {
			out = append(out, config.Host{Name: h, ID: "computer-" + h})
		}
	}
	return out
}

func (d *daemon) setHosts(hosts ...config.Host) {
	d.hmu.Lock()
	defer d.hmu.Unlock()
	d.hosts = hosts
}

// open begins the link, as the daemon's start would.
func (d *daemon) open() error {
	l := &local{book: d.book, d: d}
	o := link.Options{
		Self: func() string { return d.self }, ID: func() string { return d.id },
		Hosts: func() []config.Host { d.hmu.Lock(); defer d.hmu.Unlock(); return slices.Clone(d.hosts) },
		Local: l, Log: slog.New(slog.NewTextHandler(&d.log, &slog.HandlerOptions{Level: slog.LevelDebug})), Dial: d.net.dialer(d.name),
		Build: link.Build{ID: d.name, Version: "1", Platform: "test/test"},
	}
	for _, f := range d.tune {
		f(&o)
	}
	shut, err := openStore(d.dir, &o)
	if err != nil {
		return err
	}
	m, err := link.New(o)
	if err != nil {
		shut()
		return err
	}
	sock := link.SocketPath(d.dir)
	ln, err := listen.Unix(sock)
	if err != nil {
		shut()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { m.Serve(ctx, ln) })
	wg.Go(func() { m.Run(ctx) })
	var posting sync.WaitGroup
	for i := range d.queue {
		posting.Go(func() { d.pump(ctx, m, i) })
	}
	d.lmu.Lock()
	defer d.lmu.Unlock()
	d.m, d.life = m, l
	d.stop = func() {
		cancel()
		d.book.mu.Lock()
		d.more.Broadcast()
		d.book.mu.Unlock()
		within(d.t, 15*time.Second, d.name+"'s link to end", func() { wg.Wait(); ended(m); posting.Wait() })
		l.over.Store(true)
		if err := shut(); err != nil {
			d.t.Errorf("%s: closing its store: %v", d.name, err)
		}
		os.Remove(sock)
	}
	return nil
}

func (d *daemon) start() *daemon {
	d.t.Helper()
	if err := d.open(); err != nil {
		d.t.Fatalf("%s: %v", d.name, err)
	}
	return d
}

// close ends the link, if there's one.
func (d *daemon) close() {
	d.lmu.Lock()
	stop := d.stop
	d.stop, d.m = nil, nil
	d.lmu.Unlock()
	if stop != nil {
		stop()
	}
}

func (d *daemon) link() *link.Manager {
	d.lmu.Lock()
	defer d.lmu.Unlock()
	return d.m
}

func (d *daemon) up(host string) bool {
	m := d.link()
	if m == nil {
		return false
	}
	up, _ := m.Up(host)
	return up
}

func (d *daemon) lastError(host string) string {
	if m := d.link(); m != nil {
		for _, s := range m.Status() {
			if s.Host == host {
				return s.LastError
			}
		}
	}
	return ""
}

// waiting is how much is kept for host.
func (d *daemon) waiting(host string) int {
	if m := d.link(); m != nil {
		for _, s := range m.Status() {
			if s.Host == host {
				return s.Outbox
			}
		}
	}
	return 0
}

// post has a message sent: now, or by a later life of the link, and until the
// link says that it has it. Those of one task go in their order.
func (d *daemon) post(m msg) {
	d.book.mu.Lock()
	defer d.book.mu.Unlock()
	d.postLocked(m)
}

func (d *daemon) postLocked(m msg) {
	d.posts = append(d.posts, m)
	i := shard(m, len(d.queue))
	d.queue[i] = append(d.queue[i], m)
	d.more.Broadcast()
}

// shard is the queue of n that m goes in: that of its task.
func shard(m msg, n int) int {
	h := fnv.New32a()
	h.Write([]byte(m.To + " " + m.ID))
	return int(h.Sum32() % uint32(n))
}

func (d *daemon) pump(ctx context.Context, m *link.Manager, i int) {
	for {
		d.book.mu.Lock()
		for len(d.queue[i]) == 0 && ctx.Err() == nil {
			d.more.Wait()
		}
		if ctx.Err() != nil {
			d.book.mu.Unlock()
			return
		}
		next := d.queue[i][0]
		d.write(record{Kind: "sending", Msg: &next})
		d.book.mu.Unlock()
		if err := send(m, next); err != nil {
			fmt.Fprintf(&d.log, "level=WARN msg=%q\n", fmt.Sprint("not sent: ", next, ": ", err))
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
			continue
		}
		d.book.mu.Lock()
		d.queue[i] = d.queue[i][1:]
		d.write(record{Kind: "kept", Msg: &next})
		d.book.mu.Unlock()
	}
}

// send has the link take a message.
func send(m *link.Manager, x msg) error {
	switch x.What {
	case "task":
		from, rest, _ := strings.Cut(x.Text, " → ")
		to, text, _ := strings.Cut(rest, ": ")
		return m.SendTask(x.To, link.TaskParams{TaskID: x.ID, From: from, To: to, Text: text, Trace: link.Trace{Local: "tr-" + x.ID}, Hop: 1, TraceTasks: 1, Created: time.Unix(1_800_000_000, 0).UTC()})
	case "cancel":
		return m.SendCancel(x.To, x.ID, x.Text)
	case "reply":
		f := strings.SplitN(x.Text, " ", 3)
		return m.SendReply(x.To, link.ReplyParams{TaskID: x.ID, Status: f[0], RemoteID: f[1], Summary: f[2], TraceTasks: 1})
	case "kill":
		return m.SendKill(x.To, x.ID)
	}
	panic(x.What)
}

func (d *daemon) task(to, id, text string) {
	d.post(msg{d.name, to, "task", id, "web → api: " + text})
}

// settle waits until all that was posted has arrived and its sender has heard
// of it, for as long as something still moves, and checks it: once each, as
// it was sent, in order for its task, and nothing that wasn't sent.
func (n *network) settle(t *testing.T) {
	t.Helper()
	still := testkit.Patience(20 * time.Second)
	for last, at := -1, time.Now(); ; time.Sleep(5 * time.Millisecond) {
		open, moved := n.open()
		if len(open) == 0 {
			break
		}
		if moved != last {
			last, at = moved, time.Now()
		}
		if time.Since(at) > still {
			t.Errorf("nothing moves any more, and %d messages are open:\n  %s", len(open), strings.Join(open[:min(len(open), 12)], "\n  "))
			break
		}
	}
	time.Sleep(150 * time.Millisecond) // for what comes twice
	n.check(t)
}

func (n *network) all() []*daemon {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []*daemon
	for _, d := range n.at {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b *daemon) int { return strings.Compare(a.name, b.name) })
	return out
}

// open are the messages that haven't arrived, or whose sender hasn't heard;
// moved changes whenever one does.
func (n *network) open() (open []string, moved int) {
	for _, d := range n.all() {
		d.book.mu.Lock()
		posts, said := slices.Clone(d.posts), map[string]bool{}
		for k, v := range d.said {
			said[k] = true
			moved += len(v)
		}
		for _, a := range d.got {
			moved += a.times
		}
		d.book.mu.Unlock()
		for _, m := range posts {
			n.mu.Lock()
			to := n.at[m.To]
			n.mu.Unlock()
			to.book.mu.Lock()
			a := to.got[m.From+" "+m.What+" "+m.ID]
			to.book.mu.Unlock()
			switch {
			case a == nil:
				open = append(open, m.String()+" hasn't arrived")
			case !said[m.To+" "+m.What+" "+m.ID]:
				open = append(open, m.String()+" arrived, and its sender hasn't heard")
			}
		}
	}
	return open, moved + int(n.bytes.Load()>>20) // a large one moves too, and a ping isn't a thing that does
}

func (n *network) check(t *testing.T) {
	t.Helper()
	var bad []string
	// This link may go on for a moment after its end, and does again after the
	// start what it did then.
	_, known := flaws["TestStoppedWhileAtATask"]
	late := func(d *daemon, what string) bool { return known && !*strict && slices.Contains(d.late, what) }
	wrong := func(format string, args ...any) { bad = append(bad, fmt.Sprintf(format, args...)) }
	all := map[string]msg{} // by where it went, from whom and what it is
	for _, d := range n.all() {
		d.book.mu.Lock()
		for _, m := range d.posts {
			all[m.To+" "+m.From+" "+m.What+" "+m.ID] = m
		}
		d.book.mu.Unlock()
	}
	for _, d := range n.all() {
		d.book.mu.Lock()
		for key, a := range d.got {
			m, ok := all[d.name+" "+key]
			switch {
			case !ok:
				wrong("%s got %q, which nobody sent", d.name, key)
				continue
			case a.times != 1 && !n.takenTwice && !late(d, m.What+" "+m.ID):
				wrong("%s arrived %d times", m, a.times)
			case a.text != m.Text:
				wrong("%s says %.80q (%d bytes), not %.80q (%d bytes)", m, a.text, len(a.text), m.Text, len(m.Text))
			}
			if task := d.got[strings.Replace(key, " cancel ", " task ", 1)]; m.What == "cancel" && task != nil && task.nth > a.nth {
				wrong("%s arrived before its task", m)
			}
		}
		for key, how := range d.said {
			host, what, _ := strings.Cut(key, " ")
			m, ok := all[host+" "+d.name+" "+what]
			if !ok {
				wrong("%s heard of %q, which it didn't send", d.name, key)
				continue
			}
			if len(slices.Compact(slices.Clone(how))) != 1 || len(how) > 1 && !n.toldTwice && !late(d, "the answer to "+m.What+" "+m.ID) {
				wrong("%s: its sender heard %d times: %.200q", m, len(how), how)
			}
			if mine, ok := strings.CutPrefix(how[0], "ok "); ok {
				to := n.at[m.To]
				if to != d {
					to.book.mu.Lock()
				}
				if a := to.got[d.name+" "+what]; a != nil && a.mine != mine {
					wrong("%s is called %s there, and its sender heard %s", m, a.mine, mine)
				}
				if to != d {
					to.book.mu.Unlock()
				}
			}
		}
		for _, w := range d.wrong {
			wrong("%s: %s", d.name, w)
		}
		if len(d.late) > 0 && (!known || *strict) {
			wrong("%s was called after its link had ended: %.300q", d.name, d.late)
		}
		d.book.mu.Unlock()
	}
	if len(bad) > 0 {
		t.Errorf("%d things are wrong:\n  %s", len(bad), strings.Join(bad[:min(len(bad), 15)], "\n  "))
	}
}

// pair is a, which dials b, and b.
func pair(t *testing.T) (n *network, a, b *daemon) {
	t.Helper()
	n = newNetwork()
	return n, n.add(t, "a", ">b"), n.add(t, "b", "a")
}

// quickly has links that are soon given up, for a test whose lines go silent.
func quickly(ds ...*daemon) {
	for _, d := range ds {
		d.tune = append(d.tune, quick)
	}
}

func linked(t *testing.T, a, b *daemon) {
	t.Helper()
	until(t, 20*time.Second, "the link of "+a.name+" and "+b.name, func() bool { return a.up(b.name) && b.up(a.name) })
}

func until(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	d = testkit.Patience(d)
	for end := time.Now().Add(d); !ok(); time.Sleep(3 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited %s for %s", d, what)
		}
	}
}

// within fails the test, with what all goroutines do, if f takes longer.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	d = testkit.Patience(d)
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		var b bytes.Buffer
		pprof.Lookup("goroutine").WriteTo(&b, 1)
		t.Fatalf("waited %s for %s\n%s", d, what, b.String())
	}
}

// logs is a log that's kept in memory.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) > 5000 {
		l.lines = append(l.lines[:0:0], l.lines[2500:]...)
	}
	l.lines = append(l.lines, string(p))
	return len(p), nil
}

func (l *logs) tail(n int) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines[max(0, len(l.lines)-n):], "")
}

// warned returns the lines that warn or worse.
func (l *logs) warned() (out []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.lines {
		if strings.Contains(s, "level=WARN") || strings.Contains(s, "level=ERROR") {
			out = append(out, s)
		}
	}
	return out
}
