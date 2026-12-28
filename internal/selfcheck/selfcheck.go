// Package selfcheck tries one version of a harness the way agentyard runs
// it: as an unisolated agent of a small agentyard of its own, with the real
// broker, launch, hooks, MCP server, swap proxy and Rex server, in a home
// folder made for it. Only the model's provider isn't itself: a stand-in on
// this machine plays it (mockmodel/front), so it needs no login, asks no
// provider anything and costs nothing. internal/versions runs it, in a
// process of its own, before this machine's agents use a new version.
package selfcheck

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/daemon"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/mockmodel/front"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// The agent that's checked, and the one it can see.
const (
	agent = "check"
	peer  = "neighbour"
	// keyEnv is the variable its made-up key is in.
	keyEnv = "AGENTYARD_CHECK_KEY"
)

// Options are one check's.
type Options struct {
	Harness string
	Bin     string // the program to try
	Home    string // an empty folder of its own, with a short path
	Exe     string // agentyard, for the agent's launch, hooks and MCP server
	Log     func(format string, args ...any)
	// Slow makes every wait this many times as long (default 1).
	Slow int
}

// Run tries the program and says what it found. An error is the check's
// own: it couldn't try it here, which says nothing about the program.
// What it starts has ended when it returns.
func Run(ctx context.Context, o Options) (res versions.Result, err error) {
	start := time.Now()
	w, err := newWorld(ctx, o)
	if err != nil {
		return res, err
	}
	defer w.close()
	for _, c := range checks {
		at := time.Now()
		if why := c.run(w); why != "" {
			if ctx.Err() != nil {
				return res, context.Cause(ctx)
			}
			if err := w.broken(); err != nil {
				return res, err
			}
			o.Log("%s: %s\n%s", c.name, why, w.screen())
			res.Failed, res.Why = c.name, why
			break
		}
		o.Log("%s: ok in %s", c.name, time.Since(at).Round(time.Millisecond))
	}
	res.Took = time.Since(start).Round(time.Millisecond)
	return res, nil
}

// checks are what agentyard relies on, in the order they're tried. The name
// goes on "the check that …".
var checks = []struct {
	name string
	run  func(*world) string
}{
	{"it starts", (*world).starts},
	{"a message reaches it, and its answer is shown", (*world).answers},
	{"its hooks say when it works and when it's done", (*world).reports},
	{"it can use agentyard's tools", (*world).tools},
	{"it takes a message in the middle of a turn, once", (*world).busy},
	{"it goes on with its conversation after a restart, asking for nothing", (*world).resumes},
}

type world struct {
	o     Options
	ctx   context.Context
	name  string // the harness
	b     *broker.Broker
	rd    *rex.Driver
	front *front.Front
	slow  time.Duration
	mesh  func(permissions string) (*config.Mesh, error)
	ends  []func()

	mu   sync.Mutex
	seen []state.State
	took []string // the tasks its hooks said it took
	last string   // the last thing the broker said went wrong
}

func newWorld(ctx context.Context, o Options) (w *world, err error) {
	a, ok := harness.Get(o.Harness)
	if !ok {
		return nil, fmt.Errorf("no harness %s", o.Harness)
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
	in := a.Info()
	w = &world{o: o, ctx: ctx, name: in.Name, slow: time.Duration(max(o.Slow, 1))}
	defer func() {
		if err != nil {
			w.close()
		}
	}()
	home, user := filepath.Join(o.Home, "a"), o.Home
	ws, ws2 := filepath.Join(o.Home, "w", agent), filepath.Join(o.Home, "w", peer)
	for _, d := range []string{home, ws, ws2, filepath.Join(o.Home, "f")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	seed := map[string]string{}
	if in.Check.Seed != nil {
		seed = in.Check.Seed(ws)
	}
	for f, text := range seed {
		f = filepath.Join(user, filepath.FromSlash(f))
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o700), os.WriteFile(f, []byte(text), 0o600)); err != nil {
			return nil, err
		}
	}
	ins, _ := a.Install(harness.InstallInput{})
	if ins.Host == nil {
		return nil, fmt.Errorf("%s has no host install", in.Label)
	}
	if err := setup.Link(home, ins.Host.Link, o.Bin); err != nil {
		return nil, err
	}

	// The provider: every host the agent or agentyard asks is the stand-in.
	w.front = &front.Front{Dir: filepath.Join(o.Home, "f"), Keys: map[string]string{in.Check.Key: in.Name}}
	if err := w.front.Start(); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go w.front.Serve(ln)
	w.ends = append(w.ends, func() { ln.Close() })
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, ln.Addr().String())
	}
	roots := x509.NewCertPool()
	if pem, err := os.ReadFile(filepath.Join(o.Home, "f", "ca.pem")); err != nil || !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("the stand-in's certificate: %w", err)
	}
	pctx, pcancel := context.WithCancel(context.WithoutCancel(ctx))
	w.ends = append(w.ends, pcancel)
	px, err := swapproxy.Start(pctx, swapproxy.Options{Dir: filepath.Join(home, "swap"), Hosts: spec.SwapHosts(), Dial: dial, RootCAs: roots,
		UnopenedUser: harness.UnopenedUser, Unopened: spec.UnopenedHosts()})
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}, Timeout: time.Minute}
	if err := daemon.ServeAnswers(px, home, client); err != nil {
		return nil, err
	}

	w.mesh = func(permissions string) (*config.Mesh, error) {
		one := map[string]any{"path": ws, "isolation": spec.IsolationNone, "harness": in.Name, "permissions": permissions,
			"auth": map[string]any{in.Name: map[string]any{"api_key": "env:" + keyEnv}}}
		if in.Check.Model != "" {
			one["model"] = in.Check.Model
		}
		text, _ := json.Marshal(map[string]any{ // which YAML reads
			"projects": map[string]any{agent: one, peer: map[string]any{"path": ws2, "isolation": spec.IsolationNone, "harness": in.Name}},
			"peers":    map[string]any{agent: []string{peer}},
		})
		return config.ParseMesh("mesh.yaml", text, user)
	}
	mesh, err := w.mesh(harness.PermDefault)
	if err != nil {
		return nil, err
	}
	addr := rexhome.Server(home, "")
	w.rd = rex.New(rex.WithServer(addr))
	own := w.rd.Own(home)
	if _, err := own.Ensure(ctx); err != nil {
		return nil, err
	}
	w.ends = append(w.ends, func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if _, err := own.StopAll(ctx); err != nil {
			o.Log("stopping its Rex server: %v", err)
		}
	})
	log, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		return nil, err
	}
	w.ends = append(w.ends, func() { log.Close() })
	getenv := func(k string) string {
		if k == keyEnv {
			return in.Check.Key
		}
		return os.Getenv(k)
	}
	spec.HostLauncher = o.Exe
	hh := hostdrv.Harness{
		Creds:  &creds.Projector{Home: home, Getenv: getenv},
		Config: &render.Renderer{Home: home},
		Swap:   func(context.Context) (hostdrv.Swapper, error) { return px, nil },
	}
	w.b, err = broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: w.rd, Audit: log, Checkpoints: noCheckpoints{},
		Isolation: spec.IsolationNone, HostExe: o.Exe, UserHome: user, HostUser: cmp.Or(os.Getenv("USER"), os.Getenv("USERNAME")),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		OwnLogin: func(string) bool { return false },
		Options:  broker.Options{GitPoll: -1},
		Progress: progress.SinkFunc(w.progress),
	})
	if err != nil {
		return nil, err
	}
	w.ends = append(w.ends, w.b.Close)
	if err := w.b.ListenAgents(pctx); err != nil {
		return nil, err
	}
	if err := w.b.Start(); err != nil {
		return nil, err
	}
	w.ends = append(w.ends, func() { w.stop() })
	w.ends = append(w.ends, w.b.Subscribe(func(string, registry.Live) { w.look() }))
	return w, nil
}

// close ends what's running, last first.
func (w *world) close() {
	for _, end := range slices.Backward(w.ends) {
		end()
	}
	w.ends = nil
}

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }
func (noCheckpoints) Changed(context.Context, string, string) (bool, error)      { return false, nil }

func (w *world) progress(e progress.Event) {
	if e.Status == progress.Fail {
		w.mu.Lock()
		w.last = e.Msg
		w.mu.Unlock()
	}
	if e.Step == progress.StepTaskDelivered && e.Status == progress.OK {
		w.mu.Lock()
		w.took = append(w.took, fmt.Sprint(e.Detail[progress.DetailTask]))
		w.mu.Unlock()
	}
	if e.Status != progress.Start && !e.Verbose() {
		w.o.Log("  %s %s: %s", e.Step, e.Status, e.Msg)
	}
}

// broken says that the check's own parts failed, not the program.
func (w *world) broken() error {
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Second)
	defer cancel()
	if _, err := w.rd.Instance(ctx); err != nil {
		return fmt.Errorf("the check's Rex server stopped: %w", err)
	}
	return nil
}

// look notes the agent's state, if it's another one than before.
func (w *world) look() registry.Live {
	all, _ := w.b.Live(w.ctx)
	l := all[agent]
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.seen) == 0 || w.seen[len(w.seen)-1] != l.State {
		w.seen = append(w.seen, l.State)
	}
	return l
}

// until waits for ok, which is asked again and again; false after d, or
// when the agent can't come any further.
func (w *world) until(d time.Duration, ok func() bool) bool {
	for end := time.Now().Add(d * w.slow); ; {
		if ok() {
			return true
		}
		if time.Now().After(end) || w.ctx.Err() != nil {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (w *world) idle(d time.Duration) string {
	var l registry.Live
	stuck := time.Time{}
	if w.until(d, func() bool {
		if l = w.look(); l.State != state.Error && l.State != state.Blocked {
			stuck = time.Time{}
		} else if stuck.IsZero() {
			stuck = time.Now()
		}
		return l.State == state.Idle || !stuck.IsZero() && time.Since(stuck) > 5*time.Second*w.slow
	}) && l.State == state.Idle {
		return ""
	}
	switch {
	case l.State == state.Blocked:
		return "it waits for an answer at its window: " + w.shown()
	case l.StartError != "":
		return l.StartError
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimSuffix(fmt.Sprintf("it's %s, not ready, after %s; %s", l.State, d*w.slow, w.last), "; ")
}

func (w *world) starts() string {
	if err := w.b.Up(agent); err != nil {
		return err.Error()
	}
	return w.idle(60 * time.Second)
}

func (w *world) answers() string {
	w.mu.Lock()
	w.seen = nil
	w.mu.Unlock()
	if why := w.say("ping-one"); why != "" {
		return why
	}
	if w.asked(30*time.Second, func(q mockmodel.Request) bool { return strings.Contains(q.UserText, "ping-one") }) == nil {
		return "the message never reached its model"
	}
	if !w.until(30*time.Second, func() bool { return strings.Contains(w.screen(), "pong one") }) {
		return "the answer isn't in its window"
	}
	return ""
}

func (w *world) reports() string {
	why := w.idle(30 * time.Second)
	if why != "" {
		return why
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Contains(w.seen, state.Working) {
		return fmt.Sprintf("agentyard never saw it working, only %v", w.seen)
	}
	return ""
}

func (w *world) tools() string {
	if why := w.say("peers-please"); why != "" {
		return why
	}
	if w.asked(45*time.Second, func(q mockmodel.Request) bool {
		return slices.ContainsFunc(q.ToolResults, func(r mockmodel.ToolResult) bool { return strings.Contains(r.Content, peer) })
	}) == nil {
		if l := w.look(); l.State == state.Blocked {
			return "it asks before it uses them: " + w.shown()
		}
		q := w.asked(0, func(q mockmodel.Request) bool { return strings.Contains(q.UserText, "peers-please") })
		switch {
		case q == nil:
			return "the message never reached its model"
		case !slices.ContainsFunc(q.Tools, func(t string) bool { return strings.HasSuffix(t, "a2a_list_peers") }):
			return "its model isn't told of them"
		}
		return "a call of one brought no answer"
	}
	return w.idle(30 * time.Second)
}

// busy sends it a message now (Send now), while its model is still answering
// the one before.
func (w *world) busy() string {
	if why := w.say("slow-one"); why != "" {
		return why
	}
	if !w.until(30*time.Second, func() bool {
		return w.look().State == state.Working && w.asked(0, func(q mockmodel.Request) bool { return strings.Contains(q.UserText, "slow-one") }) != nil
	}) {
		return "the message never reached its model"
	}
	t, err := w.b.SendFromUser(agent, "one more thing")
	if err == nil {
		_, err = w.b.SendNow(t.TaskID)
	}
	if err != nil {
		return err.Error()
	}
	if w.asked(45*time.Second, func(q mockmodel.Request) bool { return strings.Contains(q.UserText, "task "+t.TaskID+"]") }) == nil {
		return "it never reached its model"
	}
	if !w.until(30*time.Second, func() bool { d, err := w.b.TaskDetail(t.TaskID); return err == nil && d.Status == wire.TaskCompleted }) {
		return "it never answered it"
	}
	if why := w.idle(30 * time.Second); why != "" {
		return why
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.took) != 1 || w.took[0] != t.TaskID {
		return fmt.Sprintf("its hooks said it took %d messages, not one", len(w.took))
	}
	return ""
}

func (w *world) resumes() string {
	w.stop()
	// With the other flags too: those of an agent that asks for nothing.
	mesh, err := w.mesh(harness.PermSkip)
	if err != nil {
		return err.Error()
	}
	w.b.SetMesh(mesh)
	if why := w.starts(); why != "" {
		return why
	}
	if why := w.say("still-there"); why != "" {
		return why
	}
	q := w.asked(30*time.Second, func(q mockmodel.Request) bool { return strings.Contains(q.UserText, "still-there") })
	if q == nil {
		return "the message never reached its model"
	}
	if !bytes.Contains(q.Body, []byte("ping-one")) {
		return "it began a new conversation"
	}
	return w.idle(30 * time.Second)
}

func (w *world) stop() {
	_ = w.b.Stop(agent)
	w.until(15*time.Second, func() bool { return w.look().State == state.Stopped })
}

// asked waits for a question to the model that ok takes.
func (w *world) asked(d time.Duration, ok func(mockmodel.Request) bool) *mockmodel.Request {
	var found *mockmodel.Request
	w.until(d, func() bool {
		for _, q := range w.front.Asked(w.name) {
			if ok(q) {
				found = &q
			}
		}
		return found != nil
	})
	return found
}

// say types a message in the agent's window, as somebody at it does.
func (w *world) say(text string) string {
	blk, err := w.block()
	if err != nil {
		return "it has no window: " + err.Error()
	}
	if err := w.rd.Write(w.ctx, blk, "\x1b[200~"+text+"\x1b[201~"); err != nil {
		return err.Error()
	}
	if !w.until(10*time.Second, func() bool { return strings.Contains(w.screen(), text) }) {
		return "what's typed doesn't show in its window: " + w.shown()
	}
	time.Sleep(200 * time.Millisecond)
	if err := w.rd.Write(w.ctx, blk, "\r"); err != nil {
		return err.Error()
	}
	return ""
}

func (w *world) block() (string, error) {
	id, ok, err := w.rd.FindSession(w.ctx, agent)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("no session")
	}
	wins, err := w.rd.Layout(w.ctx, id)
	if err != nil {
		return "", err
	}
	for _, win := range wins {
		for _, blk := range win.Blocks {
			return blk, nil
		}
	}
	return "", errors.New("no block")
}

// screen is what the agent's window shows, without its empty lines.
func (w *world) screen() string {
	blk, err := w.block()
	if err != nil {
		return ""
	}
	c, err := w.rd.Capture(w.ctx, blk)
	if err != nil {
		return ""
	}
	var lines []string
	for _, l := range screen.Text(c.VT, c.Rows) {
		if l = strings.TrimRight(l, " "); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// shown is the end of it, on one line.
func (w *world) shown() string {
	s := []rune(strings.Join(strings.Fields(w.screen()), " "))
	if len(s) > 300 {
		s = append([]rune("…"), s[len(s)-300:]...)
	}
	if len(s) == 0 {
		return "it's empty"
	}
	return string(s)
}

// Exe is this program, as its agents' launch runs it.
func Exe() (string, error) {
	exe, err := os.Executable()
	if err == nil && runtime.GOOS != "windows" {
		exe, err = filepath.EvalSymlinks(exe)
	}
	return exe, err
}
