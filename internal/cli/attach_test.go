package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/attachui"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/state"
)

func TestAttachNeedsATerminal(t *testing.T) {
	f := newFixture(t)
	if code := f.run("attach", "backend"); code == 0 || !strings.Contains(f.err.String(), "needs a terminal") {
		t.Fatalf("exit %d, stderr %q", code, f.err.String())
	}
}

func TestAttachUsage(t *testing.T) {
	f := newFixture(t)
	if code := f.run("attach"); code != 2 || !strings.Contains(f.err.String(), "usage: agentyard attach") {
		t.Fatalf("no project: exit %d, stderr %q", code, f.err.String())
	}
	if code := f.run("attach", "--detach-key", "alt-x", "backend"); code != 2 || !strings.Contains(f.err.String(), "ctrl-<key>") {
		t.Fatalf("bad key: exit %d, stderr %q", code, f.err.String())
	}
}

func TestBareName(t *testing.T) {
	for in, want := range map[string]string{"trainer@devbox": "trainer", "backend": "backend", "@x": "@x"} {
		if got := bareName(in); got != want {
			t.Errorf("bareName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAttachFlagClashes(t *testing.T) {
	f := newFixture(t)
	if code := f.run("attach", "--prefix-key", `ctrl-\`, "backend"); code != 2 || !strings.Contains(f.err.String(), "both ctrl-\\") {
		t.Errorf("same keys: exit %d, stderr %q", code, f.err.String())
	}
	if code := f.run("attach", "--shell", "--window", "nvim", "backend"); code != 2 || !strings.Contains(f.err.String(), "not both") {
		t.Errorf("--shell --window: exit %d, stderr %q", code, f.err.String())
	}
	if code := f.run("attach", "--prefix-key", "none", "backend"); code == 2 {
		t.Errorf("--prefix-key none: exit 2, stderr %q", f.err.String())
	}
}

// The prefix keys switch windows and agents, open a shell, go back and
// pick, all in one attach run, and end where the user left.
func TestAttachNavigates(t *testing.T) {
	f := newFixture(t)
	d, _ := serveLife(t, f)
	ctx := context.Background()
	f.env.StartDaemon(ctx, "", "unix:///tmp/rx.sock")
	d.set("backend", state.Idle)
	d.set("frontend", state.Blocked)
	shells := 0
	f.env.Look = func(_ context.Context, o rexattach.LookOptions) (rexattach.Peek, error) {
		wins := map[string][]rexattach.Window{
			"backend":  {{ID: "w1", Label: "agent"}, {ID: "w2", Label: "shell"}},
			"frontend": {{ID: "f1", Label: "agent"}},
		}[o.Session]
		if o.Session == "backend" && shells > 0 {
			wins = append(wins, rexattach.Window{ID: "window:7", Label: "shell"})
		}
		return rexattach.Peek{Windows: wins}, nil
	}
	actions := []string{attachui.ActNextWindow, attachui.ActNextAgent, attachui.ActLast, attachui.ActShell, "window-1", attachui.ActAttention, attachui.ActPrevAgent, attachui.ActPick, attachui.ActPick}
	var got []string
	f.env.Attach = func(_ context.Context, o rexattach.Options) (rexattach.Result, error) {
		got = append(got, fmt.Sprintf("%s/%s clear=%v", o.Session, o.Window, o.Clear))
		if o.Prefix.Name != "ctrl-]" || o.Bind["n"] != attachui.ActNextWindow || !strings.Contains(o.Title, "ctrl-] then n/p window") {
			t.Errorf("options %+v", o)
		}
		if strings.Contains(o.Title, "shell") && o.Window == "window:7" {
			shells++
		}
		if len(actions) == 0 {
			return rexattach.Result{Detached: true, Reason: "detached"}, nil
		}
		a := actions[0]
		actions = actions[1:]
		return rexattach.Result{Action: a, Reason: a}, nil
	}
	picks := 0
	f.env.Pick = func(_ context.Context, req attachui.PickRequest) (attachui.PickResult, error) {
		picks++
		if len(req.Agents) < 2 || req.Here.Agent == "" {
			t.Errorf("pick request %+v", req)
		}
		if picks == 1 {
			return attachui.PickResult{Agent: "frontend", Window: "f1"}, nil
		}
		return attachui.PickResult{Cancel: true}, nil
	}
	lc, src, err := f.env.daemon(ctx)
	if err != nil {
		t.Fatal(err)
	}
	detach, _ := rexattach.ParseDetachKey(`ctrl-\`)
	prefix, _ := rexattach.ParseDetachKey("ctrl-]")
	n := &attachNav{env: f.env, lc: lc, src: src, in: strings.NewReader(""), out: &strings.Builder{},
		detach: detach, prefix: prefix, raw: func() (func(), error) { return func() {}, nil }}
	// the fake daemon's shell is window:7 in backend's session
	at, err := n.run(ctx, attachui.Spot{Agent: "backend"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"backend/w1 clear=false",      // the agent's own window
		"backend/w2 clear=true",       // n: next window
		"frontend/f1 clear=true",      // j: next running agent
		"backend/w2 clear=true",       // tab: back
		"backend/window:7 clear=true", // c: a new shell
		"backend/w1 clear=true",       // 1: window 1
		"frontend/f1 clear=true",      // a: frontend is blocked
		"backend/w1 clear=true",       // k: previous agent
		"frontend/f1 clear=true",      // g: picked frontend
		"frontend/f1 clear=true",      // g, esc: stays
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("attaches:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if at != (attachui.Spot{Agent: "frontend", Window: "f1"}) {
		t.Errorf("left at %+v", at)
	}
	d.mu.Lock()
	calls := strings.Join(d.calls, ",")
	d.mu.Unlock()
	if !strings.Contains(calls, "shell backend host=false") || strings.Count(calls, "open backend") != 1 {
		t.Errorf("daemon calls %s (one open per agent, one shell)", calls)
	}
}

// One window, nobody else running: the keys say so in the title instead.
func TestAttachNavigateNowhere(t *testing.T) {
	f := newFixture(t)
	d, _ := serveLife(t, f)
	ctx := context.Background()
	f.env.StartDaemon(ctx, "", "unix:///tmp/rx.sock")
	d.set("backend", state.Idle)
	for _, a := range []string{"frontend", "infra", "lead"} {
		d.set(a, state.Stopped) // (unknown counts as running: a live agent the daemon adopted)
	}
	f.env.Look = func(context.Context, rexattach.LookOptions) (rexattach.Peek, error) {
		return rexattach.Peek{Windows: []rexattach.Window{{ID: "w1", Label: "agent"}}}, nil
	}
	actions := []string{attachui.ActNextWindow, attachui.ActNextAgent, attachui.ActAttention, attachui.ActLast, attachui.ActDetach}
	var titles []string
	f.env.Attach = func(_ context.Context, o rexattach.Options) (rexattach.Result, error) {
		titles = append(titles, o.Title)
		a := actions[0]
		actions = actions[1:]
		return rexattach.Result{Action: a}, nil
	}
	lc, src, _ := f.env.daemon(ctx)
	detach, _ := rexattach.ParseDetachKey(`ctrl-\`)
	prefix, _ := rexattach.ParseDetachKey("ctrl-]")
	n := &attachNav{env: f.env, lc: lc, src: src, detach: detach, prefix: prefix, raw: func() (func(), error) { return func() {}, nil }}
	if _, err := n.run(ctx, attachui.Spot{Agent: "backend"}, false); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"agentyard: backend · agent", "has one window", "no other agent is running", "no other agent needs you", "nowhere to go back to"} {
		if i >= len(titles) || !strings.Contains(titles[i], want) {
			t.Errorf("title %d = %q, want %q", i, titles[min(i, len(titles)-1)], want)
		}
	}
	if !strings.Contains(f.err.String(), "backend: detached") {
		t.Errorf("stderr %q", f.err.String())
	}
}

func TestResolveWindow(t *testing.T) {
	wins := []rexattach.Window{{ID: "w1", Label: "agent"}, {ID: "w2", Label: "shell"}}
	for _, tc := range [][3]string{{"", "", "w1"}, {"shell", "", "w2"}, {"w2", "", "w2"}, {"", "shell", "w2"}, {"nvim", "", "nvim"}} {
		var labels []string
		if tc[1] != "" {
			labels = []string{tc[1]}
		}
		if got := resolveWindow(wins, tc[0], labels); got != tc[2] {
			t.Errorf("resolveWindow(%q, %v) = %q, want %q", tc[0], labels, got, tc[2])
		}
	}
}

// Another window with the agent's label, a tab the user named or one left
// behind, isn't the agent's.
func TestOwnWindow(t *testing.T) {
	wins := []rexattach.Window{{ID: "w1", Label: "agent"}, {ID: "w2", Label: "agent"}}
	for _, tc := range [][2]string{{"w2", "w2"}, {"gone", "w1"}, {"", "w1"}} {
		if got := ownWindow(wins, control.OpenResult{Windows: []string{"agent"}, AgentWindow: tc[0]}); got != tc[1] {
			t.Errorf("own window with %q from the daemon: %q, want %q", tc[0], got, tc[1])
		}
	}
}
