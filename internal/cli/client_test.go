package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/clientapi"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// clientApp is an app connected to `agentyard client --stdio`.
type clientApp struct {
	t  *testing.T
	in io.WriteCloser

	mu      sync.Mutex
	n       int
	answers map[string]*wire.Message
	state   clientapi.State
	screen  strings.Builder
	grid    string
	ended   *clientapi.Ended
	code    chan int
}

func connectApp(t *testing.T, env Env) *clientApp {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	a := &clientApp{t: t, in: inW, answers: map[string]*wire.Message{}, code: make(chan int, 1)}
	env.Stdin, env.Stdout = inR, outW
	go func() { a.code <- Run(context.Background(), []string{"client", "--stdio"}, env); outW.Close() }()
	go func() {
		for r := bufio.NewReader(outR); ; {
			l, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			m := &wire.Message{}
			if err := json.Unmarshal(l, m); err != nil {
				t.Errorf("not the protocol: %q", l)
				continue
			}
			a.mu.Lock()
			switch m.Method {
			case "":
				a.answers[string(m.ID)] = m
			case clientapi.NoteState:
				a.state = clientapi.State{}
				json.Unmarshal(m.Params, &a.state)
			case clientapi.NoteOutput:
				var o clientapi.Output
				json.Unmarshal(m.Params, &o)
				a.screen.Write(o.Data)
			case clientapi.NoteResized:
				var r clientapi.Resized
				json.Unmarshal(m.Params, &r)
				a.grid = fmt.Sprintf("%dx%d", r.Cols, r.Rows)
			case clientapi.NoteEnded:
				a.ended = &clientapi.Ended{}
				json.Unmarshal(m.Params, a.ended)
			}
			a.mu.Unlock()
		}
	}()
	t.Cleanup(a.leave)
	a.must(clientapi.MethodHello, clientapi.HelloParams{Min: 1, Max: 1}, nil)
	return a
}

func (a *clientApp) leave() {
	a.in.Close()
	select {
	case c := <-a.code:
		if c != 0 {
			a.t.Errorf("client ended with %d", c)
		}
		a.code <- c
	case <-time.After(10 * time.Second):
		a.t.Error("client didn't end with its input")
	}
}

func (a *clientApp) until(what string, is func() bool) {
	a.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		a.mu.Lock()
		ok := is()
		a.mu.Unlock()
		if ok {
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.t.Fatalf("never: %s\nstate %+v\nscreen %s %q", what, a.state, a.grid, a.screen.String()[max(0, a.screen.Len()-600):])
}

func (a *clientApp) call(method string, params, result any) error {
	a.t.Helper()
	a.mu.Lock()
	a.n++
	id := fmt.Sprint(a.n)
	a.mu.Unlock()
	p, _ := json.Marshal(params)
	fmt.Fprintf(a.in, `{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`+"\n", id, method, p)
	var m *wire.Message
	a.until("an answer to "+method, func() bool { m = a.answers[id]; return m != nil })
	return m.DecodeResult(result)
}

func (a *clientApp) must(method string, params, result any) {
	a.t.Helper()
	if err := a.call(method, params, result); err != nil {
		a.t.Fatalf("%s: %v", method, err)
	}
}

func (a *clientApp) stateOf(agent string) string {
	for _, x := range a.state.Agents {
		if x.Address == agent {
			return x.State
		}
	}
	return "gone"
}

// Two apps see the same agents, and what one does the other hears of.
func TestClientsShareOneList(t *testing.T) {
	f := newFixture(t)
	d, _ := serveLife(t, f)
	f.env.StartDaemon(t.Context(), "", "unix:///tmp/rx.sock")
	d.set("backend", state.Stopped)
	one, two := connectApp(t, f.env), connectApp(t, f.env)
	for _, a := range []*clientApp{one, two} {
		var s clientapi.State
		a.must(clientapi.MethodWatch, nil, &s)
		a.mu.Lock()
		a.state = s
		a.mu.Unlock()
		if !s.Running || a.stateOf("backend") != "stopped" || a.stateOf("lead") == "gone" {
			t.Fatalf("%+v", s)
		}
	}
	one.must(clientapi.MethodStart, clientapi.AgentParams{Agent: "backend"}, nil)
	two.until("backend idle", func() bool { return two.stateOf("backend") == "idle" })

	dir := filepath.Join(f.home, "code", "phone")
	os.MkdirAll(dir, 0o755)
	var fs clientapi.Folders
	one.must(clientapi.MethodFolders, clientapi.FoldersParams{Path: "~/code"}, &fs)
	if !slices.Contains(fs.Folders, clientapi.Folder{Name: "phone"}) {
		t.Errorf("folders %+v", fs)
	}
	var added clientapi.Added
	one.must(clientapi.MethodAdd, clientapi.AddParams{Path: dir, Description: "from a phone", Isolation: "none"}, &added)
	two.until("the added one", func() bool { return two.stateOf(added.Agent) != "gone" })
	if err := one.call(clientapi.MethodAdd, clientapi.AddParams{Path: dir}, nil); err == nil {
		t.Error("one folder, two agents")
	}
	two.must(clientapi.MethodRemove, clientapi.RemoveParams{Agent: added.Agent}, nil)
	one.until("it's removed", func() bool { return one.stateOf(added.Agent) == "gone" })
	if _, err := os.Stat(dir); err != nil {
		t.Error("the folder went with it")
	}
	// A mistake in mesh.yaml is said, and takes no agent off the list.
	mesh := filepath.Join(f.home, ".agentyard", "mesh.yaml")
	good, _ := os.ReadFile(mesh)
	os.WriteFile(mesh, append(slices.Clone(good), "\nnonsense: [\n"...), 0o600)
	two.until("the mistake", func() bool { return two.state.Problem != "" })
	if two.stateOf("backend") != "idle" {
		t.Errorf("the agents went: %+v", two.state)
	}
	os.WriteFile(mesh, good, 0o600)
	two.until("it's put right", func() bool { return two.state.Problem == "" && two.stateOf("backend") == "idle" })
	for m, p := range map[string]any{clientapi.MethodStart: clientapi.AgentParams{}, clientapi.MethodAdd: clientapi.AddParams{}, clientapi.MethodTabOpen: clientapi.OpenTabParams{},
		clientapi.MethodRemove: clientapi.RemoveParams{Agent: "nobody"}, clientapi.MethodFolders: clientapi.FoldersParams{Path: "/no/such"}} {
		if err := one.call(m, p, nil); err == nil {
			t.Errorf("%s %+v went well", m, p)
		}
	}
}

func TestClientUsage(t *testing.T) {
	f := newFixture(t)
	if code := f.run("client"); code != 2 || !strings.Contains(f.err.String(), "usage: agentyard client --stdio") || f.out.Len() > 0 {
		t.Errorf("client: %d %q %q", code, f.out, f.err)
	}
}

// Two apps on one agent's real terminal: both see it, the last in focus has
// its size, and it outlives them.
//
//	AGENTYARD_IT=1 go test -run TestITClientTerminal ./internal/cli
func TestITClientTerminal(t *testing.T) {
	addr, rex := itRexServer(t)
	var b struct {
		Session string `json:"session_id"`
	}
	json.Unmarshal([]byte(rex("new", "backend", "--window", "agent", "--shell", "none", "--keep-open", "--json", "--", "/bin/sh", "-c", "PS1='agent> '; export PS1; exec /bin/sh -i")), &b)
	rex("window", "new", "-s", "backend", "shell", "--shell", "none", "--", "/bin/sh", "-c", "PS1='shell> '; export PS1; exec /bin/sh -i")
	f := newFixture(t)
	d, _ := serveLife(t, f)
	f.env.StartDaemon(t.Context(), "", "unix:///tmp/rx.sock")
	d.set("backend", state.Idle)
	d.sessions, d.rex = map[string]string{"backend": b.Session}, addr
	f.env.RexServer = addr

	laptop, phone := connectApp(t, f.env), connectApp(t, f.env)
	var tabs clientapi.Tabs
	phone.must(clientapi.MethodTabs, clientapi.AgentParams{Agent: "backend"}, &tabs)
	if len(tabs.Tabs) != 2 || !tabs.Tabs[0].Agent || tabs.Tabs[1].Label != "shell" {
		t.Fatalf("%+v", tabs)
	}
	shell := tabs.Tabs[1].ID
	var on, small clientapi.Attached
	laptop.must(clientapi.MethodAttach, clientapi.AttachParams{Agent: "backend", Cols: 120, Rows: 40}, &on)
	typ := func(a *clientApp, term, s string) {
		t.Helper()
		a.must(clientapi.MethodInput, clientapi.InputParams{Terminal: term, Data: []byte(s)}, nil)
	}
	sees := func(a *clientApp, s string) {
		t.Helper()
		a.until("on screen: "+s, func() bool { return strings.Contains(a.screen.String(), s) })
	}
	size := func(a *clientApp, term, want string) {
		t.Helper()
		typ(a, term, "echo size=$(stty size | tr ' ' x)=\r")
		sees(a, "size="+want+"=")
	}
	sees(laptop, "agent> ")
	size(laptop, on.Terminal, "40x120")

	// The phone sees what's there already, and takes the size.
	phone.must(clientapi.MethodAttach, clientapi.AttachParams{Agent: "backend", Cols: 50, Rows: 20, Window: 32 << 10}, &small)
	sees(phone, "size=40x120=")
	typ(phone, small.Terminal, "echo from-$((6*7))-phone\r")
	sees(laptop, "from-42-phone")
	size(phone, small.Terminal, "20x50")
	laptop.until("the phone's size", func() bool { return laptop.grid == "50x20" })

	// More than its window, unacknowledged: it holds up neither the laptop
	// nor the phone's own next call.
	typ(laptop, on.Terminal, "i=0; while [ $i -lt 5000 ]; do echo line-$i-of-many; i=$((i+1)); done; echo flood-$((1+1))-over\r")
	sees(laptop, "flood-2-over")
	phone.must(clientapi.MethodState, nil, nil)

	// The phone goes; the laptop looks again and has its own size.
	phone.must(clientapi.MethodDetach, clientapi.DetachParams{Terminal: small.Terminal}, nil)
	phone.until("its end", func() bool { return phone.ended != nil && !phone.ended.Closed })
	phone.leave()
	laptop.must(clientapi.MethodFocus, clientapi.FocusParams{Terminal: on.Terminal, Focused: true}, nil)
	laptop.until("its own size", func() bool { return laptop.grid == "120x40" })
	laptop.mu.Lock()
	laptop.screen.Reset()
	laptop.mu.Unlock()
	size(laptop, on.Terminal, "40x120")

	// One that only watches changes nothing.
	tv := connectApp(t, f.env)
	var seen clientapi.Attached
	tv.must(clientapi.MethodAttach, clientapi.AttachParams{Agent: "backend", Cols: 30, Rows: 10, ReadOnly: true}, &seen)
	sees(tv, "size=40x120=")
	tv.until("the size it's laid out for", func() bool { return tv.grid == "120x40" })
	typ(tv, seen.Terminal, "echo not-$((1+1))-typed\r")
	size(laptop, on.Terminal, "40x120")
	laptop.mu.Lock()
	if strings.Contains(laptop.screen.String(), "not-2-typed") {
		t.Error("read only, and it typed")
	}
	laptop.mu.Unlock()

	// A tab that's closed ends for whoever looks at it; the agent's own can't be.
	tv.must(clientapi.MethodDetach, clientapi.DetachParams{Terminal: seen.Terminal}, nil)
	tv.until("its end", func() bool { return tv.ended != nil })
	tv.mu.Lock()
	tv.ended = nil
	tv.mu.Unlock()
	tv.must(clientapi.MethodAttach, clientapi.AttachParams{Agent: "backend", Tab: shell, Cols: 80, Rows: 24}, &seen)
	sees(tv, "shell> ")
	if err := laptop.call(clientapi.MethodTabClose, clientapi.TabParams{Agent: "backend", Tab: tabs.Tabs[0].ID}, nil); err == nil {
		t.Error("the agent's own tab was closed")
	}
	laptop.must(clientapi.MethodTabClose, clientapi.TabParams{Agent: "backend", Tab: shell}, nil)
	tv.until("the tab closed", func() bool { return tv.ended != nil && tv.ended.Closed })
	if err := tv.call(clientapi.MethodAttach, clientapi.AttachParams{Agent: "backend", Tab: shell, Cols: 80, Rows: 24}, nil); err == nil {
		t.Error("a closed tab was attached to")
	}
	if err := tv.call(clientapi.MethodAttach, clientapi.AttachParams{Agent: "frontend", Cols: 80, Rows: 24}, nil); err == nil {
		t.Error("a stopped agent's was")
	}
}

// itRexServer is a Rex server of the test's own, and rex on it.
func itRexServer(t *testing.T) (addr string, rex func(...string) string) {
	t.Helper()
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	dir, err := os.MkdirTemp("", "smit-nav-")
	if err != nil {
		t.Fatal(err)
	}
	addr = "unix://" + filepath.Join(dir, "rx.sock")
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test server\n"), 0o600)
	srv := exec.Command("rex", "server", "run", "--listen", addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Kill(); srv.Wait(); os.RemoveAll(dir) })
	return addr, func(args ...string) string {
		t.Helper()
		var out []byte
		var err error
		for range 50 {
			out, err = exec.Command("rex", append([]string{"-S", addr, "--autostart=false"}, args...)...).CombinedOutput()
			if err == nil {
				return string(out)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("rex %v: %v\n%s", args, err, out)
		return ""
	}
}
