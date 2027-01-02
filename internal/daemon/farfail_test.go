package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// builds is a template cache whose builds take a moment, then fail with err
// while it's set.
type builds struct {
	*fake.Templates
	failing
	hold chan struct{} // unless nil, a build ends once it's closed
}

type failing struct {
	mu  sync.Mutex
	err error
}

func (b *failing) fails(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.err = err
}

func (b *failing) now() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

// renders is a harness whose files can't be written while it fails.
type renders struct {
	fake.Harness
	failing
}

func (r *renders) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	if err := r.now(); err != nil {
		return err
	}
	return r.Harness.Render(ctx, s, p, created)
}

func (b *builds) Have(ctx context.Context, p spec.TemplatePlan) (bool, error) {
	return b.now() == nil, nil
}

func (b *builds) Build(ctx context.Context, p spec.TemplatePlan) error {
	if b.hold != nil {
		<-b.hold
	}
	time.Sleep(700 * time.Millisecond) // the open comes while it builds
	return b.now()
}

// far is two daemons on this machine, linked: x on a, y on b.
type far struct {
	t       *testing.T
	ctx     context.Context
	tmp     string
	a, b    *testDaemon
	builds  *builds
	harness *renders
	rex     *fake.Rex // b's
	rexA    *fake.Rex
	mu      sync.Mutex
	conn    net.Conn
	down    bool

	noWindows, dies atomic.Bool // b's Rex makes no window; b's harness dies as it starts
}

func newFar(t *testing.T) *far {
	t.Helper()
	tmp := testkit.ShortDir(t)
	f := &far{t: t, tmp: tmp, builds: &builds{Templates: fake.NewTemplates()}, harness: &renders{}, rex: fake.NewRex(), rexA: fake.NewRex()}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	f.ctx = ctx
	homeA, homeB := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for _, p := range []string{"x", "y"} {
		gitInit(t, filepath.Join(tmp, "repo", p))
	}
	os.MkdirAll(homeA, 0o700)
	os.MkdirAll(homeB, 0o700)
	os.WriteFile(filepath.Join(homeA, "test-token"), []byte("fake-access-token-of-a"), 0o600)
	os.WriteFile(filepath.Join(homeB, "test-token"), []byte("fake-access-token-of-b"), 0o600)
	os.WriteFile(filepath.Join(homeA, "mesh.yaml"), []byte(fmt.Sprintf("self: a\nhosts:\n  b: ssh://me@b\nprojects:\n  x: { path: %s }\n  y: { host: b }\npeers:\n  x: [y@b]\n  y@b: [x]\n", filepath.Join(tmp, "repo", "x"))), 0o600)
	os.WriteFile(filepath.Join(homeB, "mesh.yaml"), []byte(fmt.Sprintf("self: b\nhosts:\n  a: {}\nprojects:\n  y: { path: %s }\n  x: { host: a }\npeers:\n  x@a: [y]\n  y: [x@a]\n", filepath.Join(tmp, "repo", "y"))), 0o600)
	dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			return nil, errors.New("the network is away")
		}
		c, err := net.Dial("unix", link.SocketPath(homeB))
		if err != nil {
			return nil, err
		}
		f.conn = c
		return unixConn{c}, nil
	}
	f.b = startTestDaemonWith(t, ctx, tmp, homeB, LinkOptions{}, func(o *Options) { o.Drivers.Templates, o.Drivers.Harness = f.builds, f.harness }, f.rex)
	f.a = startTestDaemonWith(t, ctx, tmp, homeA, LinkOptions{Dial: dial, BackoffMax: 200 * time.Millisecond}, func(*Options) {}, f.rexA)
	f.linked(true)
	return f
}

func (f *far) linked(up bool) {
	f.t.Helper()
	waitUntil(f.t, fmt.Sprintf("the link up: %v", up), 15*time.Second, func() bool {
		return f.a.d.Broker.LinkUp("b") == up && (!up || f.b.d.Broker.LinkUp("a"))
	})
}

// cut drops the link, and keeps it down until mend.
func (f *far) cut() {
	f.t.Helper()
	f.mu.Lock()
	f.down = true
	f.conn.Close()
	f.mu.Unlock()
	f.linked(false)
}

func (f *far) mend() {
	f.t.Helper()
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	f.linked(true)
}

// card is y@b as a has it.
func (f *far) card() registry.Live {
	live, _ := f.a.d.Live(f.ctx)
	return live["y@b"]
}

// ends is the last word of y@b's start, from a's progress.
func (f *far) ends(evs <-chan progress.Event) progress.Event {
	f.t.Helper()
	for {
		select {
		case e := <-evs:
			if e.Final() {
				return e
			}
		case <-time.After(20 * time.Second):
			f.t.Fatal("y@b's start doesn't end")
		}
	}
}

// Whatever keeps an agent on another machine from starting, whoever starts
// it from here is told so at once and in the same words as there, with the
// machine's name: the answer, its row, its steps, and the task that waits.
func TestFarStartSaysWhyItFailed(t *testing.T) {
	was := openLimit
	t.Cleanup(func() { openLimit = was })
	openLimit = 15 * time.Second // five minutes, for whoever waited it out
	raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": "Do it", "wait": false})
	repo := func(f *far) string { return filepath.Join(f.tmp, "repo", "y") }
	builds := func(err error) func(*far) { return func(f *far) { f.builds.fails(err) } }
	renders := func(err error) func(*far) { return func(f *far) { f.harness.fails(err) } }
	// Each on machines of their own: a start that's tried again by itself
	// would come in between those of the next.
	for _, c := range []struct {
		name      string
		breaks    func(f *far)
		mends     func(f *far)
		state     state.State
		reason    state.Reason
		why, hint string // of the answer, the row and the steps
		task      string // what the sender of a waiting task is told
	}{
		{"its setup fails", builds(errors.New("step 3 (install): exit status 1: E: no such package")), builds(nil), state.Error, state.ReasonStartFailed,
			"step 3 (install): exit status 1: E: no such package", "on b, agentyard build y -v shows the build's output",
			"can't start: its template build failed (on b, agentyard build y -v)"},
		{"no disk space", builds(&disk.ErrNoSpace{What: "build it", Path: "/v", Free: 1 << 30, Need: 5 << 30, Frees: 2 << 30}), builds(nil), state.Error, state.ReasonNoDiskSpace,
			"not enough disk space to build it: 1.1 GB free on the volume of /v, needs about 5.4 GB; on b, agentyard clean frees 2.1 GB", "y@b starts by itself once there's room",
			"can't start: out of disk space (1.1 GB free, needs about 5.4 GB); on b, agentyard clean frees 2.1 GB"},
		{"a download fails", builds(errors.New("dial tcp: lookup registry.example: no such host")), builds(nil), state.Stopped, "",
			"couldn't reach registry.example: is b's network up?", "on b, agentyard log --agent y|check b's network; it tries again by itself",
			"its start failed (couldn't reach registry.example: is b's network up?); retrying in "},
		{"no login", renders(&signin.Error{Need: &signin.Need{Harness: "h", Label: "Some Agent", State: signin.Missing, OS: "darwin", Command: "some login"}}), renders(nil), state.Error, state.ReasonNoLogin,
			"No Some Agent login was found on b", "y@b starts by itself once the login is there",
			"can't start: it needs a login: No Some Agent login was found on b"},
		{"no sandbox", renders(fmt.Errorf("%w: this machine can't run one (agentyard setup --check says why)", spec.ErrNeedsSandbox)), renders(nil), state.Error, state.ReasonStartFailed,
			"needs a sandbox: b can't run one (on b, agentyard setup --check says why)", "agentyard log --agent y", "can't start: "},
		{"its window can't be made", func(f *far) { f.noWindows.Store(true) }, func(f *far) { f.noWindows.Store(false) }, state.Stopped, "",
			"rex: timed out", "on b, agentyard log --agent y|is the Rex server running? on b, agentyard status shows which one the daemon uses",
			"its start failed (rex: timed out); retrying in "},
		{"its harness dies", func(f *far) { f.dies.Store(true) }, func(f *far) { f.dies.Store(false) }, state.Error, state.ReasonStartFailed,
			"error: b's glibc is too old", "agentyard open y@b to see its window",
			"its start failed (the harness exited at launch (code 3): error: b's glibc is too old"},
		{"its settings don't load", func(f *far) {
			os.WriteFile(filepath.Join(repo(f), config.SpecFileName), []byte("nonsense: [\n"), 0o600)
		},
			func(f *far) { os.Remove(filepath.Join(repo(f), config.SpecFileName)) }, state.Error, state.ReasonStartFailed,
			config.SpecFileName + ":", "on b, agentyard spec y shows the resolved spec", "can't start: its spec doesn't resolve (on b, agentyard spec y)"},
		{"its folder is gone", func(f *far) { os.Rename(repo(f), repo(f)+"-away") }, func(f *far) { os.Rename(repo(f)+"-away", repo(f)) }, state.Error, state.ReasonNoFolder,
			"was moved or deleted. Bring it back, or say where it is now (path: in b's mesh.yaml)", "", "can't start: its project folder isn't there"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFar(t)
			launch := f.rex.OnLaunch
			f.rex.OnLaunch = func(l fake.Launch) {
				if !f.dies.Load() {
					launch(l)
					return
				}
				f.rex.SetDialog(l.Block.ID, "error: this machine's glibc is too old")
				f.rex.ExitWith(l.Block.ID, 3)
			}
			f.rex.OnAnswer = func(context.Context) error {
				if f.noWindows.Load() {
					return errors.New("rex: timed out")
				}
				return nil
			}
			c.breaks(f)
			evs, stop := f.a.d.SubscribeEvents([]string{"y@b"})
			_, err := f.a.d.Open(f.ctx, "y@b")
			anyOf := func(s string) bool {
				for h := range strings.SplitSeq(c.hint, "|") {
					if strings.Contains(s, h) {
						return true
					}
				}
				return false
			}
			if err == nil && c.name == "its harness dies" {
				// It was up for a moment, so there's a window to open, with its last words.
			} else if err == nil || !strings.HasPrefix(err.Error(), "y@b: start failed: ") || !strings.Contains(err.Error(), c.why) || !anyOf(err.Error()) || strings.Contains(err.Error(), "didn't start within") {
				t.Errorf("%s: open says %v", c.name, err)
			}
			if e := f.ends(evs); e.Status != progress.Fail || !strings.Contains(e.Msg, c.why) || !anyOf(e.Str(progress.DetailHint)) {
				t.Errorf("%s: its steps end with %s %q, %v", c.name, e.Status, e.Msg, e.Detail)
			}
			stop()
			waitUntil(t, c.name+": its row", 10*time.Second, func() bool {
				l := f.card()
				return l.State == c.state && l.StateReason == c.reason && strings.Contains(l.StartError, c.why)
			})
			if _, err := f.a.d.Broker.Call(f.ctx, "x", wire.MethodSendTask, raw, nil); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, c.name+": its task", 10*time.Second, func() bool {
				for _, tk := range f.a.d.Broker.Tasks() {
					if strings.Contains(tk.PeerState, c.task) {
						return true
					}
				}
				return false
			})
			// A shell, a tab and a restart start it too.
			if c.name == "no login" || c.name == "its folder is gone" {
				if _, err := f.a.d.Shell(f.ctx, control.ShellParams{Agent: "y@b"}); err == nil || !strings.HasPrefix(err.Error(), "y@b: start failed: ") || !strings.Contains(err.Error(), c.why) {
					t.Errorf("%s: a shell says %v", c.name, err)
				}
				if _, err := f.a.d.Tabs(f.ctx, control.TabsParams{Action: control.TabOpen, Agent: "y@b"}); err == nil || !strings.HasPrefix(err.Error(), "y@b: start failed: ") || !strings.Contains(err.Error(), c.why) {
					t.Errorf("%s: a tab says %v", c.name, err)
				}
			}
			c.mends(f)
			// Mended, it starts, and nothing of it stays. One that was on its
			// way just then may still fail.
			waitUntil(t, "y@b starting", 20*time.Second, func() bool { _, err := f.a.d.Open(f.ctx, "y@b"); return err == nil })
			waitUntil(t, "y@b up, without a reason", 20*time.Second, func() bool {
				l := f.card()
				return (l.State == state.Idle || l.State == state.Working) && l.StartError == ""
			})
		})
	}
}

// The link going down while it starts isn't a failed start, and what became
// of it meanwhile shows once it's back.
func TestLinkDownIsNoFailedStart(t *testing.T) {
	t.Parallel()
	f := newFar(t)
	hold := make(chan struct{})
	f.builds.fails(errors.New("step 3 (install): exit status 1"))
	f.builds.hold = hold
	said := make(chan error, 1)
	go func() { _, err := f.a.d.Open(f.ctx, "y@b"); said <- err }()
	waitUntil(t, "y@b starting", 15*time.Second, func() bool { return f.card().State == state.Building })
	f.cut()
	if err := <-said; !errors.Is(err, link.ErrClosed) || strings.Contains(err.Error(), "start failed") || !strings.Contains(err.Error(), "the link to b went down") {
		t.Errorf("open as the link goes down: %v", err)
	}
	if l := f.card(); l.State != state.Unknown || l.StateReason != state.ReasonLinkDown || l.StartError != "" {
		t.Errorf("its row then: %+v", l)
	}
	for _, err := range []error{
		func() error { _, err := f.a.d.Open(f.ctx, "y@b"); return err }(),
		func() error { _, err := f.a.d.Up(f.ctx, []string{"y@b"}); return err }(),
		f.a.d.Restart(f.ctx, "y@b"),
	} {
		if err == nil || strings.Contains(err.Error(), "start failed") || !strings.Contains(err.Error(), "the link to b is down") {
			t.Errorf("starting it with the link down: %v", err)
		}
	}
	close(hold)
	waitUntil(t, "its start failing on b", 15*time.Second, func() bool {
		live, _ := f.b.d.Live(f.ctx)
		return live["y"].State == state.Error
	})
	f.mend()
	waitUntil(t, "why, once it's back", 15*time.Second, func() bool {
		return strings.Contains(f.card().StartError, "step 3 (install): exit status 1")
	})
}

// An agentyard from before this sends less: what it does say is shown, and
// nothing made up.
func TestOlderFarDaemonSaysLess(t *testing.T) {
	f := newFar(t)
	f.cut() // its own cards would come in between
	evs, stop := f.a.d.SubscribeEvents([]string{"y@b"})
	defer stop()
	l := &linkLocal{d: f.a.d}
	l.Step("b", link.StepParams{Agent: "y", Op: "up", Step: "template", Status: "fail", Msg: "start failed: y's disk is full"})
	if e := f.ends(evs); e.Msg != "start failed: y's disk is full" || e.Detail != nil {
		t.Errorf("a step with no hint: %+v", e)
	}
	f.a.d.Broker.RemoteLinkChanged("b", true)
	late := errors.New("b: y didn't start within 5 minutes; see agentyard log --agent y")
	for _, c := range []struct {
		card link.Card
		want string
	}{
		{link.Card{Name: "y", State: "error", StateReason: "start_failed"}, "y@b didn't start within 5 minutes; see on b, agentyard log --agent y"},
		{link.Card{Name: "y", State: "starting"}, "y@b didn't start within 5 minutes; see on b, agentyard log --agent y"},
		{link.Card{Name: "y", State: "error", StateReason: "no_folder", StartError: "its folder isn't there"}, "y@b: start failed: its folder isn't there"},
	} {
		l.PeerCards("b", []link.Card{c.card})
		if got := f.a.d.whyNot(f.ctx, "b", "y", ofAgent(late, "b", "y")); got.Error() != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.card, got, c.want)
		}
		if got := f.card(); got.StartError != c.card.StartError || string(got.StateReason) != c.card.StateReason {
			t.Errorf("its row: %+v", got)
		}
	}
	other := errors.New("b: no local agent \"y\" in mesh.yaml")
	if got := f.a.d.whyNot(f.ctx, "b", "y", ofAgent(other, "b", "y")); !strings.HasPrefix(got.Error(), "b: no local agent") {
		t.Errorf("another answer: %v", got)
	}
}
