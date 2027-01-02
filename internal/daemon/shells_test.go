package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// shellDaemon is a daemon on the given Rex, as Run has it.
func shellDaemon(t *testing.T, mesh string, r *fake.Rex) *Daemon {
	t.Helper()
	d, _ := fakeDaemonRex(t, mesh, r)
	d.rex = r
	return d
}

func askShells(t *testing.T, d *Daemon, action, window string) control.MachineShells {
	t.Helper()
	r, err := d.MachineShells(t.Context(), control.MachineShellsParams{Action: action, Window: window})
	if err != nil {
		t.Fatalf("%s %s: %v", action, window, err)
	}
	return r
}

func shellLabels(r control.MachineShells) string {
	var out []string
	for _, s := range r.Shells {
		out = append(out, s.Label)
	}
	return strings.Join(out, ",")
}

// blockOf is the block of a window the fake made.
func blockOf(t *testing.T, r *fake.Rex, window string) string {
	t.Helper()
	for _, l := range r.Launches() {
		if l.Block.Window == window {
			return l.Block.ID
		}
	}
	t.Fatalf("no window %s", window)
	return ""
}

func shellSessions(r *fake.Rex) (out []string) {
	for _, l := range r.Sessions() {
		if strings.HasPrefix(l, rexhome.ShellsSession) {
			out = append(out, l)
		}
	}
	return out
}

func TestMachineShells(t *testing.T) {
	r := fake.NewRex()
	d := shellDaemon(t, "projects: {}\n", r)
	if got := askShells(t, d, control.ShellsList, ""); len(got.Shells) != 0 || got.SessionID != "" || len(r.Launches()) != 0 {
		t.Fatalf("a look opened something: %+v", got)
	}
	one := askShells(t, d, control.ShellsOpen, "")
	two := askShells(t, d, control.ShellsOpen, "")
	three := askShells(t, d, control.ShellsOpen, "")
	if shellLabels(three) != "shell,shell 2,shell 3" || three.Opened != three.Shells[2].Window || one.SessionID != three.SessionID {
		t.Fatalf("%+v", three)
	}
	for _, l := range r.Launches() {
		if a := strings.Join(l.Argv, " "); strings.Contains(a, "--keep-open") || !strings.Contains(a, "--cwd /home/me") {
			t.Errorf("argv %q", a)
		}
	}
	// What's in front names it, and where it is when that isn't home.
	r.Foreground(blockOf(t, r, one.Opened), "top")
	r.SetDir(blockOf(t, r, one.Opened), "", "/home/me")
	r.SetDir(blockOf(t, r, two.Opened), "", "/var/log")
	if got := askShells(t, d, control.ShellsList, "").Shells; got[0].Program != "top" || got[0].Dir != "" || got[1].Program != "" || got[1].Dir != "/var/log" {
		t.Errorf("%+v", got)
	}
	// A name that's free is used again, and closing twice is no error.
	askShells(t, d, control.ShellsClose, two.Opened)
	askShells(t, d, control.ShellsClose, two.Opened)
	if got := askShells(t, d, control.ShellsOpen, ""); shellLabels(got) != "shell,shell 3,shell 2" {
		t.Errorf("labels %s", shellLabels(got))
	}
	for _, s := range askShells(t, d, control.ShellsList, "").Shells {
		askShells(t, d, control.ShellsClose, s.Window)
	}
	if s := shellSessions(r); len(s) != 0 {
		t.Errorf("the last one's session stays: %q", s)
	}
	if got := askShells(t, d, control.ShellsOpen, ""); shellLabels(got) != "shell" {
		t.Errorf("after the last: %+v", got)
	}
	if _, err := d.MachineShells(t.Context(), control.MachineShellsParams{Action: "read"}); err == nil {
		t.Error("an unknown action went on")
	}
	if _, err := d.MachineShells(t.Context(), control.MachineShellsParams{Action: control.ShellsOpen, Host: "nowhere"}); err == nil || !strings.Contains(err.Error(), "no host named nowhere") {
		t.Errorf("unknown host: %v", err)
	}
}

// The user's window is closed only if it's one of these.
func TestMachineShellsCloseNothingElse(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	r := fake.NewRex()
	d := shellDaemon(t, "projects:\n  backend: { path: "+root+"/backend }\n", r)
	sh, err := d.Shell(t.Context(), control.ShellParams{Agent: "backend", Host: true})
	if err != nil {
		t.Fatal(err)
	}
	askShells(t, d, control.ShellsOpen, "")
	askShells(t, d, control.ShellsClose, sh.WindowID)
	if !r.Has(sh.Block) {
		t.Error("an agent's tab was closed as a machine's shell")
	}
}

func TestManyMachineShellsAtOnce(t *testing.T) {
	r := fake.NewRex()
	d := shellDaemon(t, "projects: {}\n", r)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := d.MachineShells(t.Context(), control.MachineShellsParams{Action: control.ShellsOpen}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got := askShells(t, d, control.ShellsList, "")
	labels := map[string]bool{}
	for _, s := range got.Shells {
		labels[s.Label] = true
	}
	if len(labels) != 20 || len(shellSessions(r)) != 1 {
		t.Fatalf("%d names, sessions %q", len(labels), shellSessions(r))
	}
	for _, s := range got.Shells {
		wg.Go(func() { askShells(t, d, control.ShellsClose, s.Window) })
	}
	wg.Wait()
	if s := shellSessions(r); len(s) != 0 {
		t.Errorf("left: %q", s)
	}
}

func TestMachineShellThatEndsAtOnce(t *testing.T) {
	r := fake.NewRex()
	d := shellDaemon(t, "projects: {}\n", r)
	r.OnLaunch = func(l fake.Launch) { r.CloseByUser(l.Block.ID) }
	for range 2 {
		if _, err := d.MachineShells(t.Context(), control.MachineShellsParams{Action: control.ShellsOpen}); err == nil || !strings.Contains(err.Error(), "ended as soon as it started") {
			t.Fatalf("%v", err)
		}
	}
	if s := shellSessions(r); len(s) != 0 {
		t.Errorf("left: %q", s)
	}
}

// The last one that exits with nobody looking takes the session with it: one
// that's empty would keep a newer Rex from being used.
func TestMachineShellsLeaveNoSession(t *testing.T) {
	r := fake.NewRex()
	d := shellDaemon(t, "projects: {}\n", r)
	one, two := askShells(t, d, control.ShellsOpen, ""), askShells(t, d, control.ShellsOpen, "")
	r.CloseByUser(blockOf(t, r, one.Opened))
	if got := askShells(t, d, control.ShellsList, ""); shellLabels(got) != "shell 2" {
		t.Errorf("%+v", got)
	}
	r.CloseByUser(blockOf(t, r, two.Opened))
	waitFor(t, func() bool { return len(shellSessions(r)) == 0 })
}

// Another daemon finds them again, and only the Rex server's end ends them:
// what it has of them after a restart isn't what ran.
func TestMachineShellsOutliveTheDaemon(t *testing.T) {
	r := fake.NewRex()
	d := shellDaemon(t, "projects: {}\n", r)
	was := askShells(t, d, control.ShellsOpen, "")
	next := shellDaemon(t, "projects: {}\n", r)
	next.findShells(t.Context())
	got := askShells(t, next, control.ShellsList, "")
	if len(got.Shells) != 1 || got.Shells[0].Window != was.Opened || got.SessionID != was.SessionID {
		t.Fatalf("%+v, want %+v", got, was)
	}
	r.RestartServer() // with nobody looking
	waitFor(t, func() bool { return len(shellSessions(r)) == 0 })
}

// No agent sees them: they're in nobody's tabs, and naming their session or
// window gets nowhere.
func TestAgentsDontSeeMachineShells(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "backend"), 0o755)
	r := fake.NewRex()
	d := shellDaemon(t, "projects:\n  backend: { path: "+root+"/backend }\n", r)
	if _, err := d.Open(t.Context(), "backend"); err != nil {
		t.Fatal(err)
	}
	sh := askShells(t, d, control.ShellsOpen, "")
	r.SetOutput(blockOf(t, r, sh.Opened), []string{"the user's secret"})
	for _, agent := range []string{"backend", sh.Session, sh.SessionID} {
		for _, tab := range []string{"", "shell", sh.Opened, blockOf(t, r, sh.Opened)} {
			for _, act := range []string{control.TabRead, control.TabClose} {
				got, err := d.Tabs(t.Context(), control.TabsParams{Action: act, Agent: agent, Tab: tab, By: "backend"})
				b, _ := json.Marshal(got)
				if s := string(b) + fmt.Sprint(err); strings.Contains(s, "secret") || strings.Contains(string(b), sh.Opened) {
					t.Errorf("%s of %q in %q: %s", act, tab, agent, s)
				}
			}
		}
	}
	if st, err := d.TabState(t.Context(), "backend"); err != nil || slices.ContainsFunc(st.Tabs, func(x wire.TabInfo) bool { return x.Window == sh.Opened }) {
		t.Errorf("tab state %+v, %v", st, err)
	}
	if !r.Has(blockOf(t, r, sh.Opened)) {
		t.Error("it was closed")
	}
}

func TestMachineShellsOverTheLink(t *testing.T) {
	f := newFar(t)
	ask := func(d *Daemon, p control.MachineShellsParams) (control.MachineShells, error) {
		return d.MachineShells(f.ctx, p)
	}
	r, err := ask(f.a.d, control.MachineShellsParams{Action: control.ShellsOpen, Host: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Host != "b" || len(r.Shells) != 1 || len(shellSessions(f.rex)) != 1 || len(shellSessions(f.rexA)) != 0 {
		t.Fatalf("%+v; on b %q, on a %q", r, shellSessions(f.rex), shellSessions(f.rexA))
	}
	// b was dialled: it has no say over a, whatever it says of itself.
	if _, err := ask(f.b.d, control.MachineShellsParams{Action: control.ShellsOpen, Host: "a"}); err == nil || !strings.Contains(err.Error(), "only the one that dials") {
		t.Errorf("b on a: %v", err)
	}
	raw, _ := json.Marshal(control.MachineShellsParams{Action: control.ShellsOpen})
	if _, err := f.b.d.links.Load().Control(f.ctx, "a", link.ControlParams{Method: control.MethodMachineShells, Params: raw}); err == nil {
		t.Error("b opened a shell on a")
	}
	// Nor does one that's dialled pass it on to a third.
	raw, _ = json.Marshal(control.MachineShellsParams{Action: control.ShellsOpen, Host: "c"})
	if _, err := (&linkLocal{f.b.d}).Control(f.ctx, "a", link.ControlParams{Method: control.MethodMachineShells, Params: raw}); err == nil {
		t.Error("it was passed on")
	}
	if len(shellSessions(f.rexA)) != 0 {
		t.Error("a has a shell")
	}
	f.cut()
	if _, err := ask(f.a.d, control.MachineShellsParams{Action: control.ShellsList, Host: "b"}); err == nil || !strings.Contains(err.Error(), "the link to b is down") {
		t.Errorf("down: %v", err)
	}
	f.mend()
	if got, err := ask(f.a.d, control.MachineShellsParams{Action: control.ShellsList, Host: "b"}); err != nil || len(got.Shells) != 1 || got.Shells[0].Window != r.Opened {
		t.Errorf("back: %+v, %v", got, err)
	}
	for _, l := range []string{f.a.log.String(), f.b.log.String()} {
		if strings.Contains(l, r.SessionID+" ") {
			t.Error("the log names the session")
		}
	}
}

// What an older machine answers is said in words, and nothing else is.
func TestMachineShellsOfAnOlderMachine(t *testing.T) {
	d, _ := fakeDaemon(t, "projects: {}\n")
	_, err := (&linkLocal{d}).Control(t.Context(), "a", link.ControlParams{Method: "a method of tomorrow"})
	if got := olderShells("b", err).Error(); got != "b's agentyard is older than this one and opens no terminal from here: update it on its page" {
		t.Error(got)
	}
	if err := errors.New("no room"); olderShells("b", err) != err {
		t.Error("another error is hidden")
	}
}

// typeIn attaches to a shell as the app does, types text and waits for want.
func typeIn(t *testing.T, r control.MachineShells, window, text, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	in, w := io.Pipe()
	defer w.Close()
	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		_, err := rexattach.Attach(ctx, rexattach.Options{Addr: r.RexServer, SessionID: r.SessionID, Window: window, NoDetach: true, Version: "test", In: in, Out: &out,
			Size: func() (int, int, error) { return 200, 30, nil }})
		done <- err
	}()
	if text != "" {
		go w.Write([]byte(text))
	}
	for !strings.Contains(out.String(), want) {
		select {
		case err := <-done:
			t.Fatalf("the attach ended: %v; it showed %q", err, out.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	<-done
}

// On a Rex server of its own: real shells, which end by themselves, by being
// closed, and with the server, and go on from one daemon to the next.
func TestMachineShellsReal(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	home := testkit.ShortDir(t)
	t.Setenv("HOME", home)
	addr := testkit.StartRex(t)
	start := func() *Daemon {
		d, _ := fakeDaemon(t, "projects: {}\n")
		d.rex, d.rexAddr, d.o.UserHome = rex.New(rex.WithServer(addr)), addr, home
		return d
	}
	d := start()
	rd := d.rex.(*rex.Driver)
	var last control.MachineShells
	began := time.Now()
	for range 20 {
		last = askShells(t, d, control.ShellsOpen, "")
	}
	t.Logf("20 shells in %s", time.Since(began))
	if len(last.Shells) != 20 || last.Shells[19].Label != "shell 20" {
		t.Fatalf("%+v", last)
	}
	block := func(window string) string {
		ws, err := rd.Layout(t.Context(), last.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range ws {
			if w.ID == window {
				return w.Blocks[0]
			}
		}
		return ""
	}
	typed := func(window, text string) {
		if err := rd.Write(t.Context(), block(window), text); err != nil {
			t.Fatal(err)
		}
	}
	of := func(d *Daemon, window string) (s control.MachineShell) {
		for _, x := range askShells(t, d, control.ShellsList, "").Shells {
			if x.Window == window {
				s = x
			}
		}
		return s
	}
	a, b := last.Shells[0].Window, last.Shells[1].Window
	typeIn(t, last, a, "expr 1234 + 4321\r", "5555") // in any shell
	typeIn(t, last, a, "pwd\r", home)
	typeIn(t, last, a, "", "5555") // and again, with what it showed
	waitFor(t, func() bool { s := of(d, a); return s.Program == "" && s.Dir == "" })
	typed(a, "cd / && sleep 300\r")
	waitFor(t, func() bool { s := of(d, a); return s.Program == "sleep" && s.Dir == "/" })
	began = time.Now()
	askShells(t, d, control.ShellsList, "")
	t.Logf("a look at 20 in %s", time.Since(began))
	// The next daemon has them, with what runs in them.
	next := start()
	next.findShells(t.Context())
	if s := of(next, a); s.Program != "sleep" {
		t.Errorf("the next daemon's: %+v", s)
	}
	typed(b, "exit\r")
	waitFor(t, func() bool { return of(next, b).Window == "" })
	askShells(t, next, control.ShellsClose, a)
	got := askShells(t, next, control.ShellsList, "")
	if len(got.Shells) != 18 {
		t.Errorf("%d left", len(got.Shells))
	}
	for _, s := range got.Shells[1:] {
		askShells(t, next, control.ShellsClose, s.Window)
	}
	typed(got.Shells[0].Window, "exit\r") // the last, with nobody looking
	waitFor(t, func() bool {
		ids, err := rd.Labelled(context.Background(), rexhome.ShellsSession)
		return err == nil && len(ids) == 0
	})
	// A home that isn't there is a shell that ends at once, seen by then or not.
	next.o.UserHome = filepath.Join(home, "gone")
	if _, err := next.MachineShells(t.Context(), control.MachineShellsParams{Action: control.ShellsOpen}); err != nil && !strings.Contains(err.Error(), "ended as soon as it started") {
		t.Error(err)
	}
	waitFor(t, func() bool { return len(askShells(t, next, control.ShellsList, "").Shells) == 0 })
}
