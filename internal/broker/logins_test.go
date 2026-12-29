package broker

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/fake"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// loginHost is a host's logins, and the harness driver they are given
// through.
type loginHost struct {
	mu     sync.Mutex
	logins map[string]creds.Meta // by provider
	err    error
	absent map[string]bool // what can't be had now
	gives  [][]string      // each time a running agent was given its logins: "account env"
	block  chan struct{}
}

func (l *loginHost) set(logins map[string]creds.Meta) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.logins = logins
}

func (l *loginHost) list(string) ([]creds.Meta, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Collect(maps.Values(l.logins)), nil
}

func (l *loginHost) given() [][]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.gives)
}

func (l *loginHost) ensure(p *spec.Plan) {
	for i, c := range p.Credentials {
		p.Credentials[i].Absent = l.absent[c.Account]
	}
}

func (l *loginHost) Render(_ context.Context, _ *spec.Spec, p *spec.Plan, _ bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensure(p)
	return nil
}

func (l *loginHost) Relogin(ctx context.Context, _ *spec.Spec, p *spec.Plan) error {
	if l.block != nil {
		select {
		case <-l.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	got := []string{}
	for _, c := range p.Credentials {
		got = append(got, c.Account+" "+c.Env)
	}
	slices.Sort(got)
	l.gives = append(l.gives, got)
	if l.err != nil {
		return l.err
	}
	l.ensure(p)
	return nil
}

func key(id string) creds.Meta { return creds.Meta{AuthMethod: id, TokenType: "key"} }

func keys(ids ...string) map[string]creds.Meta {
	m := map[string]creds.Meta{}
	for _, id := range ids {
		m[id] = key(id)
	}
	return m
}

// upLogins starts the agent "backend", of a harness that holds several
// logins, in isolation iso.
func upLogins(t *testing.T, iso string, l *loginHost, log *eventLog) *harness {
	t.Helper()
	ctr, tpl := fake.NewVM(), fake.NewTemplates()
	h := newHarness(t, withStore(), withEvents(log), withMesh("projects:\n  backend: { path: $ROOT/backend, harness: opencode, isolation: "+iso+" }\n"), withContainers(ctr, tpl, &fake.Harness{}),
		func(_ *harness, c *Config) {
			c.HostExe, c.HostUser, c.HostLogins = "/opt/sm/agentyard", "ada", l.list
			c.Harness, c.HostHarness, c.ContainerHarness = l, l, l
		})
	tpl.Build(context.Background(), spec.TemplatePlan{Hash: h.b.specOf("backend").TemplateHash()})
	startLogins(t, h)
	return h
}

func startLogins(t *testing.T, h *harness) {
	t.Helper()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	ad, _ := hn.Get("opencode")
	ev, input, evs := ad.Events().Translate("start", json.RawMessage("{}"))
	if _, err := h.b.Hook("backend", wire.HookParams{Event: ev, Input: input, Events: evs}, h.clk.Now()); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
}

func (h *harness) isStale() (bool, string) {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	a := h.b.agents["backend"]
	stale, _ := a.stale()
	return stale, strings.Join(a.changes(), "; ")
}

// settle has the broker look at the logins as its daemon does, until what
// it began is done.
func (h *harness) settle() {
	h.t.Helper()
	h.b.Refresh()
	waitFor(h.t, func() bool {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return !h.b.agents["backend"].relogging
	})
}

// An agent that runs is given the host's logins as they change, where what
// it runs in was made for them; else it's changed since it started, and says
// what changed. It's never restarted for it.
func TestLoginsFollowTheHost(t *testing.T) {
	const routerEnv = "AGENTYARD_OPENCODE_TOKEN_OPENROUTER"
	for _, iso := range []string{spec.IsolationNone, spec.IsolationContainer, spec.IsolationVM} {
		t.Run(iso, func(t *testing.T) {
			var log eventLog
			l := &loginHost{logins: keys("opencode", "openrouter")}
			h := upLogins(t, iso, l, &log)
			sandboxed := iso != spec.IsolationNone
			starts := len(h.rex.Launches())
			h.settle()
			h.settle()
			if g := l.given(); len(g) != 0 {
				t.Fatalf("given again with nothing changed: %v", g)
			}
			if s, ch := h.isStale(); s {
				t.Fatalf("changed at once: %s", ch)
			}

			// Another kind, or another account, in place of one: only its
			// fields change.
			l.set(map[string]creds.Meta{"openrouter": key("openrouter"), "opencode": {AuthMethod: "opencode", TokenType: "oauth", Fields: map[string]any{"method": "device", "id": "2"}}})
			h.settle()
			if g := l.given(); len(g) != 1 || len(g[0]) != 2 || !strings.HasPrefix(g[0][0], "opencode ") || !strings.HasPrefix(g[0][1], "openrouter ") {
				t.Fatalf("another kind: %v", g)
			}
			if s, ch := h.isStale(); s {
				t.Errorf("another kind of the same provider: %s", ch)
			}

			// One gone: it's taken from it.
			l.set(keys("openrouter"))
			h.settle()
			g := l.given()
			if len(g) != 2 || len(g[1]) != 1 || !strings.HasPrefix(g[1][0], "openrouter ") {
				t.Fatalf("one gone: %v", g)
			}
			if iso == spec.IsolationVM && !strings.HasSuffix(g[1][0], " "+routerEnv) {
				t.Errorf("its VM has the placeholder in %s: %v", routerEnv, g[1])
			}
			if s, ch := h.isStale(); s != sandboxed || s && ch != "login gone: OpenCode Zen (and Go) API key" {
				t.Errorf("one gone: %v %q", s, ch)
			}

			// It's back, with a third: a sandbox wasn't made for that one.
			l.set(keys("opencode", "openrouter", "groq"))
			h.settle()
			g = l.given()
			if want := map[bool]int{true: 2, false: 3}[sandboxed]; len(g) != 3 || len(g[2]) != want {
				t.Fatalf("one more: %v", g)
			}
			if s, ch := h.isStale(); s != sandboxed || s && ch != "login added: Groq API key" {
				t.Errorf("one more: %v %q", s, ch)
			}
			said := ""
			for _, e := range log.all() {
				said += e.Msg + "\n"
			}
			if !strings.Contains(said, "it has them now, with no restart") || sandboxed != strings.Contains(said, "agentyard restart backend starts it with them") {
				t.Errorf("Activity (%s):\n%s", iso, said)
			}
			if n := len(h.rex.Launches()); n != starts {
				t.Errorf("it was restarted: %d launches, had %d", n, starts)
			}

			// All gone: its next start is signed out, which is said as such.
			l.set(nil)
			h.settle()
			if g = l.given(); len(g) != 4 || len(g[3]) != 0 {
				t.Errorf("all gone: %v", g)
			}
			if s, ch := h.isStale(); !s || !strings.HasPrefix(ch, "login gone: OpenCode Zen (and Go) API key, OpenRouter API key") {
				t.Errorf("all gone: %v %q", s, ch)
			}
			l.set(keys("opencode", "openrouter", "groq"))
			h.settle()

			// The user restarts it: it has all three, and nothing is left to say.
			if err := h.b.Stop("backend"); err != nil {
				t.Fatal(err)
			}
			h.advance(time.Second)
			startLogins(t, h)
			h.settle()
			if s, ch := h.isStale(); s {
				t.Errorf("after its restart: %s", ch)
			}
			if g := l.given(); len(g) != 5 {
				t.Errorf("given again after its restart: %v", g[4:])
			}
		})
	}
}

// Unisolated, an agent that started with no login at all doesn't go through
// the swap proxy: it needs its restart for the first one.
func TestFirstLoginNeedsARestart(t *testing.T) {
	var log eventLog
	l := &loginHost{logins: keys()}
	h := upLogins(t, spec.IsolationNone, l, &log)
	if s, ch := h.isStale(); s {
		t.Fatalf("changed at once: %s", ch)
	}
	l.set(keys("openrouter"))
	h.settle()
	if s, ch := h.isStale(); !s || !strings.Contains(ch, "login added: OpenRouter API key") {
		t.Errorf("%v %q", s, ch)
	}
	for _, g := range l.given() {
		if len(g) > 0 {
			t.Errorf("given %v", g)
		}
	}
}

// A login that can't be had is left out and tried again now and then; what
// goes wrong as an agent is given its logins is said, and tried again a
// minute later, not all the time.
func TestLoginsTriedAgain(t *testing.T) {
	var log eventLog
	l := &loginHost{logins: keys("opencode", "openrouter"), absent: map[string]bool{"openrouter": true}}
	h := upLogins(t, spec.IsolationNone, l, &log)
	for range 5 {
		h.settle()
	}
	if g := l.given(); len(g) != 1 {
		t.Fatalf("one that can't be had: %v", g)
	}
	l.mu.Lock()
	l.absent = nil
	l.mu.Unlock()
	h.advance(2 * reloginRetry)
	for range 5 {
		h.settle()
	}
	if g := l.given(); len(g) != 2 {
		t.Fatalf("once it can: %v", g)
	}

	l.mu.Lock()
	l.err = errors.New("the disk is full")
	l.mu.Unlock()
	l.set(keys("openrouter"))
	for range 5 {
		h.settle()
	}
	if g := l.given(); len(g) != 3 {
		t.Fatalf("one that fails: %v", g)
	}
	if n := len(eventsWith(log.all(), "the disk is full")); n != 1 {
		t.Errorf("said %d times", n)
	}
	l.mu.Lock()
	l.err = nil
	l.mu.Unlock()
	h.advance(2 * reloginRetry)
	for range 5 {
		h.settle()
	}
	if g := l.given(); len(g) != 4 {
		t.Errorf("after the retry: %v", g)
	}
}

func eventsWith(evs []progress.Event, text string) (out []progress.Event) {
	for _, e := range evs {
		if strings.Contains(e.Msg, text) {
			out = append(out, e)
		}
	}
	return out
}

// A daemon's restart: an agent goes on, and is given its logins as they are
// by then. One from an agentyard that gave an agent one login, once, is left
// alone until its own restart.
func TestLoginsOverADaemonRestart(t *testing.T) {
	for _, before := range []bool{false, true} {
		var log eventLog
		l := &loginHost{logins: keys("opencode", "openrouter")}
		h := upLogins(t, spec.IsolationVM, l, &log)
		if before {
			h.b.mu.Lock()
			h.b.agents["backend"].made = nil
			h.b.mu.Unlock()
		}
		l.set(keys("openrouter", "groq"))
		h.restartBroker()
		h.settle()
		h.settle()
		g := l.given()
		if before {
			if len(g) != 0 {
				t.Errorf("an agent from before was given %v", g)
			}
			continue
		}
		if len(g) != 1 || len(g[0]) != 1 || g[0][0] != "openrouter AGENTYARD_OPENCODE_TOKEN_OPENROUTER" {
			t.Errorf("after a daemon's restart: %v", g)
		}
		if s, ch := h.isStale(); !s || !strings.Contains(ch, "login added: Groq API key") {
			t.Errorf("after a daemon's restart: %v %q", s, ch)
		}
	}
}

// Its start, while it's being given its logins, wins: what was given to the
// one before isn't taken for what it has. And a daemon that ends doesn't
// wait for it.
func TestRestartWhileGivenLogins(t *testing.T) {
	var log eventLog
	l := &loginHost{logins: keys("opencode", "openrouter"), block: make(chan struct{})}
	h := upLogins(t, spec.IsolationNone, l, &log)
	l.set(keys("openrouter"))
	h.b.Refresh()
	h.b.Refresh() // one at a time
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	l.set(keys("opencode"))
	startLogins(t, h)
	close(l.block)
	h.settle()
	h.settle()
	h.b.mu.Lock()
	has := slices.Clone(h.b.agents["backend"].has)
	h.b.mu.Unlock()
	if !slices.Equal(has, []string{"OpenCode Zen (and Go) API key"}) {
		t.Errorf("has %v", has)
	}

	l.block = make(chan struct{})
	l.set(keys("groq"))
	h.b.Refresh()
	h.b.Close()
	waitFor(t, func() bool {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return !h.b.agents["backend"].relogging
	})
	if n := len(eventsWith(log.all(), "couldn't give it")); n != 0 {
		t.Errorf("a daemon that ended said it failed")
	}
}

// Only the login its model needs is one the user is told of when it ends.
func TestNeeds(t *testing.T) {
	var log eventLog
	l := &loginHost{logins: keys("opencode", "openrouter")}
	h := upLogins(t, spec.IsolationNone, l, &log)
	if !h.b.Needs("opencode", "opencode") || h.b.Needs("opencode", "openrouter") || h.b.Needs("claude", "opencode") {
		t.Error("needs")
	}
}
