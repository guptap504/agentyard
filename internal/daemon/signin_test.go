package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
)

// signRex is the fake Rex whose sign-in terminals run their program for
// real, as the user, with home as HOME.
type signRex struct {
	*fake.Rex
	home string

	mu     sync.Mutex
	opened [][]string
	procs  map[string]*signProc // by session
}

type signProc struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (r *signRex) OpenProgram(_ context.Context, label, window, dir string, argv []string) (driver.Block, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir, c.Env = dir, []string{"HOME=" + r.home, "PATH=/usr/bin:/bin"}
	if err := c.Start(); err != nil {
		return driver.Block{}, err
	}
	p := &signProc{c, make(chan struct{})}
	go func() { _ = c.Wait(); close(p.done) }()
	r.opened = append(r.opened, argv)
	id := fmt.Sprintf("%s-%d", label, len(r.opened))
	r.procs[id] = p
	return driver.Block{SessionID: id, ID: "b-" + id, Window: "w-" + id}, nil
}

func (r *signRex) Process(ctx context.Context, sid, block string) (driver.Proc, error) {
	r.mu.Lock()
	p := r.procs[sid]
	r.mu.Unlock()
	if p == nil {
		if strings.HasPrefix(sid, "agentyard_signin_") {
			return driver.Proc{}, driver.ErrNoBlock
		}
		return r.Rex.Process(ctx, sid, block)
	}
	select {
	case <-p.done:
		return driver.Proc{Started: true, Exited: true, Code: p.cmd.ProcessState.ExitCode()}, nil
	default:
		return driver.Proc{Started: true}, nil
	}
}

func (r *signRex) DestroySession(ctx context.Context, sid string) error {
	r.mu.Lock()
	p := r.procs[sid]
	delete(r.procs, sid)
	r.mu.Unlock()
	if p == nil {
		if strings.HasPrefix(sid, "agentyard_signin_") {
			return nil
		}
		return r.Rex.DestroySession(ctx, sid)
	}
	_ = p.cmd.Process.Kill()
	<-p.done
	return nil
}

func (r *signRex) Labelled(_ context.Context, prefix string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for id := range r.procs {
		if strings.HasPrefix(id, prefix) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (r *signRex) count() (opened, open int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.opened), len(r.procs)
}

// signHome is a user with no login of any harness, whose codex program is
// a script in a folder with a space and a quote: it does what the file
// "do" says.
type signHome struct {
	user, home, bin string
	rex             *signRex
	*testDaemon
}

func jwt(exp time.Time) string {
	b, _ := json.Marshal(map[string]any{"exp": exp.Unix()})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(b) + ".fake"
}

func codexLogin(exp time.Time) string {
	b, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "last_refresh": time.Now().UTC().Format(time.RFC3339),
		"tokens": map[string]any{"id_token": jwt(exp), "access_token": jwt(exp), "refresh_token": "fake-refresh", "account_id": "acct"}})
	return string(b)
}

// noItem is the host with nothing in any store: what `security` and gh
// answer then.
func noItem(ctx context.Context, name string, _ ...string) ([]byte, error) {
	code := "1"
	if name == "security" {
		code = "44"
	}
	return nil, exec.CommandContext(ctx, "/bin/sh", "-c", "exit "+code).Run()
}

func newSignHome(t *testing.T, mesh string) *signHome {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("its programs are shell scripts")
	}
	tmp := testkit.ShortDir(t)
	h := &signHome{user: filepath.Join(tmp, "u"), home: filepath.Join(tmp, "h"), bin: filepath.Join(tmp, "it's my bin")}
	for _, d := range []string{h.user, h.home, h.bin, filepath.Join(h.user, "one"), filepath.Join(h.user, "two")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", h.bin+":/usr/bin:/bin")
	t.Setenv("HOME", h.user)
	h.program(t, "codex")
	h.will(t, "hang")
	os.WriteFile(config.MeshFile(h.home), []byte(strings.ReplaceAll(mesh, "$U", h.user)), 0o600)
	h.start(t)
	return h
}

func (h *signHome) program(t *testing.T, name string) {
	t.Helper()
	script := `#!/bin/sh
case "$1" in --version) echo 99.0.0; exit;; esac
echo "$@" >> "$HOME/ran"
while :; do
	case "$(cat "$HOME/do")" in
	login) mkdir -p "$HOME/.codex"; cp "$HOME/login" "$HOME/.codex/auth.json"; echo signed in; exit 0;;
	nothing) exit 0;;
	fail) exit 3;;
	esac
	sleep 0.1
done
`
	if err := os.WriteFile(filepath.Join(h.bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (h *signHome) will(t *testing.T, do string) {
	os.WriteFile(filepath.Join(h.user, "login"), []byte(codexLogin(time.Now().Add(10*24*time.Hour))), 0o600)
	if err := os.WriteFile(filepath.Join(h.user, "do"), []byte(do), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h *signHome) start(t *testing.T) {
	h.rex = &signRex{Rex: fake.NewRex(), home: h.user, procs: map[string]*signProc{}}
	h.testDaemon = startTestDaemonWith(t, context.Background(), h.user, h.home, LinkOptions{}, func(o *Options) {
		o.CheckLogins, o.Run = true, noItem
		o.Drivers.Rex = h.rex
	}, h.rex.Rex)
}

func (h *signHome) live(agent string) registry.Live {
	l, _ := h.d.Live(context.Background())
	return l[agent]
}

func (h *signHome) ask(t *testing.T, p control.SignInParams) control.SignInResult {
	t.Helper()
	r, err := h.d.SignIn(context.Background(), p)
	if err != nil {
		t.Fatalf("%+v: %v", p, err)
	}
	return r
}

func soon(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 400 {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func waits(h *signHome, agent string) func() bool {
	return func() bool { return h.live(agent).StateReason == state.ReasonNoLogin }
}

func runs(h *signHome, agent string) func() bool {
	return func() bool {
		l := h.live(agent)
		return !l.StateReason.StartFailed() && slices.Contains([]state.State{state.Idle, state.Starting, state.Working}, l.State)
	}
}

const twoCodex = `
projects:
  one: { path: $U/one, harness: codex, auth: { codex: { mode: reuse } } }
  two: { path: $U/two, harness: codex, auth: { codex: { mode: reuse } } }
`

// Two agents wait for one login: nothing starts, both say why and where
// was looked, one sign-in runs, and both start once it's there.
func TestSignInHereStartsWhatWaited(t *testing.T) {
	h := newSignHome(t, twoCodex)
	ctx := context.Background()
	if _, err := h.d.Up(ctx, []string{"one", "two"}); err != nil {
		t.Fatal(err)
	}
	soon(t, "both wait", func() bool { return waits(h, "one")() && waits(h, "two")() })
	auth := filepath.Join(h.user, ".codex", "auth.json")
	n := h.ask(t, control.SignInParams{Action: control.SignInLook, Agent: "one"}).Need
	if n == nil || n.State != signin.Missing || !strings.Contains(n.Text(""), auth) || !n.CanHere() || !n.CanAgent() {
		t.Fatalf("need %+v", n)
	}
	quoted := "'" + strings.ReplaceAll(filepath.Join(h.bin, "codex"), "'", `'\''`) + "' login"
	if n.Command != quoted {
		t.Errorf("command %q, want %q", n.Command, quoted)
	}
	if e := h.live("one").StartError; !strings.Contains(e, "~/.codex/auth.json") || !strings.Contains(e, "No Codex login was found") {
		t.Errorf("start error %q", e)
	}
	r := h.ask(t, control.SignInParams{Action: control.SignInStart, Agent: "one"}).Run
	if r2 := h.ask(t, control.SignInParams{Action: control.SignInStart, Agent: "two"}).Run; r2.SessionID != r.SessionID {
		t.Errorf("two sign-ins at once: %s and %s", r.SessionID, r2.SessionID)
	}
	h.will(t, "login")
	soon(t, "found", func() bool {
		return h.ask(t, control.SignInParams{Action: control.SignInStatus, Harness: "codex"}).Run.Found != ""
	})
	soon(t, "both start", func() bool { return runs(h, "one")() && runs(h, "two")() })
	if _, open := h.rex.count(); open != 0 {
		t.Error("the sign-in's terminal stays")
	}
	if strings.Contains(h.log.String(), "fake-refresh") {
		t.Error("the login is in the log")
	}
	if h.ask(t, control.SignInParams{Action: control.SignInLook, Agent: "one"}).Need != nil {
		t.Error("still needs a login")
	}
}

func TestSignInThatMakesNone(t *testing.T) {
	h := newSignHome(t, twoCodex)
	h.d.Up(context.Background(), []string{"one"})
	soon(t, "waits", waits(h, "one"))
	for _, c := range []struct {
		do   string
		code int
	}{{"nothing", 0}, {"fail", 3}} {
		h.will(t, c.do)
		h.ask(t, control.SignInParams{Action: control.SignInStart, Agent: "one"})
		var r *control.SignInRun
		soon(t, "ends", func() bool {
			r = h.ask(t, control.SignInParams{Action: control.SignInStatus, Harness: "codex"}).Run
			return r.Exited
		})
		if r.Found != "" || r.Code != c.code || !waits(h, "one")() {
			t.Errorf("%s: %+v, %s", c.do, r, h.live("one").StateReason)
		}
	}
	// One that hangs is cancelled; its program ends with it.
	h.will(t, "hang")
	h.ask(t, control.SignInParams{Action: control.SignInStart, Agent: "one"})
	h.ask(t, control.SignInParams{Action: control.SignInEnd, Harness: "codex"})
	if _, open := h.rex.count(); open != 0 {
		t.Error("cancelled, and its program runs on")
	}
	if _, err := h.d.SignIn(context.Background(), control.SignInParams{Action: control.SignInStatus, Harness: "codex"}); err == nil {
		t.Error("a cancelled sign-in has a status")
	}
	h.ask(t, control.SignInParams{Action: control.SignInEnd, Harness: "codex"}) // twice is fine
	// Its window closed under it.
	run := h.ask(t, control.SignInParams{Action: control.SignInStart, Agent: "one"}).Run
	h.rex.DestroySession(context.Background(), run.SessionID)
	soon(t, "seen closed", func() bool {
		return h.ask(t, control.SignInParams{Action: control.SignInStatus, Harness: "codex"}).Run.Exited
	})
	if !waits(h, "one")() {
		t.Error("it doesn't wait any more")
	}
}

// The user signs in in a terminal of their own: it's noticed.
func TestLoginAppearsByItself(t *testing.T) {
	h := newSignHome(t, twoCodex)
	h.d.Up(context.Background(), []string{"one"})
	soon(t, "waits", waits(h, "one"))
	f := filepath.Join(h.user, ".codex", "auth.json")
	os.MkdirAll(filepath.Dir(f), 0o700)
	os.WriteFile(f, []byte(`{"tok`), 0o600) // half written
	time.Sleep(4 * time.Second)
	if !waits(h, "one")() {
		t.Fatalf("started on half a login: %+v", h.live("one"))
	}
	os.WriteFile(f, []byte(codexLogin(time.Now().Add(9*24*time.Hour))), 0o600)
	soon(t, "starts", runs(h, "one"))
	if o, _ := h.rex.count(); o != 0 {
		t.Error("a sign-in ran")
	}
	// Two never was asked for: it stays stopped.
	if s := h.live("two").State; s != state.Stopped {
		t.Errorf("two is %s", s)
	}
}

// A user who stops a waiting agent has cancelled: a later login starts
// nothing.
func TestStoppedStopsWaiting(t *testing.T) {
	h := newSignHome(t, twoCodex)
	ctx := context.Background()
	h.d.Up(ctx, []string{"one"})
	soon(t, "waits", waits(h, "one"))
	if err := h.d.Stop(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(h.user, ".codex", "auth.json")
	os.MkdirAll(filepath.Dir(f), 0o700)
	os.WriteFile(f, []byte(codexLogin(time.Now().Add(9*24*time.Hour))), 0o600)
	time.Sleep(5 * time.Second)
	if l := h.live("one"); l.State != state.Stopped {
		t.Errorf("after stop: %+v", l)
	}
}

func TestExpiredLoginIsSaidSo(t *testing.T) {
	h := newSignHome(t, twoCodex)
	f := filepath.Join(h.user, ".codex", "auth.json")
	os.MkdirAll(filepath.Dir(f), 0o700)
	os.WriteFile(f, []byte(codexLogin(time.Now().Add(-time.Hour))), 0o600)
	n := h.ask(t, control.SignInParams{Action: control.SignInLook, Agent: "one"}).Need
	if n == nil || n.State != signin.Expired || !strings.Contains(n.Title(), "has expired") || !strings.Contains(n.Detail, f) {
		t.Errorf("%+v", n)
	}
}

// Nothing but a user asks for a sign-in; a daemon that was killed leaves
// no terminal behind for long.
func TestSignInOverTheLink(t *testing.T) {
	h := newSignHome(t, twoCodex)
	for _, p := range []control.SignInParams{{Action: control.SignInStart, Harness: "codex", Host: "elsewhere"}, {Action: control.SignInLook, Agent: "one@x"}} {
		b, _ := json.Marshal(p)
		if _, err := (&linkLocal{h.d}).Control(context.Background(), "peer", link.ControlParams{Method: control.MethodSignIn, Params: b}); err == nil {
			t.Errorf("%+v from another host went on", p)
		}
	}
	if o, _ := h.rex.count(); o != 0 {
		t.Error("a program ran")
	}
	b, _ := json.Marshal(control.SignInParams{Action: control.SignInLook, Agent: "one"})
	got, err := (&linkLocal{h.d}).Control(context.Background(), "peer", link.ControlParams{Method: control.MethodSignIn, Params: b})
	if err != nil {
		t.Fatal(err)
	}
	if r := got.(control.SignInResult); r.Need == nil || !strings.HasSuffix(r.Need.Command, " login --device-auth") {
		t.Errorf("remote need %+v", r.Need)
	}
}

func TestSignInWithoutItsProgram(t *testing.T) {
	h := newSignHome(t, twoCodex)
	os.Remove(filepath.Join(h.bin, "codex"))
	n := h.ask(t, control.SignInParams{Action: control.SignInLook, Agent: "one"}).Need
	if n == nil || !n.NotInstalled || n.Command != "" {
		t.Errorf("%+v", n)
	}
	if _, err := h.d.SignIn(context.Background(), control.SignInParams{Action: control.SignInStart, Agent: "one"}); err == nil || !strings.Contains(err.Error(), "installing Codex") {
		t.Errorf("start: %v", err)
	}
	for _, p := range []control.SignInParams{{Action: "steal", Harness: "codex"}, {Action: control.SignInStart, Harness: "nope"}, {Action: control.SignInStart}, {Action: control.SignInLook, Agent: "nobody"}} {
		if _, err := h.d.SignIn(context.Background(), p); err == nil {
			t.Errorf("%+v went on", p)
		}
	}
}

// A login made in an agent's own window while it reuses this machine's is
// said, and never copied out.
func TestOwnLoginInItsWindow(t *testing.T) {
	h := newSignHome(t, twoCodex)
	f := filepath.Join(h.user, ".codex", "auth.json")
	os.MkdirAll(filepath.Dir(f), 0o700)
	host := codexLogin(time.Now().Add(9 * 24 * time.Hour))
	os.WriteFile(f, []byte(host), 0o600)
	h.d.Up(context.Background(), []string{"one"})
	soon(t, "runs", runs(h, "one"))
	s, _ := h.d.specOf("one")
	a, _ := harness.Get("codex")
	var file string
	for _, g := range []string{"home", ""} { // its config folder, wherever the adapter has it
		for _, c := range []string{".codex", "codex"} {
			p := filepath.Join(s.StateDir(h.home), g, c, "auth.json")
			os.MkdirAll(filepath.Dir(p), 0o700)
			os.WriteFile(p, []byte(codexLogin(time.Now().Add(5*24*time.Hour))), 0o600)
			if a.Auth().Host.Own(s.StateDir(h.home)) && file == "" {
				file = p
			}
		}
	}
	if file == "" {
		t.Fatal("no place of its login was found")
	}
	soon(t, "said", func() bool { return h.live("one").OwnLogin })
	if b, _ := os.ReadFile(f); string(b) != host {
		t.Error("the machine's login was changed")
	}
	os.RemoveAll(filepath.Dir(file))
	soon(t, "unsaid", func() bool { return !h.live("one").OwnLogin })
}

// An agent that's to have a login of its own and has none says how to make
// it, also when its harness shows no sign-in screen, and until it's made.
func TestSaysHowToSignInFirst(t *testing.T) {
	h := newSignHome(t, "projects:\n  one: { path: $U/one, harness: pi, auth: { pi: { mode: login } } }\n")
	h.d.Up(context.Background(), []string{"one"})
	soon(t, "said", func() bool { return strings.Contains(h.live("one").SignIn, "/login") })
	s, _ := h.d.specOf("one")
	a, _ := harness.Get("pi")
	dir := filepath.Join(s.StateDir(h.home), "pi")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"anthropic":{"type":"oauth","access":"x","refresh":"y","expires":1}}`), 0o600)
	if !a.Auth().Host.Own(s.StateDir(h.home)) {
		t.Fatal("no place of its login was found")
	}
	soon(t, "unsaid", func() bool { return h.live("one").SignIn == "" })
}

// TestLoginNeedEverywhere: the same check and question for every harness,
// isolation level and mode.
func TestLoginNeedEverywhere(t *testing.T) {
	h := newSignHome(t, "projects: {}\n")
	type row struct{ harness, iso, mode string }
	texts := map[string]map[string]bool{}
	n := 0
	for _, a := range harness.All() {
		name := a.Info().Name
		if a.Auth().Host == nil {
			continue
		}
		for _, iso := range []string{"none", "vm", "gvisor", "container"} {
			for _, mode := range []string{"", "reuse", "login", "api_key"} {
				at := row{name, iso, mode}
				auth := ""
				switch mode {
				case "reuse", "login":
					auth = fmt.Sprintf(", auth: { %s: { mode: %s } }", name, mode)
				case "api_key":
					auth = fmt.Sprintf(", auth: { %s: { api_key: env:FAKE_KEY } }", name)
				}
				isoKey := map[string]string{"vm": spec.IsolationVM, "none": spec.IsolationNone, "gvisor": spec.IsolationGVisor, "container": spec.IsolationContainer}[iso]
				m, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("projects:\n  p: { path: %s/one, harness: %s, isolation: %s%s }\n", h.user, name, isoKey, auth)), h.user)
				if err != nil {
					t.Fatalf("%+v: %v", at, err)
				}
				s, err := spec.Resolve(m, "p")
				if err != nil {
					t.Fatalf("%+v: %v", at, err)
				}
				p, err := spec.PlanSpawn(s, spec.Env{Dir: h.home, TZ: "UTC", UserHome: h.user, HostExe: "/x/agentyard",
					OwnLoginOf: func(string) bool { return false }, HostLogins: creds.HostLoginsOf(h.d.srcs),
					Container: &spec.ContainerEnv{Engine: "/x/docker"}, GVisor: &spec.GVisorEnv{Runsc: "/x/runsc", Root: "/x/r", Arch: "arm64"}})
				if err != nil {
					if name != "claude" || mode != "login" { // a mode it doesn't have there
						t.Errorf("%+v: no plan: %v", at, err)
					}
					continue
				}
				n++
				need := h.d.Login(context.Background(), s, p)
				if p.AuthMode == harness.AuthAPIKey || p.AuthMode == spec.AuthLogin && !s.Auth.Default {
					if need != nil {
						t.Errorf("%+v: asks for a login: %s", at, need.Title())
					}
					continue
				}
				if need == nil {
					t.Logf("%+v: nothing asked (plan %s, default %v)", at, p.AuthMode, s.Auth.Default)
					if mode == "reuse" {
						t.Errorf("%+v: reuse with no login isn't asked about (plan %s)", at, p.AuthMode)
					}
					continue
				}
				if need.State != signin.Missing || len(need.Places) == 0 || !need.NotInstalled && need.Command == "" {
					t.Errorf("%+v: %+v", at, need)
				}
				if need.AgentHow == "" && need.AgentWhy == "" {
					t.Errorf("%+v: neither how nor why for this agent only", at)
				}
				if texts[name] == nil {
					texts[name] = map[string]bool{}
				}
				texts[name][need.Text("")] = true
			}
		}
	}
	for name, ts := range texts {
		if len(ts) != 1 {
			t.Errorf("%s: %d wordings: %v", name, len(ts), ts)
		}
	}
	t.Logf("%d combinations", n)
}

// A harness some of whose models need no login: with none on the machine an
// agent on one starts signed out, at every isolation and with reuse asked
// for by name, and isn't said to wait at a sign-in screen. Only a model the
// harness says it can't use as it is, or another provider's, is asked about.
func TestOptionalLogin(t *testing.T) {
	h := newSignHome(t, "projects: {}\n")
	tested := 0
	for _, a := range harness.All() {
		host := a.Auth().Host
		if host == nil || len(host.Optional) == 0 {
			continue
		}
		tested++
		name, pre := a.Info().Name, host.Optional[0]
		for _, m := range []string{"other/x", strings.TrimSuffix(pre, "/") + "-more/x"} {
			if host.NoLogin(m) {
				t.Errorf("%s: %s needs no login", name, m)
			}
		}
		list := "#!/bin/sh\ncase \"$1\" in --version) echo 99.0.0;; *) echo " + pre + "free-one;; esac\n"
		if err := os.WriteFile(filepath.Join(h.bin, a.Info().Binary), []byte(list), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, iso := range []string{spec.IsolationNone, spec.IsolationVM, spec.IsolationGVisor, spec.IsolationContainer} {
			for _, auth := range []string{"", fmt.Sprintf(", auth: { %s: { mode: reuse } }", name)} {
				for model, asks := range map[string]bool{"": false, pre + "free-one": false, pre + "paid-one": true, "groq/x": true} {
					at := fmt.Sprintf("%s, %s, model %q%s", name, iso, model, auth)
					set := ""
					if model != "" {
						set = ", model: " + model
					}
					m, err := config.ParseMesh("mesh.yaml", []byte(fmt.Sprintf("projects:\n  p: { path: %s/one, harness: %s, isolation: %s%s%s }\n", h.user, name, iso, set, auth)), h.user)
					if err != nil {
						t.Fatal(at, err)
					}
					s, err := spec.Resolve(m, "p")
					if err != nil {
						t.Fatal(at, err)
					}
					p, err := spec.PlanSpawn(s, spec.Env{Dir: h.home, TZ: "UTC", UserHome: h.user, HostExe: "/x/agentyard",
						OwnLoginOf: func(string) bool { return false }, HostLogins: creds.HostLoginsOf(h.d.srcs),
						Container: &spec.ContainerEnv{Engine: "/x/docker"}, GVisor: &spec.GVisorEnv{Runsc: "/x/runsc", Root: "/x/r", Arch: "arm64"}})
					if err != nil {
						t.Fatal(at, err)
					}
					need := h.d.Login(t.Context(), s, p)
					if (need != nil) != asks {
						t.Errorf("%s: asked %v: %+v", at, need != nil, need)
					}
					if need != nil && (need.State != signin.Missing || need.AgentHow == "") {
						t.Errorf("%s: %+v", at, need)
					}
					if !asks && (len(p.Credentials) != 0 || p.AuthMode != spec.AuthLogin) {
						t.Errorf("%s: it would start with %s %+v", at, p.AuthMode, p.Credentials)
					}
					if h.d.AtSignIn(t.Context(), s, p) {
						t.Errorf("%s: said to begin at a sign-in screen", at)
					}
				}
			}
		}
		// Signing in stays there to choose, for the machine.
		r := h.ask(t, control.SignInParams{Action: control.SignInLook, Harness: name})
		if r.Need == nil || r.Need.State != signin.Missing {
			t.Errorf("%s: no way to sign in from the settings: %+v", name, r.Need)
		}
		for _, l := range h.d.hostLogins(t.Context()) {
			if l.Harness == name && (l.Here || len(l.Optional) == 0 || !strings.Contains(l.Detail, host.Text.Optional)) {
				t.Errorf("%s: %+v", name, l)
			}
		}
	}
	if tested == 0 {
		t.Error("no harness was tried")
	}
}

// An unisolated harness that uses this account's own login has one in the
// Keychain: it's seen to be there, and never read.
func TestOwnItemIsntRead(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS's Keychain")
	}
	h := newSignHome(t, "projects: { one: { path: $U/one, isolation: none } }\n")
	s, err := h.d.specOf("one")
	if err != nil {
		t.Fatal(err)
	}
	p, err := h.d.Broker.PlanOf(s)
	if err != nil || p.AuthMode != harness.AuthHost {
		t.Fatalf("%+v, %v", p, err)
	}
	if n := h.d.Login(context.Background(), s, p); n == nil || n.State != signin.Missing || len(n.Places) < 4 {
		t.Fatalf("with none: %+v", n)
	}
	a, _ := harness.Get(s.Harness)
	h.d.hostEnv.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, "-w") {
			t.Errorf("read: %v", args)
		}
		if slices.Contains(args, a.Auth().Host.Keychain.Service) {
			return []byte(`    "mdat"<timedate>=0x3230  "20261225010101Z\000"`), nil
		}
		return noItem(ctx, name)
	}
	if n := h.d.Login(context.Background(), s, p); n != nil {
		t.Errorf("with one: %+v", n)
	}
}

// A login that's there and was refused is asked about when asked again,
// and only then.
func TestRefusedLoginIsAskedAbout(t *testing.T) {
	h := newSignHome(t, "projects: { one: { path: $U/one, harness: codex, isolation: vm } }\n")
	os.MkdirAll(filepath.Join(h.user, ".codex"), 0o700)
	os.WriteFile(filepath.Join(h.user, ".codex", "auth.json"), []byte(codexLogin(time.Now().Add(240*time.Hour))), 0o600)
	p := control.SignInParams{Action: "look", Harness: "codex"}
	if n := h.ask(t, p).Need; n != nil {
		t.Fatalf("a good login: %+v", n)
	}
	p.Again = true
	n := h.ask(t, p).Need
	if n == nil || n.State != signin.Refused || !n.CanHere() || !strings.Contains(n.Title(), "was refused") {
		t.Fatalf("refused: %+v", n)
	}
}

// The command to copy is one the user's shell runs, wherever the program is:
// on Windows an account's folder may have a $, a space or a quote.
func TestSignInCommandLine(t *testing.T) {
	for _, c := range []struct {
		goos string
		argv []string
		want string
	}{
		{"windows", []string{`C:\Users\ann\.local\bin\tool.exe`, "auth", "login"}, `C:\Users\ann\.local\bin\tool.exe auth login`},
		{"windows", []string{`C:\Users\Ann B\tool.exe`, "login"}, `& 'C:\Users\Ann B\tool.exe' login`},
		{"windows", []string{`C:\Users\$ann` + "`n" + `\tool.exe`, "a b"}, `& 'C:\Users\$ann` + "`n" + `\tool.exe' 'a b'`},
		{"windows", []string{`C:\Users\O'Neil\tool.exe`}, `& 'C:\Users\O''Neil\tool.exe'`},
		{"windows", []string{"C:\\Users\\O\u2019Neil\\tool.exe"}, "& 'C:\\Users\\O\u2019\u2019Neil\\tool.exe'"},
		{"darwin", []string{"/Users/O'Neil/tool", "login"}, `'/Users/O'\''Neil/tool' login`},
		{"linux", []string{"/usr/bin/tool", "login", ""}, `/usr/bin/tool login ''`},
	} {
		if got := commandLine(c.goos, c.argv); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.goos, c.argv, got, c.want)
		}
	}
}
