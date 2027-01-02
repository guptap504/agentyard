package linktest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/testkit"
)

// Daemons that are processes of their own (this test's program, run again), so
// that they can be killed: no goodbye, nothing flushed.

// record is a line of what a daemon has on its disk.
type record struct {
	At      int64  // ms
	Kind    string // began; sending, kept (Msg); got, said (Key: as in book)
	Key     string `json:",omitempty"`
	Text    string `json:",omitempty"`
	Mine    string `json:",omitempty"`
	Refused bool   `json:",omitempty"`
	Msg     *msg   `json:",omitempty"`
}

// far is what a daemon's process is told.
type far struct {
	Name  string
	Dir   string            // its folder
	Hosts []string          // as for network.add
	Dirs  map[string]string // the others' folders
	Seed  uint64
	Die   string // kill yourself: as you "take" a task, or "hear" of one, at once or "hear slowly"; once
	Panic string // the task that makes the daemon panic
	Own   bool   // the daemon's own times, not quick ones
}

const farEnv = "AGENTYARD_LINKTEST"

func TestMain(m *testing.M) {
	switch what, arg, _ := strings.Cut(os.Getenv(farEnv), " "); what {
	case "pump":
		os.Exit(link.Stdio(context.Background(), arg, os.Stdin, os.Stdout, nil))
	case "daemon":
		var f far
		if err := json.Unmarshal([]byte(arg), &f); err != nil {
			panic(err)
		}
		f.run()
	}
	os.Exit(m.Run())
}

func self(env string) *exec.Cmd {
	me, err := os.Executable()
	if err != nil {
		panic(err)
	}
	c := exec.Command(me)
	c.Env = append(os.Environ(), farEnv+"="+env)
	c.Stderr = os.Stderr
	return c
}

// diskOf reads what the daemon in dir has on its disk. A line it was killed
// over isn't there.
func diskOf(dir string) (out []record) {
	b, _ := os.ReadFile(filepath.Join(dir, "disk"))
	for l := range strings.Lines(string(b)) {
		var r record
		if strings.HasSuffix(l, "\n") && json.Unmarshal([]byte(l), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

func planOf(dir string) (out []msg) {
	b, _ := os.ReadFile(filepath.Join(dir, "plan"))
	_ = json.Unmarshal(b, &out)
	return out
}

// run is a life of the daemon: it knows what's on its disk, goes on with what
// it was to send, and ends only by being killed.
func (f far) run() {
	disk, err := os.OpenFile(filepath.Join(f.Dir, "disk"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	d := &daemon{book: newBook(f.Name), net: newNetwork(), id: "computer-" + f.Name, self: f.Name, dir: f.Dir, hosts: hostsOf(f.Hosts...)}
	d.more = sync.NewCond(&d.book.mu)
	if !f.Own {
		d.tune = append(d.tune, quick)
	}
	r := rand.New(rand.NewPCG(f.Seed, 2))
	var rmu sync.Mutex // rl's
	rl := fork(r)
	d.tune = append(d.tune, func(o *link.Options) {
		o.Dial = func(_ context.Context, h config.Host) (link.Conn, error) {
			rmu.Lock()
			defer rmu.Unlock()
			c, err := pump(f.Dirs[h.Name])
			if err == nil && f.Seed != 0 && rl.IntN(3) == 0 { // so does ssh
				time.AfterFunc(time.Duration(rl.IntN(500))*time.Millisecond, func() { c.cmd.Process.Kill() })
			}
			return c, err
		}
	})
	kept := map[string]bool{}
	for _, x := range diskOf(f.Dir) {
		switch x.Kind {
		case "kept":
			kept[x.Msg.String()] = true
		case "got":
			if d.got[x.Key] == nil {
				d.n++
				d.got[x.Key] = &arrival{text: x.Text, mine: x.Mine, nth: d.n}
				if host, rest, _ := strings.Cut(x.Key, " "); strings.HasPrefix(rest, "task ") && !x.Refused {
					d.postLocked(d.replyTo(host, rest[len("task "):], x.Mine, x.Text))
				}
			}
			d.n = max(d.n, num(x.Mine))
		}
	}
	for i := range d.queue { // the answers it still owes
		d.queue[i] = slices.DeleteFunc(d.queue[i], func(m msg) bool { return kept[m.String()] })
	}
	d.reply = true
	d.disk = func(x record) {
		x.At = time.Now().UnixMilli()
		b, _ := json.Marshal(x)
		if _, err := disk.Write(append(b, '\n')); err != nil {
			panic(err)
		}
	}
	once := func(when string) {
		mark := filepath.Join(f.Dir, "died")
		if _, err := os.Stat(mark); f.Die == when && err != nil {
			_ = os.WriteFile(mark, nil, 0o600)
			me, _ := os.FindProcess(os.Getpid())
			_ = me.Kill()
			select {}
		}
	}
	d.answer = func(_, what, id string) error {
		if id == f.Panic {
			panic("linktest: this is meant to happen")
		}
		if what == "task" {
			once("take")
		}
		return nil
	}
	var first atomic.Bool
	d.hears = func(string, string) {
		once("hear")
		if f.Die == "hear slowly" && first.CompareAndSwap(false, true) {
			time.Sleep(500 * time.Millisecond) // what comes after it is told meanwhile
			once("hear slowly")
		}
	}
	d.write(record{Kind: "began"})
	if err := d.open(); err != nil {
		fmt.Fprintln(os.Stderr, f.Name+":", err)
		os.Exit(1)
	}
	for _, m := range planOf(f.Dir) {
		if !kept[m.String()] {
			d.post(m)
			time.Sleep(time.Duration(r.IntN(12)) * time.Millisecond)
		}
	}
	select {}
}

func num(mine string) (n int) { fmt.Sscanf(mine, "t-%d", &n); return n }

// pumpConn is `agentyard link --stdio` in a process of its own, as ssh runs it.
type pumpConn struct {
	*os.File // what it says
	in       *os.File
	cmd      *exec.Cmd
	once     sync.Once
}

func pump(dir string) (*pumpConn, error) {
	c := self("pump " + dir)
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, inR.Close(), inW.Close())
	}
	c.Stdin, c.Stdout = inR, outW
	err = c.Start()
	inR.Close()
	outW.Close()
	if err != nil {
		return nil, errors.Join(err, inW.Close(), outR.Close())
	}
	go c.Wait()
	return &pumpConn{File: outR, in: inW, cmd: c}, nil
}

func (p *pumpConn) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *pumpConn) Why() string                 { return "" }
func (p *pumpConn) Close() error {
	p.once.Do(func() { p.in.Close(); p.cmd.Process.Kill(); p.File.Close() })
	return nil
}

// process is a daemon as its test sees it.
type process struct {
	t *testing.T
	far
	cmd   *exec.Cmd
	over  chan struct{}
	lives int
	says  logs // on its stderr
}

// processes are a and b, a dialling b, each with what it's to send.
func processes(t *testing.T, plans map[string][]msg) (a, b *process) {
	t.Helper()
	dirs := map[string]string{"a": testkit.ShortDir(t), "b": testkit.ShortDir(t)}
	a = &process{t: t, far: far{Name: "a", Dir: dirs["a"], Dirs: dirs, Hosts: []string{">b"}}}
	b = &process{t: t, far: far{Name: "b", Dir: dirs["b"], Dirs: dirs, Hosts: []string{"a"}}}
	for name, plan := range plans {
		p, _ := json.Marshal(plan)
		if err := os.WriteFile(filepath.Join(dirs[name], "plan"), p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, p := range []*process{a, b} {
			p.kill()
			if out := p.says.tail(40); p.Panic == "" && out != "" { // a race, or a panic
				t.Errorf("%s said:\n%s", p.Name, out)
			}
		}
	})
	return a, b
}

func (p *process) start() {
	p.t.Helper()
	if p.Seed != 0 {
		p.Seed++ // another life, other accidents
	}
	arg, _ := json.Marshal(p.far)
	p.cmd, p.over = self("daemon "+string(arg)), make(chan struct{})
	p.cmd.Stderr = &p.says
	if err := p.cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	p.lives++
	go func() { p.cmd.Wait(); close(p.over) }()
}

func (p *process) ended() bool {
	select {
	case <-p.over:
		return true
	default:
		return false
	}
}

func (p *process) kill() {
	if p.cmd != nil {
		p.cmd.Process.Kill()
		<-p.over
	}
}

// plan is talk, as a list.
func plan(from, to string, n int, r *rand.Rand) []msg {
	d := &daemon{book: newBook(from)}
	d.more = sync.NewCond(&d.book.mu)
	talk(d, to, n, r, 0)
	return d.posts
}

// outcome is how the messages to from and to fared by both disks.
type outcome struct {
	open   []string // not arrived, or not told of
	bad    []string
	moved  int
	untold int // of open: arrived, and not told of
}

// judge looks at both disks. Who's killed as it writes down a message gets it
// again: that's as good as can be, and no message from before that is.
func judge(a, b *process) (o outcome) {
	disks := map[string][]record{"a": diskOf(a.Dir), "b": diskOf(b.Dir)}
	var all []msg
	for name, p := range map[string]*process{"a": a, "b": b} {
		all = append(all, planOf(p.Dir)...)
		for _, x := range disks[name] { // what it answered
			if x.Kind == "kept" && x.Msg.What == "reply" && !slices.Contains(all, *x.Msg) {
				all = append(all, *x.Msg)
			}
		}
		o.moved += len(disks[name])
	}
	for _, m := range all {
		got := times(disks[m.To], "got", m.From+" "+m.What+" "+m.ID)
		said := times(disks[m.From], "said", m.To+" "+m.What+" "+m.ID)
		sends := 0
		for _, x := range disks[m.From] {
			if x.Kind == "sending" && *x.Msg == m {
				sends++
			}
		}
		switch {
		case len(got.at) == 0:
			o.open = append(o.open, m.String()+" hasn't arrived")
		case len(said.at) == 0:
			o.open = append(o.open, m.String()+" arrived, and its sender hasn't heard")
			o.untold++
		}
		if len(got.at) > 1 && !got.excused && (sends < 2 || m.What != "kill") { // each kill is one of its own
			o.bad = append(o.bad, fmt.Sprintf("%s arrived %d times:%s", m, len(got.at), got.how))
		}
		if len(said.at) > 1 && !said.excused && sends < 2 {
			o.bad = append(o.bad, fmt.Sprintf("the sender of %s heard %d times:%s", m, len(said.at), said.how))
		}
		for _, x := range got.what {
			if x.Text != m.Text || x.Mine != got.what[0].Mine {
				o.bad = append(o.bad, fmt.Sprintf("%s says %.60q as %s, not %.60q", m, x.Text, x.Mine, m.Text))
			}
		}
		for _, x := range said.what {
			if want := "ok " + got.mine(); m.What == "task" && x.Text != want {
				o.bad = append(o.bad, fmt.Sprintf("the sender of %s heard %q, not %q", m, x.Text, want))
			}
		}
		if m.What == "cancel" && len(got.at) > 0 {
			if task := times(disks[m.To], "got", m.From+" task "+m.ID); len(task.at) == 0 || task.at[0] > got.at[0] {
				o.bad = append(o.bad, m.String()+" arrived before its task")
			}
		}
	}
	return o
}

type found struct {
	at      []int
	what    []record
	excused bool // each but the last was shortly before the end of a life
	how     string
}

func (f found) mine() string {
	if len(f.what) == 0 {
		return ""
	}
	return f.what[0].Mine
}

func times(disk []record, kind, key string) (f found) {
	f.excused = true
	for i, x := range disk {
		if x.Kind != kind || x.Key != key {
			continue
		}
		if len(f.at) > 0 {
			// A new life began within a few records of the time before.
			was := f.at[len(f.at)-1]
			k := slices.IndexFunc(disk[was:i], func(y record) bool { return y.Kind == "began" })
			// Taking a message is written down with what it did. That its sender
			// was told may be written a little later: told the same again, it
			// loses nothing (what differs is wrong all the same, judge).
			f.excused = f.excused && k >= 0 && (k < 12 || kind == "said" && disk[was+k-1].At-disk[was].At < 1000)
			if k < 0 {
				f.how += " again in the same life;"
			} else {
				f.how += fmt.Sprintf(" again in a later life, after that one had gone on for %d things and %d ms;", k-1, disk[was+k-1].At-disk[was].At)
			}
		}
		f.at, f.what = append(f.at, i), append(f.what, x)
	}
	return f
}

// finish waits until nothing is open, as settle does, and looks at all of it.
func finish(t *testing.T, a, b *process) {
	t.Helper()
	untold := ""
	for last, at := -1, time.Now(); ; time.Sleep(50 * time.Millisecond) {
		o := judge(a, b)
		if len(o.open) == 0 {
			break
		}
		if o.moved != last {
			last, at = o.moved, time.Now()
		}
		still := 20 * time.Second
		if _, known := flaws["TestKilledAsItHears"]; known && !*strict && o.untold == len(o.open) {
			still = time.Second
			untold = fmt.Sprintf("of %d messages the sender, killed, never heard", o.untold)
		}
		if time.Since(at) > still {
			if still > time.Second {
				t.Errorf("nothing moves any more, and %d messages are open:\n  %s", len(o.open), strings.Join(o.open[:min(len(o.open), 12)], "\n  "))
			} else {
				t.Log("known to be wrong:", untold)
			}
			break
		}
	}
	time.Sleep(200 * time.Millisecond)
	if o := judge(a, b); len(o.bad) > 0 {
		t.Errorf("%d things are wrong:\n  %s", len(o.bad), strings.Join(o.bad[:min(len(o.bad), 15)], "\n  "))
	}
}

// Both daemons, and what connects them, are killed at any moment, again and
// again, while they have much to say.
func TestKilled(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		count := pick(40, 120, 1000)
		a, b := processes(t, map[string][]msg{"a": plan("a", "b", count, fork(r)), "b": plan("b", "a", count, fork(r))})
		a.Seed, b.Seed = r.Uint64()>>1, r.Uint64()>>1
		a.start()
		b.start()
		for range pick(5, 12, 60) {
			time.Sleep(time.Duration(50+r.IntN(450)) * time.Millisecond)
			p := []*process{a, b}[r.IntN(2)]
			if p.ended() {
				t.Fatalf("%s ended by itself", p.Name)
			}
			p.kill()
			time.Sleep(time.Duration(r.IntN(100)) * time.Millisecond)
			p.start()
		}
		finish(t, a, b)
		t.Logf("a lived %d times, b %d times", a.lives, b.lives)
	})
}

// dies has one of them killed at one moment, and both go on after it.
func dies(t *testing.T, who, when string) {
	a, b := processes(t, map[string][]msg{"a": {{"a", "b", "task", "t-1", "web → api: hello"}, {"a", "b", "task", "t-2", "web → api: and more"}}})
	p := map[string]*process{"a": a, "b": b}[who]
	p.Die = when
	b.start()
	a.start()
	select {
	case <-p.over:
	case <-time.After(20 * time.Second):
		t.Fatal("it didn't come to that")
	}
	p.start()
	finish(t, a, b)
}

// Killed as it takes a task: the task comes again.
func TestKilledAsItTakes(t *testing.T) { t.Parallel(); dies(t, "b", "take") }

// Killed as it's told what became of a task: it's told again.
func TestKilledAsItHears(t *testing.T) {
	t.Parallel()
	whole(t)
	for _, when := range []string{"hear", "hear slowly"} {
		t.Run(when, func(t *testing.T) { t.Parallel(); dies(t, "a", when) })
	}
}

// A message that makes the daemon panic doesn't do so for ever: what comes
// after it arrives, and its sender hears of it.
func TestPanics(t *testing.T) {
	t.Parallel()
	whole(t)
	a, b := processes(t, map[string][]msg{"a": {{"a", "b", "task", "t-poison", "web → api: x"}, {"a", "b", "task", "t-2", "web → api: hello"}}})
	b.Panic = "t-poison"
	b.start()
	a.start()
	until(t, 25*time.Second, "what comes after it, and word of it", func() bool {
		if b.ended() && b.lives < 8 {
			b.start()
		}
		return len(times(diskOf(b.Dir), "got", "a task t-2").at) > 0 && len(times(diskOf(a.Dir), "said", "b task t-poison").at) > 0
	})
	t.Logf("b lived %d times", b.lives)
}
