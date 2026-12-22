package pi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
	"github.com/guptap504/agentyard/internal/harness/pi"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/wire"
)

// stubSwap stands in for the daemon's swap proxy: the agent gets a
// placeholder, which the mock model takes like any other key (its URL is
// plain http, so the proxy variables don't apply).
type stubSwap struct{ dir string }

const smph = "smph0123456789abcdef0123456789abcdef"

func (s stubSwap) BindRoutes(id, prefix, file string, _ []swapproxy.Route) (string, error) {
	return prefix + smph, nil
}
func (s stubSwap) URL() string                 { return "http://127.0.0.1:9" }
func (s stubSwap) CAFile() string              { return filepath.Join(s.dir, "ca.pem") }
func (s stubSwap) BundleFile() (string, error) { return "", fmt.Errorf("none") }

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) { return "", nil }

// TestITPiHost runs the real pinned pi with no isolation, on this
// machine, against internal/harness/mockmodel: a models.json in the
// agent's pi dir points pi's anthropic provider at it, and the API key
// is a fake placeholder. It checks:
//
//   - start → ready, from pi's own status;
//   - a prompt typed into the pane → working → idle, from the extension's
//     events and OSC 7501;
//   - the brief and the spec's instructions reaching the model;
//   - an a2a tool call from pi reaching the broker (a2a_list_peers);
//   - a wait=true a2a_send_task held open past pi's 60 s default MCP
//     timeout (AGENTYARD_IT_PI_HOLD, default 75s): the agent works on the
//     open call, and its result reaches the model once the task ends;
//   - the placeholder, never a key, in the model's auth header.
//
// AGENTYARD_IT_PI_BIN names the pi binary (the pinned one),
// AGENTYARD_IT_EXE a prebuilt agentyard (else it's built); rex must be on
// PATH. Run it with HOME set to a throwaway dir. It needs no login.
func TestITPiHost(t *testing.T) {
	hold := 75 * time.Second
	if d, err := time.ParseDuration(os.Getenv("AGENTYARD_IT_PI_HOLD")); err == nil {
		hold = d
	}
	it := startIT(t, "api_key", mockmodel.Script{
		Turns: []mockmodel.Turn{
			mockmodel.Say("pong one").On("ping-one"),
			mockmodel.Call("a2a_list_peers", map[string]any{}).On("peers-please"),
			mockmodel.Say("peers listed").On("peers-please"),
			mockmodel.Call("a2a_send_task", map[string]any{"peer": "smtest-pih-l", "message": "hello lead", "wait": true}).On("long-please"),
		},
		Default: mockmodel.Say("mock reply"),
	})

	// 1. Start → ready, with no blocked flash.
	t0 := time.Now()
	if err := it.b.Up(it.name); err != nil {
		t.Fatal(err)
	}
	it.waitState(state.Idle, 90*time.Second)
	t.Logf("ready in %s (states %v)", time.Since(t0).Round(time.Millisecond), it.seen)
	if slices.Contains(it.seen, state.Blocked) {
		t.Errorf("the start's blocked flash was reported: %v", it.seen)
	}
	it.checkBox()

	// 2. A typed prompt → working → idle; the brief and instructions with it.
	it.seen = nil
	it.typeIn("ping-one")
	it.waitState(state.Working, 30*time.Second)
	it.waitState(state.Idle, 60*time.Second)
	r := it.wait(func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-one") }, 30*time.Second)
	t.Logf("typed prompt: states %v", it.seen)
	for _, want := range []string{"agentyard brief", "AGENTYARD-IT-INSTRUCTIONS", "a2a_send_task"} {
		if !strings.Contains(string(r.Body), want) {
			t.Errorf("the first request lacks %q", want)
		}
	}
	if !r.Auth.Is("sk-ant-api03-"+smph) || r.Auth.Header != "X-Api-Key" {
		t.Errorf("auth %+v: want the placeholder as x-api-key", r.Auth)
	}

	// 3. An a2a tool call reaches the broker, and its result the model.
	it.typeIn("peers-please")
	r = it.wait(func(r mockmodel.Request) bool { return r.Turn == 2 }, 60*time.Second)
	if !strings.Contains(fmt.Sprintf("%+v", r.ToolResults), it.lead) {
		t.Fatalf("no a2a_list_peers result naming %s: %+v", it.lead, r.ToolResults)
	}
	t.Logf("a2a_list_peers result: %.200s", fmt.Sprint(r.ToolResults))
	it.waitState(state.Idle, 60*time.Second)

	// 4. A long wait=true send_task: open past pi's default timeout. pi
	// has no background tasks, so the agent is working on the call (a
	// running tool) until it returns.
	it.seen = nil
	it.typeIn("long-please")
	it.wait(func(r mockmodel.Request) bool { return r.Turn == 3 }, 30*time.Second)
	it.waitState(state.Working, 30*time.Second)
	end := time.Now().Add(hold)
	for time.Now().Before(end) {
		if st := it.live(); st != state.Working {
			t.Fatalf("while the call is open: %s (states %v); screen:\n%s", st, it.seen, it.screen())
		}
		time.Sleep(time.Second)
	}
	raw, _ := json.Marshal(wire.TaskIDParams{TaskID: "t-1"})
	if _, err := it.b.Call(it.ctx, it.name, wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatalf("cancel t-1: %v", err)
	}
	cancelled := time.Now()
	r = it.wait(func(r mockmodel.Request) bool {
		return r.Time.After(cancelled) && strings.Contains(fmt.Sprintf("%+v", r.ToolResults), "t-1")
	}, 60*time.Second)
	t.Logf("long call's result after %s: %.300s", hold, fmt.Sprintf("%+v", r.ToolResults))
	it.waitState(state.Idle, 60*time.Second)
	t.Logf("long call done: states %v", it.seen)
	it.audit()
}

// TestITPiHostReuse: pi's own Anthropic login reused. The projected token
// is a fake, the agent gets a placeholder, and pi sends it as an Anthropic
// OAuth token (Bearer sk-ant-oat01-…).
func TestITPiHostReuse(t *testing.T) {
	it := startIT(t, "reuse", mockmodel.Script{Default: mockmodel.Say("mock reply")})
	if err := it.b.Up(it.name); err != nil {
		t.Fatal(err)
	}
	it.waitState(state.Idle, 90*time.Second)
	it.typeIn("ping-reuse")
	r := it.wait(func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-reuse") }, 60*time.Second)
	if !r.Auth.Is("sk-ant-oat01-"+smph) || r.Auth.Scheme != "Bearer" {
		t.Errorf("auth %+v: want the placeholder as an OAuth bearer token", r.Auth)
	}
	it.waitState(state.Idle, 60*time.Second)
	// The projected token is in agentyard's secrets, never the agent's dir.
	filepath.Walk(it.state, func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "FAKE-host-login") {
				t.Errorf("%s holds the token", path)
			}
		}
		return nil
	})
}

// TestITPiHostReuseKey: an OpenAI key the host pi keeps (a command in its
// auth.json, run by the real shell) is found as the daemon finds it,
// projected, and given to the real pi as its openai entry's placeholder,
// which pi sends as its key.
func TestITPiHostReuseKey(t *testing.T) {
	it := startIT(t, "reuse-key", mockmodel.Script{Default: mockmodel.Say("mock reply")})
	if err := it.b.Up(it.name); err != nil {
		t.Fatal(err)
	}
	it.waitState(state.Idle, 90*time.Second)
	it.typeIn("ping-key")
	r := it.wait(func(r mockmodel.Request) bool { return strings.Contains(r.UserText, "ping-key") }, 60*time.Second)
	if !r.Auth.Is("sk-"+smph) || r.Auth.Scheme != "Bearer" {
		t.Errorf("auth %+v: want the placeholder as the OpenAI key", r.Auth)
	}
	it.waitState(state.Idle, 60*time.Second)
	b, _ := os.ReadFile(filepath.Join(it.home, "secrets", pi.TokenFile))
	if strings.TrimSpace(string(b)) != "sk-proj-FAKE-host-key-not-real" {
		t.Errorf("projected %d bytes, not the host key", len(b))
	}
	filepath.Walk(it.state, func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "FAKE-host-key") {
				t.Errorf("%s holds the key", path)
			}
		}
		return nil
	})
}

type itRun struct {
	t           *testing.T
	b           *broker.Broker
	rd          *rex.Driver
	mm          *mockmodel.Server
	aud         *audit.Log
	ctx         context.Context
	name, lead  string
	state, home string
	seen        []state.State
}

func startIT(t *testing.T, mode string, script mockmodel.Script) *itRun {
	bin := os.Getenv("AGENTYARD_IT_PI_BIN")
	if bin == "" || runtime.GOOS == "windows" {
		t.Skip("AGENTYARD_IT_PI_BIN names no pi binary (or Windows: no live test)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	if out, err := exec.Command(bin, "--version").Output(); err != nil || strings.TrimSpace(string(out)) != pi.Version {
		t.Fatalf("%s is pi %q (%v), not the pinned %s", bin, out, err, pi.Version)
	}
	it := &itRun{t: t, name: "smtest-pih", lead: "smtest-pih-l"}
	home, err := os.MkdirTemp("", "smpi-") // short: socket paths must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	it.home = home
	t.Cleanup(func() { os.RemoveAll(home) })
	ws, ws2 := filepath.Join(home, "ws"), filepath.Join(home, "ws2")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(ws2, 0o755)
	os.MkdirAll(filepath.Join(home, "runtime", "bin"), 0o755)
	if err := os.Symlink(bin, filepath.Join(home, "runtime", "bin", "pi")); err != nil {
		t.Fatal(err)
	}
	exe := os.Getenv("AGENTYARD_IT_EXE")
	if exe == "" {
		exe = filepath.Join(home, "agentyard")
		_, here, _, _ := runtime.Caller(0)
		build := exec.Command("go", "build", "-trimpath", "-o", exe, "./cmd/agentyard")
		build.Dir = filepath.Join(filepath.Dir(here), "..", "..", "..")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build agentyard: %v\n%s", err, out)
		}
	}
	prev := spec.HostLauncher
	spec.HostLauncher = exe
	t.Cleanup(func() { spec.HostLauncher = prev })

	it.mm = mockmodel.New(script)
	t.Cleanup(it.mm.Close)
	auth := `auth: { pi: { api_key: "env:AGENTYARD_IT_PI_KEY" } }`
	model, provider := "anthropic/claude-sonnet-5-5", "anthropic"
	sources := map[string]creds.Source{}
	if mode == "reuse" {
		auth = `auth: { pi: { mode: reuse } }`
		login := filepath.Join(home, "host-pi-auth.json")
		exp := time.Now().Add(6 * time.Hour).UnixMilli()
		os.WriteFile(login, []byte(fmt.Sprintf(`{"anthropic":{"type":"oauth","access":"sk-ant-oat01-FAKE-host-login-not-real","refresh":"sk-ant-ort01-FAKE-refresh","expires":%d}}`, exp)), 0o600)
		sources[pi.Name] = creds.File{Path: login, Host: pi.Adapter{}.Auth().Host}
	} else if mode == "reuse-key" {
		auth, model, provider = `auth: { pi: { mode: reuse } }`, "openai/gpt-4.1", "openai"
		// The host pi's own home: its auth.json keeps the key as a command.
		hostHome := filepath.Join(home, "hosthome")
		os.MkdirAll(filepath.Join(hostHome, ".pi", "agent"), 0o700)
		os.WriteFile(filepath.Join(hostHome, ".pi", "agent", "auth.json"), []byte(`{"openai":{"type":"api_key","key":"!printf %s sk-proj-FAKE-host-key-not-real"}}`), 0o600)
		h := &creds.Host{OS: runtime.GOOS, HomeDir: hostHome, Env: func(string) string { return "" }}
		sources[pi.Name] = creds.OwnOn(pi.Adapter{}.Auth().Host, func(string) string { return "" }, creds.HostRunner, h)
		check := &creds.HostLoginCheck{Sources: sources, Home: home}
		spec.SetHostMeta(check.Meta)
		t.Cleanup(func() { spec.SetHostMeta(nil) })
	} else {
		t.Setenv("AGENTYARD_IT_PI_KEY", "sk-ant-api03-fake-key-for-the-it")
	}
	mesh, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf(`projects:
  %s: { path: %s, harness: pi, isolation: none, permissions: skip, model: %s, instructions: "AGENTYARD-IT-INSTRUCTIONS: answer tersely.", %s }
  %s: { path: %s, isolation: none, approval_required: true }
peers:
  %s: [%s]
  %s: [%s]
`, it.name, ws, model, auth, it.lead, ws2, it.name, it.lead, it.lead, it.name)), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(mesh, it.name)
	if err != nil {
		t.Fatal(err)
	}
	// pi's anthropic provider at the mock model: models.json is pi's, so
	// agentyard leaves it alone.
	it.state = s.StateDir(home)
	os.MkdirAll(pi.ConfigDir(it.state), 0o700)
	os.WriteFile(filepath.Join(pi.ConfigDir(it.state), "models.json"), []byte(fmt.Sprintf(`{"providers":{%q:{"baseUrl":%q}}}`, provider, it.mm.URL()+map[string]string{"openai": "/v1"}[provider])), 0o600)

	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	it.aud = aud
	t.Cleanup(func() { aud.Close() })
	it.rd = rex.New(rex.WithServer(rx))
	hh := hostdrv.Harness{
		Creds: &creds.Projector{Home: home, Getenv: os.Getenv, Sources: sources},
		Swap:  func(context.Context) (hostdrv.Swapper, error) { return stubSwap{home}, nil },
	}
	it.b, err = broker.New(broker.Config{
		Dir: home, Mesh: mesh, TZ: "UTC", Rex: it.rd, Audit: aud, Checkpoints: noCheckpoints{},
		Isolation: spec.IsolationNone, HostExe: exe, UserHome: home, HostUser: os.Getenv("USER"),
		HostHarness: hh, Harness: hh, VM: hostdrv.VM{}, Templates: hostdrv.Templates{},
		Progress: progress.SinkFunc(func(e progress.Event) {
			if e.Status != progress.Start {
				t.Logf("progress %s %s %s: %s %v", e.Agent, e.Step, e.Status, e.Msg, e.Detail)
			}
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := it.b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(it.b.Close)
	ctx, cancel := context.WithCancel(context.Background())
	it.ctx = ctx
	t.Cleanup(cancel)
	if err := it.b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { it.b.Stop(it.name) })
	return it
}

func (it *itRun) live() state.State {
	l, _ := it.b.Live(it.ctx)
	st := l[it.name].State
	if len(it.seen) == 0 || it.seen[len(it.seen)-1] != st {
		it.seen = append(it.seen, st)
	}
	return st
}

func (it *itRun) block() string {
	id, ok, err := it.rd.FindSession(it.ctx, it.name)
	if err != nil || !ok {
		it.t.Fatalf("no session: %v", err)
	}
	wins, _ := it.rd.Layout(it.ctx, id)
	for _, w := range wins {
		for _, blk := range w.Blocks {
			return blk
		}
	}
	it.t.Fatal("no block")
	return ""
}

func (it *itRun) screen() string {
	c, err := it.rd.Capture(it.ctx, it.block())
	if err != nil {
		return err.Error()
	}
	return plain(c.VT)
}

// checkBox reads pi's input box as delivery does: empty, then with text.
func (it *itRun) checkBox() {
	t := it.t
	read := func() harness.Box {
		c, err := it.rd.Capture(it.ctx, it.block())
		if err != nil {
			t.Fatal(err)
		}
		if d := os.Getenv("AGENTYARD_IT_PI_SCREENS"); d != "" {
			os.WriteFile(filepath.Join(d, fmt.Sprintf("pi-%d.vt", time.Now().UnixNano())), []byte(c.VT+fmt.Sprintf("\x1b[%d;%dH", c.CursorRow, c.CursorCol)), 0o600)
		}
		return pi.Adapter{}.Status().Screen(c.VT, c.Rows, c.CursorRow, c.CursorCol)
	}
	if res := read(); res.State != harness.BoxEmpty {
		t.Errorf("idle box = %+v; screen:\n%s", res, it.screen())
	}
	blk := it.block()
	it.rd.Write(it.ctx, blk, "hello pi")
	time.Sleep(time.Second)
	if res := read(); res.State != harness.BoxText || res.Text != "hello pi" {
		t.Errorf("typed box = %+v; screen:\n%s", res, it.screen())
	}
	it.rd.Write(it.ctx, blk, strings.Repeat("\x7f", len("hello pi")))
	time.Sleep(time.Second)
	if res := read(); res.State != harness.BoxEmpty {
		t.Errorf("cleared box = %+v", res)
	}
}

func (it *itRun) waitState(want state.State, d time.Duration) {
	it.t.Helper()
	deadline := time.Now().Add(d)
	for it.live() != want {
		if time.Now().After(deadline) {
			it.t.Fatalf("not %s after %s (states %v); screen:\n%s", want, d, it.seen, it.screen())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (it *itRun) typeIn(text string) {
	it.t.Helper()
	blk := it.block()
	if err := it.rd.Write(it.ctx, blk, text); err != nil {
		it.t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := it.rd.Write(it.ctx, blk, "\r"); err != nil {
		it.t.Fatal(err)
	}
}

func (it *itRun) wait(ok func(mockmodel.Request) bool, d time.Duration) mockmodel.Request {
	it.t.Helper()
	ctx, cancel := context.WithTimeout(it.ctx, d)
	defer cancel()
	r, err := it.mm.Wait(ctx, ok)
	if err != nil {
		for _, r := range it.mm.Requests() {
			it.t.Logf("request %s %s turn %d user %.200q results %.300s", r.Time.Format("15:04:05.000"), r.Path, r.Turn, r.UserText, fmt.Sprintf("%+v", r.ToolResults))
		}
		it.t.Fatalf("no such request: %v (states %v); screen:\n%s", err, it.seen, it.screen())
	}
	return r
}

func (it *itRun) audit() {
	entries, _ := it.aud.Query(it.ctx, audit.Filter{Agent: it.name})
	var kinds []string
	for _, e := range entries {
		k := e.Kind
		if ev, ok := e.Detail["event"].(string); ok {
			k += ":" + ev
		}
		kinds = append(kinds, k)
	}
	it.t.Logf("audit: %v", kinds)
	for _, want := range []string{"spawned", "hook:session_start", "task_created", "reply_returned"} {
		if !slices.Contains(kinds, want) {
			it.t.Errorf("audit lacks %s", want)
		}
	}
}

func startITRex(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "smtr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { srv.Process.Signal(syscall.SIGTERM); srv.Wait() }) })
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, _ := exec.Command("rex", "-S", addr, "--autostart=false", "api", "call", "server.status").CombinedOutput()
		if strings.Contains(string(out), "instance_id") {
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatalf("rex server didn't start: %s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// plain strips escape sequences from a VT capture, for logs.
func plain(vt string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(vt))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		rs := []rune(sc.Text())
		var out []rune
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b {
				j := i + 1
				if j < len(rs) && rs[j] == '[' {
					for j++; j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e); j++ {
					}
				} else if j < len(rs) && rs[j] == ']' {
					for ; j < len(rs) && rs[j] != 0x07; j++ {
					}
				}
				i = j
				continue
			}
			out = append(out, rs[i])
		}
		b.WriteString(strings.TrimRight(string(out), " ") + "\n")
	}
	return b.String()
}
