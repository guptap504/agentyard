package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
)

// second is another computer that dials b and forwards its logins there. Its
// name sorts before a's. It has a Copilot login and one of OpenCode's two
// logins, and no Codex one.
func (l *lender) second() *testDaemon {
	l.t.Helper()
	home, user := filepath.Join(l.tmp, "0c"), filepath.Join(l.tmp, "user-c")
	l.write("0c/mesh.yaml", "self: 0c\nhosts:\n  b: { url: ssh://me@b, forward_login: true }\nprojects:\n  copilot: { host: b }\n")
	l.write("user-c/.local/share/opencode/auth.json", `{"openai":{"type":"api","key":"sk-fake-openai-of-c"}}`)
	l.mesh(l.homeB, "  a: {}\n", "  a: {}\n  0c: {}\n")
	l.reload(l.b)
	env := map[string]string{"GH_TOKEN": "gho_fakeofcccccccccccccccccccccccccccccccccc", "CODEX_HOME": filepath.Join(user, "codex")}
	c := startTestDaemonWith(l.t, l.ctx, l.tmp, home, LinkOptions{BackoffMax: 200 * time.Millisecond, Dial: func(context.Context, config.Host) (link.Conn, error) {
		c, err := net.Dial("unix", link.SocketPath(l.homeB))
		if err != nil {
			return nil, err
		}
		return unixConn{c}, nil
	}}, func(o *Options) {
		o.UserHome, o.Run = user, noKeychain
		o.UserEnv = func(k string) string { return env[k] }
		o.Getenv = o.UserEnv
	}, fake.NewRex())
	waitUntil(l.t, "the second computer's link", 15*time.Second, func() bool {
		l.b.d.fwd.mu.Lock()
		defer l.b.d.fwd.mu.Unlock()
		return l.b.d.fwd.from["0c"]
	})
	return c
}

// via is whose the copies of a harness's logins on b are.
func (l *lender) via(name string) string {
	var out []string
	for _, c := range creds.ForwardedCopies(l.homeB) {
		if c.Harness == name && !slices.Contains(out, c.Via) {
			out = append(out, c.Via)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// ask is whose login of a harness an agent's start on b gets now.
func (l *lender) ask(name string) string {
	ctx := l.ctx
	if name == "opencode" {
		ctx = creds.WithAccount(ctx, "openai")
	}
	lg, err := l.b.d.srcs[name].Login(ctx)
	if err != nil {
		return err.Error()
	}
	return lg.Via
}

// Two computers forward their logins to one machine: its agents stay with
// the first one's, whatever comes and goes, until somebody switches.
func TestTwoComputersForwardTheirLogins(t *testing.T) {
	l := newLender(t, true)
	for _, h := range []string{"copilot", "codex", "opencode"} {
		if _, err := l.use(h); err != nil {
			t.Fatal(err)
		}
	}
	c := l.second()
	time.Sleep(500 * time.Millisecond) // what its coming sets off
	for _, h := range []string{"copilot", "codex", "opencode"} {
		if v, a := l.via(h), l.ask(h); v != "a" || a != "a" {
			t.Errorf("%s with a second computer: %s, %s", h, v, a)
		}
	}

	// The first is away: its copies serve, and one that's ended isn't got
	// from the other.
	l.link(false)
	if v := l.ask("copilot"); v != "a" {
		t.Errorf("copilot while it's away: %s", v)
	}
	cp, _ := harness.Get("copilot")
	st := creds.StoreOf(l.homeB, cp)
	meta, _ := os.ReadFile(st.Meta)
	token, _ := os.ReadFile(st.Token)
	os.Remove(st.Meta)
	os.Remove(st.Token)
	if v := l.ask("copilot"); !strings.Contains(v, "agents here use a's logins, and it isn't connected") {
		t.Errorf("copilot with no copy while it's away: %s", v)
	}
	os.WriteFile(st.Token, token, 0o600)
	os.WriteFile(st.Meta, meta, 0o600)
	l.link(true)

	of := func(d *testDaemon, h string) string {
		t.Helper()
		mi, err := d.d.Machine(l.ctx, control.MachineParams{Host: "b"})
		if err != nil {
			t.Fatal(err)
		}
		v, ok := mi.LoginsOf[h]
		if !ok {
			return "nobody's"
		}
		return v
	}
	if x, y := of(l.a, "copilot"), of(c, "copilot"); x != "" || y != "a" {
		t.Errorf("a is told it's %q's, the second %q's", x, y)
	}

	// Its user switches: all it has is its own from then on, and what it
	// hasn't stays the first one's.
	if _, err := c.d.Manage(l.ctx, "b", control.ManageUseLogins, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the second's logins", 20*time.Second, func() bool { return l.via("copilot") == "0c" && l.via("opencode") == "0c" })
	if v := l.ask("codex"); v != "a" || l.via("codex") != "a" {
		t.Errorf("codex, which the second hasn't: %s, %s", v, l.via("codex"))
	}
	if v := l.ask("opencode"); v != "0c" {
		t.Errorf("opencode after the switch: %s", v)
	}

	// Over a restart, with the first there before it.
	l.stopB()
	time.Sleep(300 * time.Millisecond)
	l.startB()
	l.link(true)
	if v := l.ask("copilot"); v != "0c" {
		t.Errorf("copilot after a restart: %s", v)
	}

	// The second forwards no more: the first's are left.
	home := filepath.Join(l.tmp, "0c")
	l.mesh(home, "forward_login: true", "forward_login: false")
	l.reload(c)
	waitUntil(t, "the first's again", 20*time.Second, func() bool { return l.ask("copilot") == "a" })
	if _, err := c.d.Manage(l.ctx, "b", control.ManageUseLogins, nil); err == nil || !strings.Contains(err.Error(), "turn that on first") {
		t.Errorf("a switch to one that doesn't forward: %v", err)
	}
	// And one that's removed is forgotten.
	l.mesh(l.homeB, "  0c: {}\n", "")
	l.reload(l.b)
	if n, on := l.b.d.lender("copilot"); n != "a" || !on {
		t.Errorf("the lender is %s, %v", n, on)
	}
}

// A machine from before this was kept stays with the one whose login it has.
func TestLenderFromBefore(t *testing.T) {
	l := newLender(t, true)
	if _, err := l.use("copilot"); err != nil {
		t.Fatal(err)
	}
	l.stopB()
	time.Sleep(300 * time.Millisecond)
	if err := os.Remove(filepath.Join(l.homeB, config.LendersFile)); err != nil {
		t.Fatal(err)
	}
	l.startB()
	l.second()
	if v := l.ask("copilot"); v != "a" {
		t.Errorf("copilot is %s's", v)
	}
}
