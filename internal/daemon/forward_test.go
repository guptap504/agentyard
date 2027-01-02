package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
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
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/testkit"
)

// lender is a pair of daemons: a, the user's computer, with every harness's
// login, and b, a server with none, that a dials.
type lender struct {
	t            *testing.T
	ctx          context.Context
	tmp          string
	homeA, homeB string
	a, b         *testDaemon
	stopB        func()

	mu   sync.Mutex
	env  map[string]string // the user's environment on a
	cut  bool
	conn net.Conn
}

func expiring(exp time.Time) string {
	seg := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return seg(`{"alg":"none"}`) + "." + seg(fmt.Sprintf(`{"exp":%d}`, exp.Unix())) + "." + seg("fake")
}

func (l *lender) write(rel, text string) {
	l.t.Helper()
	p := filepath.Join(l.tmp, rel)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(text), 0o600)); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lender) codex(exp time.Time) string {
	tok := expiring(exp)
	l.write("user-a/codex/auth.json", fmt.Sprintf(`{"auth_mode":"chatgpt","tokens":{"access_token":%q,"refresh_token":"fake-refresh-token","account_id":"acct-1"}}`, tok))
	return tok
}

func (l *lender) set(k, v string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.env[k] = v
}

func (l *lender) dial(ctx context.Context, h config.Host) (link.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cut {
		return nil, errors.New("the network is down")
	}
	c, err := net.Dial("unix", link.SocketPath(l.homeB))
	if err != nil {
		return nil, err
	}
	l.conn = c
	return unixConn{c}, nil
}

// link cuts the link, or lets it come back, and waits for that.
func (l *lender) link(up bool) {
	l.t.Helper()
	l.mu.Lock()
	l.cut = !up
	if !up && l.conn != nil {
		l.conn.Close()
	}
	l.mu.Unlock()
	if up {
		l.a.d.links.Load().Retry()
	}
	is := func(d *Daemon, to string) bool {
		return slices.ContainsFunc(d.Links(), func(i control.LinkInfo) bool { return i.Host == to && i.Up })
	}
	waitUntil(l.t, fmt.Sprintf("the link up: %v", up), 15*time.Second, func() bool { return is(l.a.d, "b") == up && is(l.b.d, "a") == up })
}

func (l *lender) mesh(home, old, new string) {
	l.t.Helper()
	p := filepath.Join(home, "mesh.yaml")
	b, err := os.ReadFile(p)
	if err != nil || !strings.Contains(string(b), old) {
		l.t.Fatalf("%q isn't in %s: %v", old, b, err)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

func (l *lender) reload(d *testDaemon) {
	l.t.Helper()
	d.d.ReloadConfig()
}

func (l *lender) startB() {
	ctx, cancel := context.WithCancel(l.ctx)
	user := filepath.Join(l.tmp, "user-b")
	l.b = startTestDaemonWith(l.t, ctx, l.tmp, l.homeB, LinkOptions{}, func(o *Options) {
		o.UserHome, o.Run = user, noKeychain
		o.UserEnv = func(string) string { return "" }
		o.Getenv = o.UserEnv
	}, fake.NewRex())
	ended := l.b.ended
	l.stopB = func() {
		l.t.Helper()
		cancel()
		select {
		case <-ended:
		case <-time.After(15 * time.Second):
			l.t.Fatal("b doesn't stop")
		}
	}
	l.t.Cleanup(cancel)
}

// noKeychain is a machine whose Keychain, gh and shells have nothing.
func noKeychain(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("exit status 44")
}

func newLender(t *testing.T, consent bool) *lender {
	t.Helper()
	tmp := testkit.ShortDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	l := &lender{t: t, ctx: ctx, tmp: tmp, homeA: filepath.Join(tmp, "a"), homeB: filepath.Join(tmp, "b")}
	user := filepath.Join(tmp, "user-a")
	l.env = map[string]string{
		"CODEX_HOME":        filepath.Join(user, "codex"),
		"ANTHROPIC_API_KEY": "sk-ant-api03-fake-of-a", "GEMINI_API_KEY": "AIza-fake-of-a", "GH_TOKEN": "gho_fakeofaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	l.codex(time.Now().Add(8 * time.Hour))
	l.write("user-a/.local/share/opencode/auth.json", `{"openai":{"type":"api","key":"sk-fake-openai-of-a"},"anthropic":{"type":"api","key":"sk-ant-api03-fake-oc-of-a"}}`)
	l.write("user-a/.gemini/"+"antigravity-cli/settings.json", `{"modelProvider":"gemini"}`)
	os.MkdirAll(filepath.Join(tmp, "user-b"), 0o700)
	projects, remote := "", ""
	for _, h := range harness.Names() {
		gitInit(t, filepath.Join(tmp, "repo", h))
		projects += fmt.Sprintf("  %s: { path: %s, harness: %s }\n", h, filepath.Join(tmp, "repo", h), h)
		remote += fmt.Sprintf("  %s: { host: b }\n", h)
	}
	l.write("a/mesh.yaml", fmt.Sprintf("self: a\nhosts:\n  b: { url: ssh://me@b, forward_login: %v }\nprojects:\n%s", consent, remote))
	l.write("b/mesh.yaml", "self: b\nhosts:\n  a: {}\nprojects:\n"+projects)
	l.startB()
	l.a = startTestDaemonWith(t, ctx, tmp, l.homeA, LinkOptions{Dial: l.dial, BackoffMax: 200 * time.Millisecond}, func(o *Options) {
		o.UserHome, o.Run = user, noKeychain
		o.UserEnv = func(k string) string {
			l.mu.Lock()
			defer l.mu.Unlock()
			return l.env[k]
		}
		o.Getenv = o.UserEnv
	}, fake.NewRex())
	l.link(true)
	return l
}

// use projects a harness's login on b as an agent's start there does, and
// returns the secrets kept there for it, by account.
func (l *lender) use(name string) (map[string]string, error) {
	a, _ := harness.Get(name)
	src := l.b.d.srcs[name]
	accounts := []string{""}
	if a.Auth().Host.Accounts != nil {
		ms, err := creds.AccountsOf(l.ctx, src)
		if err != nil {
			return nil, err
		}
		accounts = nil
		for _, m := range ms {
			accounts = append(accounts, m.AuthMethod)
		}
	}
	got := map[string]string{}
	for _, acct := range accounts {
		st := creds.StoreFor(l.homeB, a, acct)
		r := &creds.Refresher{Source: src, Home: l.homeB, Store: &st, Reread: true}
		if _, err := r.Check(creds.WithAccount(l.ctx, acct)); err != nil {
			return nil, err
		}
		b, err := sys.ReadAtomic(st.Token)
		if err != nil {
			return nil, err
		}
		if m, _, _ := creds.ReadMetaAt(st); m.Via != "a" || strings.Contains(m.From+m.Env+m.Item, l.tmp) {
			return nil, fmt.Errorf("its meta: %+v", m)
		}
		got[acct] = string(b)
	}
	return got, nil
}

func (l *lender) copies() []string {
	var out []string
	for _, c := range creds.ForwardedCopies(l.homeB) {
		if !slices.Contains(out, c.Harness) {
			out = append(out, c.Harness)
		}
	}
	slices.Sort(out)
	return out
}

func (l *lender) gone(what string, names ...string) {
	l.t.Helper()
	waitUntil(l.t, "the copies on b to go: "+what, 20*time.Second, func() bool {
		return !slices.ContainsFunc(l.copies(), func(c string) bool { return len(names) == 0 || slices.Contains(names, c) })
	})
}

// Every harness: a server with no login uses the computer's that dials it,
// keys as well as sign-ins, once that's allowed; goes on with its copy while
// that computer is away; and has none of them once it's not allowed.
func TestForwardedLoginsOfEveryHarness(t *testing.T) {
	t.Parallel()
	l := newLender(t, false)
	names := slices.Sorted(slices.Values(harness.Names()))
	for _, h := range names {
		if got, err := l.use(h); err == nil {
			t.Errorf("%s: %v without consent", h, got)
		} else if !strings.Contains(err.Error(), "forward_login: true") || !creds.IsMissing(err) {
			t.Errorf("%s without consent: %v", h, err)
		}
	}
	l.mesh(l.homeA, "forward_login: false", "forward_login: true")
	l.reload(l.a)
	waitUntil(t, "b to know", 10*time.Second, l.b.d.forwards)
	all := map[string]map[string]string{}
	for _, h := range names {
		got, err := l.use(h)
		if err != nil || len(got) == 0 {
			t.Errorf("%s: %v %v", h, got, err)
		}
		all[h] = got
	}
	if len(all["opencode"]) != 2 || all["copilot"][""] != "gho_fakeofaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || all["agy"][""] != "AIza-fake-of-a" {
		t.Errorf("forwarded: %v", all)
	}
	if !slices.Equal(l.copies(), names) {
		t.Errorf("copies of %v, want %v", l.copies(), names)
	}
	for _, d := range []*testDaemon{l.a, l.b} {
		if s := d.log.String(); strings.Contains(s, "of-a") || strings.Contains(s, "gho_") || strings.Contains(s, "fake-refresh") {
			t.Errorf("a secret in a log:\n%s", s)
		}
	}
	filepath.WalkDir(l.homeB, func(p string, e os.DirEntry, _ error) error {
		if e != nil && e.Type().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "fake-refresh-token") {
				t.Errorf("the refresh token is on b, in %s", p)
			}
		}
		return nil
	})
	if n := strings.Count(l.a.log.String(), "(never its refresh token)"); n != len(names)+1 { // opencode has two
		t.Errorf("%d logins logged as forwarded:\n%s", n, l.a.log)
	}

	// Away: the copies are what agents there go on with, and start with.
	l.link(false)
	for _, h := range names {
		if got, err := l.use(h); err != nil || fmt.Sprint(got) != fmt.Sprint(all[h]) {
			t.Errorf("%s while a is away: %v %v", h, got, err)
		}
	}
	// A key changed meanwhile, and a sign-in renewed: once it's back.
	l.set("GH_TOKEN", "gho_anotheraaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	tok := l.codex(time.Now().Add(9 * time.Hour))
	l.link(true)
	if got, err := l.use("copilot"); err != nil || got[""] != "gho_anotheraaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("a changed key: %v %v", got, err)
	}
	if got, err := l.use("codex"); err != nil || got[""] != tok {
		t.Errorf("a renewed sign-in: %v %v", got, err)
	}
	// Both restart: b with a away keeps them.
	l.link(false)
	l.stopB()
	time.Sleep(200 * time.Millisecond)
	l.startB()
	if got, err := l.use("copilot"); err != nil || got[""] != "gho_anotheraaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("after b's restart, a away: %v %v", got, err)
	}
	l.link(true)

	// An agent goes: its harness's copy goes, no other.
	l.mesh(l.homeB, fmt.Sprintf("  copilot: { path: %s, harness: copilot }\n", filepath.Join(l.tmp, "repo", "copilot")), "")
	l.reload(l.b)
	l.gone("the last Copilot agent went", "copilot")
	// One that lands late, asked for while the agent was still there, goes
	// too, and soon: not at the next look in five minutes. However late:
	// the look that takes it follows the login, not the agent's going (a
	// slow machine took over two seconds to land one, and kept it).
	time.Sleep(2500 * time.Millisecond)
	if got, err := l.use("copilot"); err != nil || len(got) == 0 && runtime.GOOS != "windows" { // there it may be gone before it's read
		t.Fatalf("a login that lands after its agent went: %v %v", got, err)
	}
	waitUntil(t, "the late copy to go, and no other", 10*time.Second, func() bool {
		return !slices.Contains(l.copies(), "copilot") && len(l.copies()) == len(names)-1
	})
	// Turned off while it's away, it goes at the next link.
	l.link(false)
	l.mesh(l.homeA, "forward_login: true", "forward_login: false")
	l.reload(l.a)
	l.link(true)
	l.gone("turned off")
	// Turned on, and the machine removed from a.
	l.mesh(l.homeA, "forward_login: false", "forward_login: true")
	l.reload(l.a)
	waitUntil(t, "b to know", 10*time.Second, l.b.d.forwards)
	if _, err := l.use("codex"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(l.homeA, "mesh.yaml"))
	l.mesh(l.homeA, string(b), "self: a\nprojects: {}\n")
	l.reload(l.a)
	l.gone("the machine was removed")
}

// A server's own login goes before the computer's.
func TestOwnLoginBeforeForwarded(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	l.write("user-b/.codex/auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-fake-of-b"}`)
	lg, err := l.b.d.srcs["codex"].Login(l.ctx)
	if err != nil || lg.AccessToken != "sk-fake-of-b" || lg.Via != "" {
		t.Errorf("via %q, %v", lg.Via, err)
	}
	var mi control.MachineInfo
	if mi, err = l.a.d.Machine(l.ctx, control.MachineParams{Host: "b"}); err != nil || !mi.AnyLogin || !mi.ForwardLogin || len(mi.Forwardable) == 0 {
		t.Errorf("a's view of b: %+v %v", mi, err)
	}
	if len(mi.Harnesses) != len(harness.Names()) || mi.Harnesses[0].Label == "" || len(mi.Harnesses[0].Isolations) == 0 {
		t.Errorf("b's coding agents: %+v", mi.Harnesses)
	}
}

// The refresh loop there renews one that ends, by itself, and says what's
// wanted while it can't.
func TestForwardedLoginEndsDuringASession(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	l.codex(time.Now().Add(3 * time.Second))
	if _, err := l.use("codex"); err != nil {
		t.Fatal(err)
	}
	l.b.d.ensureRefreshFor("codex", true)
	l.link(false)
	notice := func() string {
		l.b.d.mu.Lock()
		defer l.b.d.mu.Unlock()
		return l.b.d.notices["codex"]
	}
	waitUntil(t, "b to say so", 30*time.Second, func() bool { return strings.Contains(notice(), "forwarded by a") })
	cx, _ := harness.Get("codex")
	if said := strings.Join(creds.Reused(l.homeB, cx, time.Now()), "\n"); !strings.HasPrefix(said, "using a's Codex") {
		t.Errorf("status says %q", said)
	}
	tok := l.codex(time.Now().Add(8 * time.Hour))
	time.Sleep(3 * time.Second) // it has ended
	l.link(true)
	a, _ := harness.Get("codex")
	waitUntil(t, "the new one", 10*time.Second, func() bool {
		b, _ := os.ReadFile(creds.StoreOf(l.homeB, a).Token)
		return string(b) == tok && notice() == ""
	})
}

// The user signs out on their computer: what's said there is that, not how
// each place was looked at, and it goes on once they're signed in again.
func TestForwardedLoginSignedOut(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	l.codex(time.Now().Add(3 * time.Second))
	if _, err := l.use("codex"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(l.tmp, "user-a", "codex", "auth.json")); err != nil {
		t.Fatal(err)
	}
	l.b.d.ensureRefreshFor("codex", true)
	said := func() (string, string) {
		l.b.d.mu.Lock()
		defer l.b.d.mu.Unlock()
		return l.b.d.notices["codex"], l.b.d.lastErr
	}
	defer func() {
		if t.Failed() {
			notice, bad := said()
			t.Logf("b says %q, and its error is %q", notice, bad)
		}
	}()
	waitUntil(t, "b to say so", 30*time.Second, func() bool {
		notice, bad := said()
		return strings.Contains(notice, "forwarded by a") && bad == ""
	})
	time.Sleep(3 * time.Second)
	plans := &creds.HostLoginCheck{Sources: l.b.d.srcs, Home: l.homeB}
	if m, ok := plans.Meta("codex"); !ok || m.Via != "a" {
		t.Errorf("a plan has another login once it has ended: %+v %v", m, ok)
	}
	tok := l.codex(time.Now().Add(8 * time.Hour))
	l.b.d.lookAtForwarded() // else within a minute
	a, _ := harness.Get("codex")
	waitUntil(t, "the new one", 20*time.Second, func() bool {
		b, _ := os.ReadFile(creds.StoreOf(l.homeB, a).Token)
		notice, _ := said()
		return string(b) == tok && notice == ""
	})
}

// An API key kept on the user's computer for an agent on a server.
func TestKeyKeptOnThisComputer(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	l.write("key", "sk-fake-key-of-a\n")
	l.mesh(l.homeB, "harness: codex }", "harness: codex, auth: { codex: { api_key: machine:a } } }")
	l.reload(l.b)
	s, _ := l.b.d.Broker.Spec("codex")
	if s == nil || s.Auth.Mode != spec.AuthAPIKey {
		t.Fatalf("spec %+v, %v", s, l.b.d.Broker.SpecErrors())
	}
	a, _ := harness.Get("codex")
	p := filepath.Join(l.homeB, "secrets", "codex"+a.Auth().KeyFile)
	os.MkdirAll(filepath.Dir(p), 0o700)
	pr := &creds.Projector{Home: l.homeB, Ask: l.b.d.askKey}
	if err := pr.FillKey(l.ctx, s, p); err == nil || !strings.Contains(err.Error(), "a keeps no") {
		t.Errorf("with none named: %v", err)
	}
	if err := config.SetKeptKey(filepath.Join(l.homeA, "mesh.yaml"), l.tmp, "codex", "codex", config.SecretRef{Scheme: "file", Name: filepath.Join(l.tmp, "key")}); err != nil {
		t.Fatal(err)
	}
	if err := pr.FillKey(l.ctx, s, p); err != nil {
		t.Fatal(err)
	}
	has := func(want string) func() bool {
		return func() bool { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) == want }
	}
	if !has("sk-fake-key-of-a")() {
		t.Error("not the key of a")
	}
	l.link(false)
	l.write("key", "sk-fake-newer\n")
	if err := pr.FillKey(l.ctx, s, p); !errors.Is(err, creds.ErrAway) || !has("sk-fake-key-of-a")() {
		t.Errorf("while a is away: %v", err)
	}
	l.link(true)
	waitUntil(t, "the changed key", 10*time.Second, has("sk-fake-newer"))
	l.mesh(l.homeA, "forward_login: true", "forward_login: false")
	l.reload(l.a)
	gone := func() bool { _, err := os.Stat(p); return os.IsNotExist(err) }
	waitUntil(t, "the key to go", 10*time.Second, gone)

	// One asked for while a still lent it, which lands once it doesn't.
	l.mesh(l.homeA, "forward_login: false", "forward_login: true")
	l.reload(l.a)
	late := &creds.Projector{Home: l.homeB, Ask: func(ctx context.Context, machine, agent, harness string) ([]byte, error) {
		var key []byte
		waitUntil(t, "a to lend again", 10*time.Second, func() bool {
			var err error
			key, err = l.b.d.askKey(ctx, machine, agent, harness)
			return err == nil
		})
		l.mesh(l.homeA, "forward_login: true", "forward_login: false")
		l.reload(l.a)
		waitUntil(t, "b to know", 10*time.Second, func() bool { return l.b.d.lendsNoMore("a") })
		time.Sleep(200 * time.Millisecond) // it has deleted what there was
		return key, nil
	}}
	if err := late.FillKey(l.ctx, s, p); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the late key to go", 10*time.Second, gone)
}

// Turned off and on again while agents run: they have it again without a
// start, each account of it.
func TestForwardedAgainWhileAgentsRun(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	for _, h := range []string{"opencode", "copilot"} {
		if _, err := l.use(h); err != nil {
			t.Fatal(err)
		}
	}
	had := len(creds.ForwardedCopies(l.homeB))
	// As the start of an agent in a microVM writes it: the VM keeps the file.
	cp, _ := harness.Get("copilot")
	token := creds.StoreOf(l.homeB, cp).Token
	b, err := os.ReadFile(token)
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.TrimSpace(string(b))
	if err := os.WriteFile(token+".header", []byte("Bearer "+secret), 0o600); err != nil {
		t.Fatal(err)
	}
	header := func() string { b, _ := os.ReadFile(token + ".header"); return string(b) }
	time.Sleep(200 * time.Millisecond)
	l.mesh(l.homeA, "forward_login: true", "forward_login: false")
	l.reload(l.a)
	l.gone("turned off")
	waitUntil(t, "no login in the header", 5*time.Second, func() bool { return header() != "" && !strings.Contains(header(), secret) })
	l.mesh(l.homeA, "forward_login: false", "forward_login: true")
	l.reload(l.a)
	waitUntil(t, "the copies again", 10*time.Second, func() bool { return len(creds.ForwardedCopies(l.homeB)) == had && had == 3 })
	if header() != "Bearer "+secret {
		t.Error("the running VM's header hasn't the login again")
	}
}

// An answer that was on its way as it was turned off isn't kept.
func TestForwardedAsItsTurnedOff(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	a, _ := harness.Get("copilot")
	lg, err := l.b.d.srcs["copilot"].Login(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(lateLogin + 500*time.Millisecond) // past the look that this login brings
	l.mesh(l.homeA, "forward_login: true", "forward_login: false")
	l.reload(l.a)
	waitUntil(t, "b to know", 10*time.Second, func() bool { return !l.b.d.forwards() })
	if _, err := creds.ProjectTo(l.ctx, fixed{lg}, creds.StoreOf(l.homeB, a)); err != nil {
		t.Fatal(err)
	}
	l.gone("turned off meanwhile")
}

// A copy isn't used from the moment its computer
// says that it lends its logins no more, also when that's away right after.
func TestForwardedCopyOnceWithdrawn(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	d := l.b.d
	a, _ := harness.Get("copilot")
	st := creds.StoreOf(l.homeB, a)
	lg, err := d.srcs["copilot"].Login(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := creds.ProjectTo(l.ctx, fixed{lg}, st); err != nil {
		t.Fatal(err)
	}
	away := d.forwarded(a)
	away.Ask = func(context.Context, string, bool) (creds.Login, []creds.Meta, error) {
		return creds.Login{}, nil, creds.ErrAway
	}
	if _, err := away.Login(l.ctx); err != nil {
		t.Fatalf("away, its copy is used: %v", err)
	}
	said := func(on bool) {
		d.fwd.mu.Lock()
		defer d.fwd.mu.Unlock()
		for h := range d.fwd.from {
			d.fwd.from[h] = on
		}
	}
	said(false) // and its copies aren't deleted yet
	if lg, err := away.Login(l.ctx); !creds.IsMissing(err) {
		t.Errorf("withdrawn, its copy is used: %q (%v)", lg.AccessToken, err)
	}
}

type fixed struct{ l creds.Login }

func (f fixed) Login(context.Context) (creds.Login, error) { return f.l, nil }
