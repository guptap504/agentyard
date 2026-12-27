package rex

// Integration tests against a real Rex server. They run only with
// AGENTYARD_IT=1, and each starts its own throwaway server (rex server run
// with its own socket, state dir and empty config): the user's default
// server is never touched.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/rexattach"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
)

type itServer struct {
	t     *testing.T
	dir   string
	addr  string
	cmd   *exec.Cmd
	log   *os.File
	drv   *Driver
	label string // session label prefix
}

func needIT(t *testing.T) {
	t.Helper()
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
}

// startServer starts a throwaway Rex server in a short temp dir (a Unix
// socket path must stay under 104 bytes on macOS).
func startServer(t *testing.T) *itServer {
	t.Helper()
	needIT(t)
	dir, err := os.MkdirTemp("", "smtest-b-")
	if err != nil {
		t.Fatal(err)
	}
	s := &itServer{t: t, dir: dir, addr: "unix://" + filepath.Join(dir, "rx.sock"), label: "smtest-b-" + strings.ToLower(t.Name())}
	if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- agentyard test server: no config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.start()
	s.drv = New(WithServer(s.addr))
	t.Cleanup(func() {
		s.stop()
		os.RemoveAll(dir)
	})
	return s
}

func (s *itServer) start() {
	s.t.Helper()
	log, err := os.OpenFile(filepath.Join(s.dir, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	s.log = log
	s.cmd = exec.Command("rex", "server", "run", "--listen", s.addr, "--state-dir", filepath.Join(s.dir, "state"), "--config", filepath.Join(s.dir, "init.lua"))
	s.cmd.Stdout, s.cmd.Stderr = log, log
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if out, err := exec.Command("rex", "-S", s.addr, "--autostart=false", "api", "call", "server.status").Output(); err == nil && bytes.Contains(out, []byte("instance_id")) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatal("throwaway rex server didn't come up")
}

// stop ends our own server process (SIGTERM saves its sessions).
func (s *itServer) stop() {
	if s.cmd == nil || s.cmd.Process == nil {
		return
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-done
	}
	s.cmd = nil
	s.log.Close()
}

// rex runs the CLI against the throwaway server, as a person would.
func (s *itServer) rex(args ...string) string {
	s.t.Helper()
	out, err := exec.Command("rex", append([]string{"-S", s.addr, "--autostart=false"}, args...)...).CombinedOutput()
	if err != nil {
		s.t.Fatalf("rex %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// events collects driver events.
type events struct {
	mu  sync.Mutex
	evs []driver.Event
}

func (e *events) add(ev driver.Event) {
	e.mu.Lock()
	e.evs = append(e.evs, ev)
	e.mu.Unlock()
}

func (e *events) all() []driver.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]driver.Event(nil), e.evs...)
}

// wait returns the first event matching ok, or fails after d.
func (e *events) wait(t *testing.T, d time.Duration, what string, ok func(driver.Event) bool) driver.Event {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		for _, ev := range e.all() {
			if ok(ev) {
				return ev
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %s within %s; got %s", what, d, fmtEvents(e.all()))
	return driver.Event{}
}

func (e *events) none(t *testing.T, what string, bad func(driver.Event) bool) {
	t.Helper()
	for _, ev := range e.all() {
		if bad(ev) {
			t.Fatalf("unexpected %s: %+v; all: %s", what, ev, fmtEvents(e.all()))
		}
	}
}

func fmtEvents(evs []driver.Event) string {
	var b strings.Builder
	for _, ev := range evs {
		fmt.Fprintf(&b, "\n  %s block=%s window=%s exit=%d byUser=%v status=%+v label=%s", ev.Kind, short(ev.Block), short(ev.Window), ev.ExitCode, ev.ByUser, ev.Status, ev.Label)
	}
	return b.String()
}

func short(id string) string {
	if len(id) > 8 {
		return id[len(id)-6:]
	}
	return id
}

func blockIs(kind driver.EventKind, block string) func(driver.Event) bool {
	return func(ev driver.Event) bool { return ev.Kind == kind && ev.Block == block }
}

func windowIs(kind driver.EventKind, window string) func(driver.Event) bool {
	return func(ev driver.Event) bool { return ev.Kind == kind && ev.Window == window }
}

// newSession starts a session the way spec.Plan does.
func (s *itServer) newSession(ctx context.Context, label, window string, cmd ...string) driver.Block {
	s.t.Helper()
	b, err := s.drv.NewSession(ctx, append([]string{"rex", "new", label, "--window", window, "--json", "--"}, cmd...))
	if err != nil {
		s.t.Fatal(err)
	}
	return b
}

func (s *itServer) newWindow(ctx context.Context, session, window string, flags []string, cmd ...string) driver.Block {
	s.t.Helper()
	argv := append([]string{"rex", "window", "new", "-s", session, window}, flags...)
	argv = append(append(argv, "--json", "--"), cmd...)
	b, err := s.drv.NewWindow(ctx, argv)
	if err != nil {
		s.t.Fatal(err)
	}
	return b
}

// windowOf finds a block's window ID.
func (s *itServer) windowOf(ctx context.Context, b driver.Block) string {
	s.t.Helper()
	var bl struct {
		Blocks []struct {
			ID     string `json:"block_id"`
			Window string `json:"window_id"`
		} `json:"blocks"`
	}
	if err := s.drv.call(ctx, "session.list_blocks", map[string]any{"session_id": b.SessionID}, &bl); err != nil {
		s.t.Fatal(err)
	}
	for _, x := range bl.Blocks {
		if x.ID == b.ID {
			return x.Window
		}
	}
	s.t.Fatalf("block %s has no window", b.ID)
	return ""
}

func waitScreen(t *testing.T, d *Driver, block, want string, within time.Duration) driver.Capture {
	t.Helper()
	deadline := time.Now().Add(within)
	var c driver.Capture
	var err error
	for time.Now().Before(deadline) {
		c, err = d.Capture(context.Background(), block)
		if err == nil && strings.Contains(c.VT, want) {
			return c
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("screen of %s never showed %q (err %v):\n%s", block, want, err, c.VT)
	return c
}

// standin is a raw-mode program that turns on bracketed paste and copies
// every byte it gets to file, so a write can be checked byte for byte.
func standin(file string) []string {
	return []string{"/bin/sh", "-c", `stty raw -echo; printf '\033[?2004hREADY\r\n'; exec cat > "$1"`, "standin", file}
}

func TestITSpawnWriteCapture(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	d := s.drv

	if _, ok, err := d.FindSession(ctx, s.label); err != nil || ok {
		t.Fatalf("FindSession before: ok=%v err=%v", ok, err)
	}
	first := filepath.Join(s.dir, "first.bin")
	b1 := s.newSession(ctx, s.label, "agent", standin(first)...)
	id, ok, err := d.FindSession(ctx, s.label)
	if err != nil || !ok || id != b1.SessionID {
		t.Fatalf("FindSession = %q %v %v, want %s", id, ok, err, b1.SessionID)
	}
	if !strings.HasPrefix(b1.SessionID, "session:") || !strings.HasPrefix(b1.ID, "block:") {
		t.Fatalf("NewSession = %+v", b1)
	}

	// A second agent window by label: the driver finds its session.
	second := filepath.Join(s.dir, "second.bin")
	b2 := s.newWindow(ctx, s.label, "agent2", []string{"--focus=false"}, standin(second)...)
	if b2.SessionID != b1.SessionID || b2.ID == b1.ID {
		t.Fatalf("NewWindow = %+v, session %s", b2, b1.SessionID)
	}

	c := waitScreen(t, d, b1.ID, "READY", 5*time.Second)
	if c.Exited || c.Rows != 24 || c.CursorRow != 2 || c.CursorCol != 1 {
		t.Fatalf("capture: exited=%v rows=%d cursor=%d;%d", c.Exited, c.Rows, c.CursorRow, c.CursorCol)
	}
	waitScreen(t, d, b2.ID, "READY", 5*time.Second)

	// One write each: a bracketed paste and its Enter, byte-exact through
	// Rex and the pty. Multi-line, UTF-8, and 100 KB.
	big := strings.Repeat("0123456789abcdef héllo ✓ 日本語\n", 3000)
	cases := map[string]string{
		first:  "\x1b[200~[a2a · from frontend · task t-1] line A\nline B\ttab\n/slash ✓ 日本語\x1b[201~\r",
		second: "\x1b[200~" + big + "\x1b[201~\r",
	}
	for file, data := range cases {
		block := b1.ID
		if file == second {
			block = b2.ID
		}
		if err := d.Write(ctx, block, data); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			got, _ := os.ReadFile(file)
			if len(got) >= len(data) || time.Now().After(deadline) {
				if string(got) != data {
					t.Fatalf("%s: got %d bytes, want %d; byte-exact=%v", filepath.Base(file), len(got), len(data), string(got) == data)
				}
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// View: no app client (the CLI is kind "cli"), and the focused block of
	// the active window. --focus=false left the first window active.
	v, err := d.View(ctx, b1.SessionID)
	if err != nil || v.AppAttached || v.FocusedBlock != b1.ID {
		t.Fatalf("View = %+v, %v; want focused %s", v, err, b1.ID)
	}
	s.rex("focus", "-s", b1.SessionID, b2.ID)
	if v, _ = d.View(ctx, b1.SessionID); v.FocusedBlock != b2.ID {
		t.Fatalf("View after focus = %+v, want %s", v, b2.ID)
	}

	// Labels aren't unique: two sessions with one label are an error.
	s.rex("new", s.label, "--window", "x", "--", "/bin/sh", "-c", "sleep 600")
	if _, _, err := d.FindSession(ctx, s.label); err == nil {
		t.Fatal("FindSession with two sessions of one label: no error")
	}

	// A fresh driver (a broker restart) finds a block's session by looking.
	d2 := New(WithServer(s.addr))
	if c, err := d2.Capture(ctx, b1.ID); err != nil || c.Exited || !strings.Contains(c.VT, "READY") {
		t.Fatalf("fresh driver capture: %v %+v", err, c.Exited)
	}
	if _, err := d2.Capture(ctx, "block:01a2849c-0000-0000-0000-000000000000"); err == nil {
		t.Fatal("capture of a missing block: no error")
	}
}

// Large scrollback: format's reply is capped, so Capture reads the tail.
func TestITCaptureLargeScrollback(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	b := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", `i=0; while [ $i -lt 40000 ]; do echo "line $i héllo 日本語 ✓ padding padding"; i=$((i+1)); done; printf 'END-MARK'; sleep 600`)
	c := waitScreen(t, s.drv, b.ID, "END-MARK", 20*time.Second)
	if len(c.VT) > 2*captureTail || c.CursorRow != 24 || c.CursorCol != 9 {
		t.Fatalf("tail: %d bytes, cursor %d;%d", len(c.VT), c.CursorRow, c.CursorCol)
	}
	lines := strings.Split(c.VT, "\n")
	if !strings.Contains(lines[len(lines)-2], "line 39999 ") {
		t.Fatalf("last full line = %q", lines[len(lines)-2])
	}
}

// The close-vs-crash question (PLAN §8 Broker rules): which events say a
// person closed the agent's window, and which that its program exited.
func TestITCloseVersusExit(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	d := s.drv
	shell := s.newSession(ctx, s.label, "shell", "/bin/sh", "-c", "sleep 600")

	var sess, srv events
	stop, err := d.Watch(ctx, shell.SessionID, sess.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	stopSrv, err := d.WatchServer(ctx, srv.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stopSrv()

	// 1. A person closes the window while the program runs: block_closed,
	//    no child_exited.
	//    The window's coming and going are window_created and
	//    window_closed (the app's tab bar follows them).
	closed := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "sleep 600")
	waitScreen(t, d, closed.ID, "", time.Second)
	closedWin := s.windowOf(ctx, closed)
	sess.wait(t, 5*time.Second, "window_created", windowIs(driver.EventWindowCreated, closedWin))
	s.rex("window", "close", "-s", shell.SessionID, closedWin)
	ev := sess.wait(t, 5*time.Second, "block_closed (person)", blockIs(driver.EventBlockClosed, closed.ID))
	if !ev.ByUser {
		t.Fatalf("closed by a person: ByUser=false")
	}
	sess.wait(t, 5*time.Second, "window_closed (person)", windowIs(driver.EventWindowClosed, closedWin))

	// 2. The program exits (a crash, or the VM stopping): child_exited with
	//    the code, then block_closed, not by a person.
	crash := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "sleep 1; exit 3")
	ex := sess.wait(t, 5*time.Second, "child_exited", blockIs(driver.EventChildExited, crash.ID))
	if ex.ExitCode != 3 {
		t.Fatalf("exit code %d", ex.ExitCode)
	}
	if ev := sess.wait(t, 5*time.Second, "block_closed (exit)", blockIs(driver.EventBlockClosed, crash.ID)); ev.ByUser {
		t.Fatal("program exit reported as closed by a person")
	}

	// 3. --keep-open: child_exited, the pane stays (Capture says exited, a
	//    write still "succeeds"), and closing it later is not a person's
	//    stop of a running agent.
	kept := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false", "--keep-open"}, "/bin/sh", "-c", "sleep 1; exit 5")
	sess.wait(t, 5*time.Second, "child_exited (kept)", blockIs(driver.EventChildExited, kept.ID))
	time.Sleep(300 * time.Millisecond)
	sess.none(t, "block_closed of a kept pane", blockIs(driver.EventBlockClosed, kept.ID))
	if c, err := d.Capture(ctx, kept.ID); err != nil || !c.Exited {
		t.Fatalf("kept pane capture: exited=%v err=%v", c.Exited, err)
	}
	if err := d.Write(ctx, kept.ID, "x"); err != nil {
		t.Fatalf("write to a dead kept pane: %v (Rex accepts it)", err)
	}
	s.rex("window", "close", "-s", shell.SessionID, s.windowOf(ctx, kept))
	if ev := sess.wait(t, 5*time.Second, "block_closed (kept)", blockIs(driver.EventBlockClosed, kept.ID)); ev.ByUser {
		t.Fatal("closing an exited kept pane reported as stopping a running agent")
	}

	// 4. A quick failure is kept like --keep-open, with no flag.
	quick := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "exit 4")
	sess.wait(t, 5*time.Second, "child_exited (quick)", blockIs(driver.EventChildExited, quick.ID))
	time.Sleep(500 * time.Millisecond)
	sess.none(t, "block_closed of a quick failure", blockIs(driver.EventBlockClosed, quick.ID))

	// 5. An attached client's undoable close, then undo: window_closed only;
	//    the block and its program survive with the same IDs.
	held := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "echo HELD; sleep 600")
	waitScreen(t, d, held.ID, "HELD", 5*time.Second)
	script := filepath.Join(s.dir, "undo.lua")
	os.WriteFile(script, []byte(`
local sid, wid = rex.args.sid, rex.args.wid
rex.call("session.attach", {session_id=sid})
-- Rex 1.0.1 takes undoable, newer ones for how long.
rex.call("session.close_window", {session_id=sid, window_id=wid, undoable=true, undoable_for_secs=60})
return rex.call("client.undo_close", {})
`), 0o600)
	wid := s.windowOf(ctx, held)
	out := s.rex("do", "-s", shell.SessionID, script, "sid="+shell.SessionID, "wid="+wid, "--json")
	var undo struct {
		Block  string `json:"block_id"`
		Window string `json:"window_id"`
	}
	json.Unmarshal([]byte(out), &undo)
	if undo.Block != held.ID || undo.Window != wid {
		t.Fatalf("undo_close = %s, want block %s window %s", out, held.ID, wid)
	}
	time.Sleep(300 * time.Millisecond)
	sess.none(t, "block_closed after undo", blockIs(driver.EventBlockClosed, held.ID))
	// The tab went at the close and came back at the undo.
	gone, back := -1, -1
	for i, ev := range sess.all() {
		switch {
		case ev.Kind == driver.EventWindowClosed && ev.Window == wid:
			gone = i
		case ev.Kind == driver.EventWindowCreated && ev.Window == wid:
			back = i
		}
	}
	if gone < 0 || back < gone {
		t.Fatalf("undoable close then undo: window_closed at %d, window_created at %d; all: %s", gone, back, fmtEvents(sess.all()))
	}
	if c, err := d.Capture(ctx, held.ID); err != nil || c.Exited {
		t.Fatalf("held block after undo: exited=%v err=%v", c.Exited, err)
	}

	// 6. The session is killed: its blocks close with no child_exited (a
	//    person's stop), the server stream says session_removed, and the
	//    session stream ends by itself.
	s.rex("kill", shell.SessionID)
	if ev := sess.wait(t, 5*time.Second, "block_closed (kill)", blockIs(driver.EventBlockClosed, held.ID)); !ev.ByUser {
		t.Fatal("rex kill reported as a program exit")
	}
	rm := srv.wait(t, 5*time.Second, "session_removed", func(ev driver.Event) bool { return ev.Kind == driver.EventSessionRemoved })
	if rm.SessionID != shell.SessionID || rm.Label != s.label {
		t.Fatalf("session_removed = %+v", rm)
	}
	sess.none(t, "child_exited for a closed block", func(ev driver.Event) bool {
		return ev.Kind == driver.EventChildExited && (ev.Block == closed.ID || ev.Block == held.ID)
	})
	t.Logf("session events:%s", fmtEvents(sess.all()))
}

func TestITProgramStatus(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	d := s.drv
	b := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", "read x; "+
		`printf '\033]7501;state=working:app=claude-code:msg=%s\033\\' "$(printf 'on it' | base64)"; `+
		`printf '\033]7501;state=blocked:kind=question:id=agentyard:app=agentyard:msg=%s\033\\' "$(printf 'frontend → t-1 waiting' | base64)"; `+
		`printf '\033]7501;state=clear:id=agentyard\033\\'; sleep 600`)
	var sess events
	stop, err := d.Watch(ctx, b.SessionID, sess.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitScreen(t, d, b.ID, "", time.Second)
	if err := d.Write(ctx, b.ID, "go\r"); err != nil {
		t.Fatal(err)
	}
	root := sess.wait(t, 5*time.Second, "root record", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "" && ev.Status.State == "working"
	})
	if root.Status.App != "claude-code" || root.Status.Msg != "on it" || root.Block != b.ID {
		t.Fatalf("root = %+v", root)
	}
	child := sess.wait(t, 5*time.Second, "child record", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "agentyard" && ev.Status.State == "blocked"
	})
	if child.Status.Kind != "question" || child.Status.Msg != "frontend → t-1 waiting" {
		t.Fatalf("child = %+v", child)
	}
	sess.wait(t, 5*time.Second, "clear", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "agentyard" && ev.Status.State == "clear"
	})
	// What a broker adopting the block reads: the records as they stand
	// (the cleared child is gone).
	recs, err := d.ProgramStatus(ctx, b.SessionID, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != "" || recs[0].App != "claude-code" || recs[0].State != "working" || recs[0].Msg != "on it" {
		t.Fatalf("ProgramStatus = %+v", recs)
	}
}

// A server restart: what survives, what the driver reports, and a
// resubscription to a session recreated with the same label.
func TestITServerRestart(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	d := s.drv
	shell := s.newSession(ctx, s.label, "shell", "/bin/sh", "-c", "sleep 600")
	agent := s.newWindow(ctx, shell.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "echo BEFORE-RESTART; sleep 600")
	waitScreen(t, d, agent.ID, "BEFORE-RESTART", 5*time.Second)
	wid := s.windowOf(ctx, agent)

	var sess, srv events
	stop, err := d.Watch(ctx, shell.SessionID, sess.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	stopSrv, err := d.WatchServer(ctx, srv.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stopSrv()

	s.stop()
	s.start()
	srv.wait(t, 10*time.Second, "server_restarted", func(ev driver.Event) bool { return ev.Kind == driver.EventServerRestarted })
	sess.none(t, "child_exited or block_closed on restart", func(ev driver.Event) bool {
		return ev.Kind == driver.EventChildExited || ev.Kind == driver.EventBlockClosed
	})

	// Session, window and block IDs survive...
	id, ok, err := d.FindSession(ctx, s.label)
	if err != nil || !ok || id != shell.SessionID {
		t.Fatalf("after restart FindSession = %q %v %v", id, ok, err)
	}
	if got := s.windowOf(ctx, agent); got != wid {
		t.Fatalf("window id %s → %s", wid, got)
	}
	// ...but the block is a plain login shell now, without its scrollback,
	// and the driver says the launched program is gone.
	c, err := d.Capture(ctx, agent.ID)
	if err != nil || !c.Exited || strings.Contains(c.VT, "BEFORE-RESTART") {
		t.Fatalf("after restart: exited=%v err=%v scrollback kept=%v", c.Exited, err, strings.Contains(c.VT, "BEFORE-RESTART"))
	}
	// A fresh driver can't know that from Rex alone: last_exit is null.
	if c, err := New(WithServer(s.addr)).Capture(ctx, agent.ID); err != nil || c.Exited {
		t.Logf("fresh driver after restart: exited=%v err=%v", c.Exited, err)
	}

	// The session stream came back by itself: a status record written in
	// the restored shell arrives.
	time.Sleep(500 * time.Millisecond)
	if err := d.Write(ctx, agent.ID, `printf '\033]7501;state=idle:id=after:app=t\033\\'`+"\r"); err != nil {
		t.Fatal(err)
	}
	sess.wait(t, 10*time.Second, "status after restart", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "after"
	})

	// Recreate the session with the same label: a new ID, announced by the
	// server stream; the old subscription ends, a new one by ID works.
	s.rex("kill", shell.SessionID)
	srv.wait(t, 5*time.Second, "session_removed", func(ev driver.Event) bool {
		return ev.Kind == driver.EventSessionRemoved && ev.SessionID == shell.SessionID
	})
	again := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", "read x; printf '\\033]7501;state=working:id=again:app=t\\033\\\\'; sleep 600")
	cr := srv.wait(t, 5*time.Second, "session_created", func(ev driver.Event) bool {
		return ev.Kind == driver.EventSessionCreated && ev.Label == s.label
	})
	if cr.SessionID != again.SessionID || cr.SessionID == shell.SessionID {
		t.Fatalf("session_created = %+v, new %s old %s", cr, again.SessionID, shell.SessionID)
	}
	var sess2 events
	stop2, err := d.Watch(ctx, again.SessionID, sess2.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
	waitScreen(t, d, again.ID, "", time.Second)
	d.Write(ctx, again.ID, "go\r")
	sess2.wait(t, 5*time.Second, "status in the recreated session", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "again"
	})
	sess.none(t, "old subscription hearing the new session", func(ev driver.Event) bool { return ev.Status.ID == "again" })

	// Watch on a session that's gone fails at once.
	if _, err := d.Watch(ctx, shell.SessionID, func(driver.Event) {}); err == nil {
		t.Fatal("Watch on a destroyed session: no error")
	}
	t.Logf("server events:%s", fmtEvents(srv.all()))
}

// A daemon restarted after a Rex restart: a fresh driver adopts the block
// from the old instance (Instance changed), sees it as exited, closes the
// stale shell, and the close is a person's (ByUser). Closing it again is
// not an error.
func TestITAdoptAndCloseStaleBlock(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	keep := s.newSession(ctx, s.label, "shell", "/bin/sh", "-c", "sleep 600")
	agent := s.newWindow(ctx, keep.SessionID, "agent", []string{"--focus=false"}, "/bin/sh", "-c", "sleep 600")
	if agent.Instance == "" {
		t.Fatal("NewWindow: no instance")
	}
	inst, err := s.drv.Instance(ctx)
	if err != nil || inst != agent.Instance {
		t.Fatalf("Instance = %q %v, block launched under %q", inst, err, agent.Instance)
	}
	s.stop()
	s.start()

	d := New(WithServer(s.addr))
	now, err := d.Instance(ctx)
	if err != nil || now == agent.Instance {
		t.Fatalf("after restart Instance = %q %v (was %q)", now, err, agent.Instance)
	}
	d.Adopt(agent)
	if c, err := d.Capture(ctx, agent.ID); err != nil || !c.Exited {
		t.Fatalf("adopted stale block: exited=%v err=%v", c.Exited, err)
	}
	var evs events
	stop, err := d.Watch(ctx, keep.SessionID, evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	time.Sleep(300 * time.Millisecond)
	if err := d.CloseBlock(ctx, agent.SessionID, agent.ID); err != nil {
		t.Fatal(err)
	}
	if ev := evs.wait(t, 5*time.Second, "block_closed", blockIs(driver.EventBlockClosed, agent.ID)); !ev.ByUser {
		t.Error("CloseBlock: block_closed ByUser=false")
	}
	if _, err := d.Capture(ctx, agent.ID); !errors.Is(err, driver.ErrNoBlock) {
		t.Errorf("capture after close: %v", err)
	}
	if err := d.CloseBlock(ctx, agent.SessionID, agent.ID); err != nil {
		t.Errorf("closing a closed block: %v", err)
	}
	if _, ok, _ := d.FindSession(ctx, s.label); !ok {
		t.Error("closing the agent block took the session with it")
	}
}

// A terminal attached with `agentyard attach` owns its block: View says a
// person is at that pane, though no Rex.app client is attached (P12).
func TestITViewAttachedTerminal(t *testing.T) {
	s := startServer(t)
	ctx := t.Context()
	b := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", "echo READY; sleep 600")
	v, err := s.drv.View(ctx, b.SessionID)
	if err != nil || v.Watched(b.ID) {
		t.Fatalf("before attach: View = %+v, %v", v, err)
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, err := rexattach.Attach(actx, rexattach.Options{Addr: s.addr, SessionID: b.SessionID, Block: b.ID, In: pr, Out: io.Discard,
			Size: func() (int, int, error) { return 80, 24, nil }})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err = s.drv.View(ctx, b.SessionID)
		if err == nil && v.Watched(b.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("attached, but View = %+v, %v", v, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if v.AppAttached {
		t.Error("an attached terminal isn't Rex.app")
	}
	pw.Write([]byte{0x1c}) // detach
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if v, _ = s.drv.View(ctx, b.SessionID); v.Watched(b.ID) {
		t.Fatalf("after detach: View = %+v", v)
	}
}

// A GUI keeps a terminal attached while it's off screen, and lets go of
// the block then (Options.Own): the pane isn't watched, and output still
// comes.
func TestITAttachLetsGo(t *testing.T) {
	s := startServer(t)
	ctx := t.Context()
	b := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", "echo READY; while read l; do echo got-$l; done")
	pr, pw := io.Pipe()
	defer pw.Close()
	own := make(chan bool, 1)
	out := &syncBuf{}
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := rexattach.Attach(actx, rexattach.Options{Addr: s.addr, SessionID: b.SessionID, Block: b.ID, In: pr, Out: out, NoDetach: true, Own: own,
			Size: func() (int, int, error) { return 80, 24, nil }})
		done <- err
	}()
	watched := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			v, err := s.drv.View(ctx, b.SessionID)
			if err == nil && v.Watched(b.ID) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("want watched=%v, View = %+v, %v", want, v, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	watched(true)
	own <- false
	watched(false)
	pw.Write([]byte("hidden\r"))
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), "got-hidden") {
		if time.Now().After(deadline) {
			t.Fatalf("no output while let go: %q", out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	own <- true
	watched(true)
	cancel()
	<-done
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Closing a shell's tab from the app: that window goes and its program
// ends; the agent's window stays.
func TestITCloseWindow(t *testing.T) {
	s := startServer(t)
	ctx := t.Context()
	b := s.newSession(ctx, s.label, "agent", "/bin/sh", "-c", "sleep 600")
	sh := s.newWindow(ctx, s.label, "shell", nil, "/bin/sh", "-c", "sleep 600")
	p, err := rexattach.Look(ctx, rexattach.LookOptions{Addr: s.addr, SessionID: b.SessionID})
	if err != nil || len(p.Windows) != 2 {
		t.Fatalf("before: %+v, %v", p, err)
	}
	var shellWin string
	for _, w := range p.Windows {
		if w.Label == "shell" {
			shellWin = w.ID
		}
	}
	for range 2 { // asked twice, as by a double click, is as good as once
		if err := rexattach.CloseWindow(ctx, rexattach.LookOptions{Addr: s.addr, SessionID: b.SessionID, Window: shellWin}); err != nil {
			t.Fatal(err)
		}
	}
	p, err = rexattach.Look(ctx, rexattach.LookOptions{Addr: s.addr, SessionID: b.SessionID})
	if err != nil || len(p.Windows) != 1 || p.Windows[0].Label != "agent" {
		t.Fatalf("after: %+v, %v", p, err)
	}
	if _, err := s.drv.Capture(ctx, sh.ID); err == nil {
		t.Error("the shell's block is still there")
	}
}

// A tab's state as a real Rex reports it: OSC 9;4 progress, the bell, the
// program in front, and the ports it listens on, as events and as the
// process and ports methods read them.
func TestITTabState(t *testing.T) {
	s := startServer(t)
	ctx := context.Background()
	d := s.drv
	b := s.newSession(ctx, s.label, "dev", "/bin/sh")
	var evs events
	stop, err := d.Watch(ctx, b.SessionID, evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitScreen(t, d, b.ID, "$", 10*time.Second)
	send := func(text string) {
		t.Helper()
		if err := d.Write(ctx, b.ID, text); err != nil {
			t.Fatal(err)
		}
	}
	send(`printf '\033]9;4;1;40\033\\'` + "\r")
	ev := evs.wait(t, 10*time.Second, "progress", blockIs(driver.EventProgress, b.ID))
	if ev.Progress != (driver.Progress{State: "set", Percent: 40}) {
		t.Fatalf("progress = %+v", ev.Progress)
	}
	send(`printf '\a'` + "\r")
	evs.wait(t, 10*time.Second, "bell", blockIs(driver.EventBell, b.ID))

	// A server in front, listening on a free port on loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 for a server")
	}
	send(fmt.Sprintf("python3 -m http.server %d --bind 127.0.0.1\r", port))
	evs.wait(t, 20*time.Second, "the server in front", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProcess && ev.Block == b.ID && !ev.ForegroundSelf && strings.HasPrefix(strings.ToLower(ev.Foreground), "python")
	})
	ev = evs.wait(t, 20*time.Second, "its port", func(ev driver.Event) bool {
		return ev.Kind == driver.EventPorts && ev.Block == b.ID && ev.Ports != nil && len(ev.Ports.Ports) > 0
	})
	if p := ev.Ports.Ports[0]; p.Port != port || p.Address != "127.0.0.1" || !strings.HasPrefix(strings.ToLower(p.Process), "python") {
		t.Fatalf("ports = %+v", ev.Ports)
	}
	tp, err := d.Ports(ctx, b.SessionID, b.ID)
	if err != nil || len(tp.Ports) != 1 || tp.Ports[0].Port != port {
		t.Fatalf("Ports = %+v, %v", tp, err)
	}
	pr, err := d.Process(ctx, b.SessionID, b.ID)
	if err != nil || !strings.HasPrefix(strings.ToLower(pr.Foreground), "python") {
		t.Fatalf("Process = %+v, %v", pr, err)
	}
}

// A program that ends at once in a window that's kept: Rex sends its
// child_exited to a stream that's open by then (Watch is back), and tells
// its code to who asks later, as the broker does of a new session's.
func TestITExitsAtOnce(t *testing.T) {
	s := startServer(t)
	ctx := t.Context()
	keep := s.newSession(ctx, s.label, "keep", "/bin/sleep", "600")
	for i, c := range []struct {
		run  string
		code int
	}{{"exit 0", 0}, {"echo broken; exit 1", 1}, {"kill -9 $$", -1}, {"seq 5000; exit 3", 3}} {
		label := fmt.Sprint(s.label, "-", i)
		first, err := s.drv.NewSession(ctx, []string{"rex", "new", label, "--window", "agent", "--json", "--keep-open", "--", "/bin/sh", "-c", c.run})
		if err != nil {
			t.Fatal(err)
		}
		var evs events
		stop, err := s.drv.Watch(ctx, keep.SessionID, evs.add)
		if err != nil {
			t.Fatal(err)
		}
		next, err := s.drv.NewWindow(ctx, []string{"rex", "window", "new", "-s", s.label, "agent", "--json", "--keep-open", "--", "/bin/sh", "-c", c.run})
		if err != nil {
			t.Fatal(err)
		}
		if ev := evs.wait(t, 5*time.Second, c.run+": child_exited", blockIs(driver.EventChildExited, next.ID)); ev.ExitCode != c.code {
			t.Errorf("%s: child_exited with code %d, want %d", c.run, ev.ExitCode, c.code)
		}
		stop()
		for _, b := range []driver.Block{first, next} {
			if p, err := s.drv.Process(ctx, b.SessionID, b.ID); err != nil || !p.Exited || p.Code != c.code {
				t.Errorf("%s: %+v, %v; want code %d", c.run, p, err, c.code)
			}
			if p, err := s.drv.Capture(ctx, b.ID); err != nil || !p.Exited || p.Code != c.code {
				t.Errorf("%s: captured exited=%v code=%d, %v; want code %d", c.run, p.Exited, p.Code, err, c.code)
			}
		}
	}
	if p, err := s.drv.Process(ctx, keep.SessionID, keep.ID); err != nil || p.Exited {
		t.Errorf("one that runs: %+v, %v", p, err)
	}
}
