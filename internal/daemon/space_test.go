package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/testkit"
)

// Three daemons on one account: its owner's, and those of two people who
// work on it from computers that are both called mac, each with an agent of
// the same name in the same project folder. Nobody sees another's agents or
// logins, and one's end leaves the others at work.
func TestThreeDaemonsOnOneAccount(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	tmp := testkit.ShortDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	account := filepath.Join(tmp, "b")
	put := func(path, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(account, "code", "web")
	gitInit(t, repo)
	// The owner's own logins, in the account.
	put(filepath.Join(account, ".codex", "auth.json"), `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-fake-of-the-owner"}`)

	start := func(home, user string, lo LinkOptions) (*testDaemon, context.CancelFunc) {
		dctx, stop := context.WithCancel(ctx)
		return startTestDaemonWith(t, dctx, tmp, home, lo, func(o *Options) {
			o.UserHome, o.Run = user, noKeychain
			o.UserEnv = func(string) string { return "" }
			o.Getenv = testGetenv(home)
		}, fake.NewRex()), stop
	}
	ownerHome := filepath.Join(account, ".agentyard")
	put(filepath.Join(ownerHome, "mesh.yaml"), "self: box\nprojects:\n  theirs: { path: "+repo+", harness: codex }\n  own: { path: "+repo+" }\n")
	put(filepath.Join(ownerHome, "test-token"), "fake-claude-token-of-the-owner")
	owner, _ := start(ownerHome, account, LinkOptions{})

	type person struct {
		id, space string
		far, near *testDaemon
		stopFar   context.CancelFunc
	}
	people := make([]*person, 2)
	for i := range people {
		p := &person{}
		people[i] = p
		home := filepath.Join(tmp, fmt.Sprintf("mac%d", i))
		user := filepath.Join(tmp, fmt.Sprintf("user%d", i))
		put(filepath.Join(user, ".codex", "auth.json"), fmt.Sprintf(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-fake-of-user-%d"}`, i))
		var err error
		if p.id, err = config.ID(home); err != nil {
			t.Fatal(err)
		}
		p.space = filepath.Join(account, config.SpaceName(p.id))
		if _, err := config.JoinSpace(p.space, p.id, "Mac", time.Now()); err != nil {
			t.Fatal(err)
		}
		put(filepath.Join(p.space, "mesh.yaml"), fmt.Sprintf("self: box\nhosts:\n  mac: { id: %q }\nprojects:\n  w: { path: %s, harness: codex }\n  own: { path: %s }\n", p.id, repo, repo))
		p.far, p.stopFar = start(p.space, account, LinkOptions{})
		put(filepath.Join(home, "mesh.yaml"), fmt.Sprintf("self: mac\nhosts:\n  box: { url: ssh://me@box, home: ~/%s, forward_login: true }\nprojects:\n  w: { host: box }\n", config.SpaceName(p.id)))
		dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
			if h.Home != "~/"+config.SpaceName(p.id) {
				return nil, fmt.Errorf("dialled %q", h.Home)
			}
			c, err := net.Dial("unix", link.SocketPath(p.space))
			if err != nil {
				return nil, err
			}
			return unixConn{c}, nil
		}
		p.near, _ = start(home, user, LinkOptions{Dial: dial, BackoffMax: 200 * time.Millisecond})
	}
	up := func(d *Daemon) bool {
		return slices.ContainsFunc(d.Links(), func(l control.LinkInfo) bool { return l.Up })
	}
	for i, p := range people {
		waitUntil(t, fmt.Sprintf("person %d's link", i), 15*time.Second, func() bool { return up(p.near.d) && up(p.far.d) && p.far.d.forwards() })
	}

	names := func(d *Daemon) []string {
		live, err := d.Live(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(live))
	}
	if n := names(owner.d); !slices.Equal(n, []string{"own", "theirs"}) {
		t.Errorf("the owner's agents: %q", n)
	}
	for i, p := range people {
		if n := names(p.far.d); slices.Contains(n, "theirs") || !slices.Contains(n, "w") {
			t.Errorf("person %d's agents: %q", i, n)
		}
	}

	// Each one's login is theirs, never the account's.
	login := func(p *person) string {
		t.Helper()
		lg, err := p.far.d.srcs["codex"].Login(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return lg.AccessToken
	}
	for i, p := range people {
		if got := login(p); got != fmt.Sprintf("sk-fake-of-user-%d", i) {
			t.Errorf("person %d's agents use %q", i, got)
		}
		mi, err := p.near.d.Machine(ctx, control.MachineParams{Host: "box"})
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(mi); strings.Contains(string(b), "the-owner") {
			t.Errorf("person %d is told of the owner's login: %s", i, b)
		}
	}
	// The computer lends none any more: then there's none, and the owner's
	// isn't taken.
	mesh := filepath.Join(tmp, "mac1", "mesh.yaml")
	m, err := config.LoadMesh(mesh, tmp)
	if err != nil {
		t.Fatal(err)
	}
	box := *m.Host("box")
	box.ForwardLogin = false
	if err := config.SetHost(mesh, tmp, box); err != nil { // as the app does: the daemon lists the agents of box there meanwhile
		t.Fatal(err)
	}
	people[1].near.d.ReloadConfig()
	waitUntil(t, "the login to be withdrawn", 10*time.Second, func() bool {
		if people[1].far.d.forwards() {
			return false
		}
		lg, err := people[1].far.d.srcs["codex"].Login(ctx) // deleted just after
		if err == nil && lg.AccessToken != "sk-fake-of-user-1" {
			t.Errorf("with none lent, agents use %q", lg.AccessToken)
			return true
		}
		return creds.IsMissing(err)
	})

	// Two of them work in that folder at once.
	for _, d := range []struct {
		d     *testDaemon
		agent string
	}{{owner, "own"}, {people[0].far, "own"}} {
		if err := d.d.d.Broker.Up(d.agent); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, d.agent+" at work", 15*time.Second, func() bool {
			live, _ := d.d.d.Live(ctx)
			return live[d.agent].State == "idle"
		})
	}

	// The second one's daemon ends: the others don't notice.
	people[1].stopFar()
	waitUntil(t, "the end of the second's link", 15*time.Second, func() bool { return !up(people[1].near.d) })
	if !up(people[0].near.d) || login(people[0]) != "sk-fake-of-user-0" {
		t.Error("the first one's link went with it")
	}
	if live, _ := owner.d.Live(ctx); live["own"].State != "idle" {
		t.Errorf("the owner's agent is %q", live["own"].State)
	}
	// When it was last used is in its folder. A daemon that ends says so
	// last of all, after its links are down.
	waitUntil(t, "the second's daemon to say that it's left", 15*time.Second, func() bool {
		_, linked := config.LastUsed(people[1].space, time.Now())
		return !linked
	})
	seen := config.SeeSpaces(account, "", time.Now())
	if len(seen) != 2 {
		t.Fatalf("%+v", seen)
	}
	for _, s := range seen {
		if s.Linked != (s.ID == people[0].id) || time.Since(s.Used) > time.Minute {
			t.Errorf("%+v", s)
		}
	}
}
