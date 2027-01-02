package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// box is the other machine, which stands by.
type box struct {
	*rig
	y     *yard
	svc   *Service
	home  string
	mac   string // the computer's
	begin func()
	end   func()

	mu   sync.Mutex
	cut  bool   // the link is down
	lose bool   // the answer doesn't arrive
	slow func() // what's handed over is on its way for as long
}

func (b *box) set(fn func()) { b.mu.Lock(); defer b.mu.Unlock(); fn() }

const gone = 400 * time.Millisecond

// newBox has r's computer link to a machine named box. Its agent is far@box
// there, and far on it.
func newBox(t *testing.T) *box {
	r := newRig(t, 0, false)
	b := &box{rig: r, home: t.TempDir(), y: &yard{live: map[string]registry.Live{"far": {State: state.Idle}, "other": {State: state.Idle}}}}
	b.begin = func() {
		ctx, cancel := context.WithCancel(context.Background())
		b.svc = Start(ctx, Config{Set: connectors.Open(b.home), Home: b.home, Agents: b.y, Wait: 1, Every: 10 * time.Millisecond, Gone: gone, Via: r.tg.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		b.end = func() { cancel(); b.svc.Wait() }
	}
	b.begin()
	t.Cleanup(func() { b.end() })
	r.end()
	b.mac = t.TempDir()
	r.start = func() {
		ctx, cancel := context.WithCancel(context.Background())
		svc := Start(ctx, Config{Set: r.set, Home: b.mac, Agents: r.y, Computer: "Mac", Wait: 1, Every: 10 * time.Millisecond, Gone: gone, Via: r.tg.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Hand: func(_ context.Context, host string, s Stand) (Stood, error) {
				b.mu.Lock()
				slow := b.slow
				b.mu.Unlock()
				if slow != nil && !s.End {
					slow()
				}
				b.mu.Lock()
				defer b.mu.Unlock()
				if host != "box" {
					return Stood{}, ErrNoHost
				}
				if b.cut {
					return Stood{}, errors.New("the link to box is down")
				}
				raw, _ := json.Marshal(s) // as it goes over the link
				var x Stand
				_ = json.Unmarshal(raw, &x)
				out, err := b.svc.Stand("mac", x)
				if b.lose {
					return Stood{}, errors.New("the link went down")
				}
				return out, err
			}})
		r.svc, r.end = svc, func() { cancel(); svc.Wait() }
	}
	r.start()
	r.pair(mine)
	b.by("box")
	b.ready()
	return b
}

func (b *box) by(host string) {
	b.Helper()
	t := b.rig.info().Talk
	t.Standby = host
	if err := b.rig.set.SetTalk(b.id, t); err != nil {
		b.Fatal(err)
	}
	b.rig.svc.Changed()
}

func (b *box) ready() {
	b.Helper()
	b.until("box stands by", func() bool { return b.info().Stands })
	b.until("topics", func() bool { return strings.Count(b.tg.all(), "What you write here goes to") == 4 })
	time.Sleep(gone / 4) // and it knows of them
}

func (b *box) listens() bool {
	b.svc.sync.Lock()
	defer b.svc.sync.Unlock()
	for _, x := range b.svc.stands {
		if x.room != nil {
			x.room.mu.Lock()
			defer x.room.mu.Unlock()
			return x.room.on
		}
	}
	return false
}

func (b *box) sentTo(y *yard, want ...string) {
	b.Helper()
	b.until("sent "+strings.Join(want, ", "), func() bool { y.mu.Lock(); defer y.mu.Unlock(); return slices.Equal(y.sent, want) })
}

// The computer goes away in the middle of things, and comes back.
func TestStandIn(t *testing.T) { clocked(t, testStandIn) }

func testStandIn(t *testing.T) {
	b := newBox(t)
	b.quiet()
	if b.listens() || b.tg.fights > 0 {
		t.Fatal("both listen")
	}
	// A question of an agent there, told before the computer leaves, stays
	// told once, and can be answered after.
	b.y.do(func() {
		b.y.screen = []string{"Sure?", "1. Yes"}
		b.y.live["far"] = registry.Live{State: state.Blocked}
	})
	b.rig.y.do(func() { b.rig.y.screen = b.y.screen; b.rig.y.live["far@box"] = registry.Live{State: state.Blocked} })
	asked := b.says("far@box needs you")
	b.rig.y.do(func() { b.rig.y.live["web"] = registry.Live{State: state.Blocked} })
	webs := b.says("web needs you")
	time.Sleep(gone / 2)
	b.rig.end() // asleep
	b.until("box listens", b.listens)
	b.quiet()
	if n := strings.Count(b.tg.all(), "far@box needs you"); n != 1 {
		t.Errorf("told %d times", n)
	}
	if _, m := b.tg.find("needs you"); m == nil || strings.Contains(b.tg.all(), "web goes on") || strings.Contains(b.tg.all(), "web was stopped") {
		t.Error("it speaks for an agent it can't see: " + b.tg.all())
	}
	b.tg.press(mine, asked, "key:1")
	b.says("far@box goes on")
	b.tg.press(mine, webs, "key:1")
	b.until("it says not now", func() bool {
		b.tg.mu.Lock()
		defer b.tg.mu.Unlock()
		return slices.Contains(b.tg.pressed, "Not now: Mac is away.")
	})
	b.tg.write(mine, "/status")
	b.says("box answers here while Mac is away")
	// A task for its own agent, in the topic it has, and one that waits.
	_, topic := b.tg.find("goes to far@box")
	b.tg.write(mine, "count the files", "message_thread_id", topic["message_thread_id"])
	b.sentTo(b.y, "far: count the files")
	b.tg.write(mine, "@web @web/report fix it")
	b.says("Kept for web: Mac is away")
	b.says("Kept for web/report: Mac is away")
	b.y.do(func() {
		b.y.tasks[0].Status, b.y.tasks[0].Summary = wire.TaskCompleted, "42 files"
		b.y.tasks = append(b.y.tasks, wire.Task{TaskID: "t-9", From: "web@mac", To: "far", Status: wire.TaskAwaitingApproval, Held: "approval", Message: "drop it"})
	})
	b.says("42 files")
	held := b.says("web → far@box: approve this?")
	b.tg.write(mine, "@far@box one more")
	b.sentTo(b.y, "far: count the files", "far: one more")
	time.Sleep(50 * time.Millisecond)

	// Back: it goes on from there.
	b.rig.y.do(func() {
		b.y.do(func() { b.rig.y.tasks = append(b.rig.y.tasks, b.y.tasks...) })
		for i := range b.rig.y.tasks {
			b.rig.y.tasks[i] = Afar(b.rig.y.tasks[i], "box", "mac")
		}
		b.rig.y.live["far@box"] = registry.Live{State: state.Idle}
	})
	b.rig.start()
	b.sentTo(b.rig.y, "web: fix it", "web/report: fix it")
	b.says("web can be reached again, and has this now")
	if b.listens() {
		t.Error("box still listens")
	}
	b.tg.press(mine, held, "yes")
	b.until("the approval", func() bool {
		b.rig.y.mu.Lock()
		defer b.rig.y.mu.Unlock()
		return slices.Contains(b.rig.y.did, "approve t-9@box")
	})
	b.rig.y.do(func() {
		for i := range b.rig.y.tasks {
			if b.rig.y.tasks[i].Message == "one more" {
				b.rig.y.tasks[i].Status, b.rig.y.tasks[i].Summary = wire.TaskCompleted, "and that"
			}
		}
	})
	b.says("and that")
	time.Sleep(gone)
	all := b.tg.all()
	for what, n := range map[string]int{"42 files": 1, "needs you.**": 0, "goes to far@box": 1, "approve this?": 1, "goes to web.": 1} {
		if got := strings.Count(all, what); got > max(n, 1) {
			t.Errorf("%q is there %d times:\n%s", what, got, all)
		}
	}
	if b.listens() {
		t.Error("box listens again")
	}
}

// What box did isn't lost when its answer is, nor when it restarts.
func TestStandInLost(t *testing.T) { clocked(t, testStandInLost) }

func testStandInLost(t *testing.T) {
	b := newBox(t)
	b.rig.end()
	b.until("box listens", b.listens)
	b.tg.write(mine, "@web first")
	b.says("Kept for web")
	b.end()
	b.begin() // it knows what it stands in for
	b.until("box listens after a restart", b.listens)
	b.tg.write(mine, "@web second")
	b.until("the second", func() bool { return strings.Count(b.tg.all(), "Kept for web") == 2 })
	b.set(func() { b.lose = true })
	b.rig.start()
	time.Sleep(gone / 2)
	b.set(func() { b.lose = false })
	// Telegram may have given the second to both: box didn't come to say it
	// has it.
	each := func() bool {
		b.rig.y.mu.Lock()
		defer b.rig.y.mu.Unlock()
		got := slices.Sorted(slices.Values(b.rig.y.sent))
		return slices.Equal(got, []string{"web: first", "web: second"})
	}
	b.until("each once", each)
	time.Sleep(gone)
	b.until("each once still", each)
}

// The link is down, but the computer isn't away: it listens, box lets go, and
// each thing is done once.
func TestStandInApart(t *testing.T) { clocked(t, testStandInApart) }

func testStandInApart(t *testing.T) {
	b := newBox(t)
	b.set(func() { b.cut = true })
	b.until("box tries", func() bool { b.tg.mu.Lock(); defer b.tg.mu.Unlock(); return b.tg.fights > 0 })
	b.until("box lets go", func() bool { return !b.listens() })
	b.tg.write(mine, "@web go on")
	b.sentTo(b.rig.y, "web: go on")
	if x := b.info(); !x.On || x.Trouble != "" || x.Stands || !strings.Contains(x.Standing, "the link to box is down") {
		t.Errorf("%+v", x)
	}
	b.set(func() { b.cut = false })
	b.until("box stands by again", func() bool { return b.info().Stands && !b.listens() })
	b.tg.write(mine, "@web and on")
	b.sentTo(b.rig.y, "web: go on", "web: and on")
}

// Nobody stands by once the user says so, for good and with the key gone,
// also if it couldn't be told at once.
func TestStandInEnds(t *testing.T) { clocked(t, testStandInEnds) }

func testStandInEnds(t *testing.T) {
	b := newBox(t)
	files := func() []string {
		l, _ := filepath.Glob(filepath.Join(b.home, "secrets", "stand-*"))
		return l
	}
	if l := files(); len(l) != 1 {
		t.Fatal(l)
	} else if raw, _ := os.ReadFile(l[0]); !strings.Contains(string(raw), key) {
		t.Error("it can't listen without the key")
	}
	b.set(func() { b.cut = true })
	b.by("")
	time.Sleep(50 * time.Millisecond)
	b.set(func() { b.cut = false })
	b.until("it's told", func() bool { return len(files()) == 0 })
	b.by("box")
	b.until("it stands by", func() bool { return len(files()) == 1 })
	if err := b.rig.svc.Unpair(b.id); err != nil {
		t.Fatal(err)
	}
	b.until("it's told that nobody is listened to", func() bool { return len(files()) == 0 })
	// Nothing is taken from who doesn't say whose chat it is.
	for _, x := range []Stand{{}, {ID: "x"}, {ID: "x", Key: "k", Host: "box"}} {
		if _, err := b.svc.Stand("mac", x); err == nil {
			t.Errorf("%+v", x)
		}
	}
}

// The bot is removed while what it knows is on its way to the other machine,
// and gets there last.
func TestStandInEndsLate(t *testing.T) { clocked(t, testStandInEndsLate) }

func testStandInEndsLate(t *testing.T) {
	b := newBox(t)
	files := func() int {
		l, _ := filepath.Glob(filepath.Join(b.home, "secrets", "stand-*"))
		return len(l)
	}
	under, late := make(chan struct{}, 100), make(chan struct{})
	b.set(func() { b.slow = func() { under <- struct{}{}; <-late } })
	<-under
	if err := b.rig.set.Remove(b.id); err != nil {
		t.Fatal(err)
	}
	b.rig.svc.Changed()
	b.until("it's told", func() bool { return files() == 0 })
	b.set(func() { b.slow = nil })
	close(late)
	b.until("the key gets there", func() bool { return files() == 1 })
	b.until("it's told again", func() bool { return files() == 0 })
	time.Sleep(gone)
	if files() != 0 || b.listens() {
		t.Error("the other machine keeps the key")
	}
}

func TestJoin(t *testing.T) {
	k := kept{Next: "5", Bot: "9", User: "7 9", Sent: []sent{{Task: "t-1"}, {Task: "t-2@box"}, {Task: "t-3@box"}}, Notes: map[string]*note{"agent:web": {}, "agent:far@box": {Message: "1"}}}
	k.fill()
	k.join(kept{Next: "8", Bot: "9", User: "7 9", Turn: 2, Over: []string{"t-2@box", "agent:far@box"}, Sent: []sent{{Task: "t-4@box"}}, Notes: map[string]*note{"agent:web": {Message: "old"}}, Topics: map[string]string{"web": "4"}}, "box")
	var open []string
	for _, x := range k.Sent {
		open = append(open, x.Task)
	}
	if !slices.Equal(open, []string{"t-1", "t-3@box", "t-4@box"}) || len(k.Notes) != 1 || k.Notes["agent:web"].Message != "" || k.Next != "8" || k.Topics["web"] != "4" || k.Turn != 2 {
		t.Errorf("%+v", k)
	}
	k.Did, k.Waits = []string{"5 web"}, []sent{{Agent: "far@box", Message: "6"}}
	k.join(kept{Bot: "9", User: "7 9", Turn: 3, Did: []string{"6 far@box"}, Waits: []sent{{Agent: "web", Message: "5"}, {Agent: "web", Message: "7"}}}, "box")
	if len(k.Waits) != 1 || k.Waits[0].Message != "7" || len(k.Did) != 2 {
		t.Errorf("waits twice: %+v", k)
	}
	k.Waits = nil
	k.join(kept{Next: "900", Bot: "another", User: "7 another", Turn: 3, Waits: []sent{{Text: "x"}}}, "box")
	if k.Next != "8" || k.Waits != nil {
		t.Errorf("another bot's: %+v", k)
	}
	k.join(kept{Next: "9", Bot: "9", User: "8 9", Turn: 4, Waits: []sent{{Text: "x"}}}, "box")
	if k.Next != "9" || k.Waits != nil {
		t.Errorf("another user's: %+v", k)
	}
}

func TestCommands(t *testing.T) { clocked(t, testCommands) }

func testCommands(t *testing.T) {
	r := newRig(t, 0, true)
	ask := func(text, answer string) (int, map[string]any) {
		t.Helper()
		r.tg.write(mine, text)
		return r.until2(answer)
	}
	ask("/waiting", "Nothing waits for you.")
	ask("/tasks", "No tasks are open.")
	r.y.do(func() {
		r.y.git = vcs.Status{Repo: true, Branch: "main", Ahead: 2, Files: []vcs.File{{Path: "a<b>.go", Index: ".", Work: "M"}, {Path: "new.go", Index: "?", Work: "?"}}}
		r.y.tasks = append(r.y.tasks, wire.Task{TaskID: "t-1", From: "web", To: "api", Status: wire.TaskWorking, Message: "look\nat it"}, wire.Task{TaskID: "t-2", From: "secret", To: "other", Status: wire.TaskWorking, Message: "hidden"})
	})
	ask("/changes web", "On <code>main</code>, 2 not pushed. Uncommitted: 2\nchanged <code>a&lt;b&gt;.go</code>\nnew <code>new.go</code>")
	ask("/tasks", "<b>web → api</b>: look at it")
	if id, _ := r.tg.find("hidden"); id != 0 {
		t.Error("another's task is shown")
	}
	ask("/interrupt web", "web isn't working on anything now")
	ask("/interrupt api", "api is told to end what it's doing.")
	r.y.do(func() {
		r.y.live["web"] = registry.Live{State: state.Blocked}
		r.y.tasks = append(r.y.tasks, wire.Task{TaskID: "t-8", From: "the user", To: "web", Status: wire.TaskWorking, Message: "mine"})
	})
	ask("/interrupt web", "web waits for your answer at a prompt.")
	ask("/tasks", "<b>you → web</b>: mine")
	r.y.do(func() { r.y.live["web"] = registry.Live{State: state.Idle}; r.y.tasks = r.y.tasks[:2] })
	ask("/stop web", "web is stopped.")
	ask("/stop secret", "There's no agent secret here")
	id, _ := ask("/restart api", "api is at something")
	r.tg.press(someone, id, "do")
	r.quiet()
	r.tg.press(mine, id, "leave")
	r.says("api goes on.")
	id, _ = ask("/stop api", "api is at something")
	r.tg.press(mine, id, "do")
	r.says("api is stopped.")
	r.tg.press(mine, id, "do")
	r.says("That's over.")
	if want := []string{"interrupt api", "stop web", "stop api"}; !slices.Equal(r.y.did, want) {
		t.Errorf("did %q, want %q", r.y.did, want)
	}
	// Muted, it tells nothing but what's asked.
	ask("/mute soon", "For how long?")
	ask("/mute 2h", "No notices for 2 hours.")
	r.y.do(func() { r.y.screen = []string{"Sure?"}; r.y.live["web"] = registry.Live{State: state.Blocked} })
	r.quiet()
	if id, _ := r.tg.find("web needs you"); id != 0 {
		t.Error("told while it's muted")
	}
	ask("/status", "No notices for 2 hours.")
	r.tg.write(mine, "/waiting")
	first := r.says("web needs you")
	r.tg.write(mine, "/waiting")
	r.until("it's shown again", func() bool { id, _ := r.tg.find("web needs you"); return id > first })
	r.says("This is shown again below.")
	ask("/mute off", "You hear again")
	r.y.do(func() { r.y.live["api"] = registry.Live{State: state.Error} })
	r.says("api failed")
	// A bot that only tells does nothing to an agent.
	tk := r.info().Talk
	tk.Act, tk.Tell = false, false
	if err := r.set.SetTalk(r.id, tk); err != nil {
		t.Fatal(err)
	}
	r.svc.Changed()
	for _, c := range []string{"/stop web", "/restart web", "/interrupt web"} {
		r.y.do(func() { r.y.did = nil })
		r.tg.write(mine, c)
		r.says("To do that with it, turn that on")
		r.quiet()
		if len(r.y.did) > 0 {
			t.Errorf("%s: %q", c, r.y.did)
		}
	}
	ask("/waiting", "api, web need you")
}

// What another machine holds for the user is told, and survives its silence.
func TestHeldAfar(t *testing.T) { clocked(t, testHeldAfar) }

func testHeldAfar(t *testing.T) {
	r := newRig(t, 0, true)
	r.y.do(func() {
		r.y.tasks = append(r.y.tasks, wire.Task{TaskID: "t-3@box", From: "web", To: "far@box", Status: wire.TaskAwaitingApproval, Held: "approval", Message: "ship it"})
	})
	id := r.says("web → far@box: approve this?")
	r.y.do(func() { r.y.deaf = true })
	time.Sleep(150 * time.Millisecond)
	if x, _ := r.tg.find("approve this?"); x != id || strings.Contains(r.tg.all(), "settled") {
		t.Error("it's over as its machine is silent: " + r.tg.all())
	}
	r.y.do(func() { r.y.deaf = false })
	time.Sleep(100 * time.Millisecond)
	r.tg.press(mine, id, "yes")
	r.says("<b>Approved.</b>")
	if !slices.Contains(r.y.did, "approve t-3@box") {
		t.Error(r.y.did)
	}
	// What's for an agent whose machine isn't connected waits for it.
	r.y.do(func() { r.y.live["far@box"] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown} })
	r.tg.write(mine, "@far@box later")
	r.says("Kept for far@box: box isn't connected")
	r.y.do(func() { r.y.live["far@box"] = registry.Live{State: state.Idle} })
	r.until("it gets it", func() bool {
		r.y.mu.Lock()
		defer r.y.mu.Unlock()
		return slices.Equal(r.y.sent, []string{"far@box: later"})
	})
}

// What both keep for one agent is passed on once, by whoever can first.
func TestStandInPassesOnce(t *testing.T) { clocked(t, testStandInPassesOnce) }

func testStandInPassesOnce(t *testing.T) {
	b := newBox(t)
	b.rig.y.do(func() {
		b.rig.y.live["far@box"] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
	})
	b.tg.write(mine, "@far@box once")
	b.says("Kept for far@box: box isn't connected")
	time.Sleep(gone / 2) // box has heard of it
	b.rig.end()
	b.sentTo(b.y, "far: once")
	b.rig.y.do(func() { b.rig.y.live["far@box"] = registry.Live{State: state.Idle} })
	b.rig.start()
	b.until("box stands by", func() bool { return b.info().Stands && !b.listens() })
	time.Sleep(gone)
	b.rig.y.do(func() {
		if len(b.rig.y.sent) > 0 {
			t.Errorf("again: %q", b.rig.y.sent)
		}
	})
}

// Nor is it when the computer can reach the agent again before the other
// machine has said that it got it.
func TestStandInSaysFirst(t *testing.T) { clocked(t, testStandInSaysFirst) }

func testStandInSaysFirst(t *testing.T) {
	b := newBox(t)
	far := func(l registry.Live) { b.rig.y.do(func() { b.rig.y.live["far@box"] = l }) }
	far(registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown})
	b.tg.write(mine, "@far@box once")
	b.says("Kept for far@box: box isn't connected")
	time.Sleep(gone / 2) // box has heard of it
	b.rig.end()
	b.sentTo(b.y, "far: once")
	b.set(func() { b.cut = true })
	b.rig.start()
	b.until("the computer listens", func() bool { return b.info().On && !b.listens() })
	time.Sleep(2 * gone)
	far(registry.Live{State: state.Idle})
	b.set(func() { b.cut = false })
	b.tg.write(mine, "@far@box twice")
	b.sentTo(b.rig.y, "far@box: twice")
	time.Sleep(2 * gone)
	b.sentTo(b.rig.y, "far@box: twice")
}
