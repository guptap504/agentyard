package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

type hookEnv struct {
	t     *testing.T
	dir   string // holds the socket and the state dir
	sock  string
	state string
	tty   string
	job   string // CLAUDE_JOB_DIR
}

func newHookEnv(t *testing.T) *hookEnv {
	dir := testkit.ShortDir(t)
	e := &hookEnv{t: t, dir: dir, sock: filepath.Join(dir, "a.sock"), state: filepath.Join(dir, "state"), tty: "/dev/pts/7"}
	if err := os.Mkdir(e.state, 0o700); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *hookEnv) getenv(k string) string {
	switch k {
	case "AGENTYARD_SOCK":
		return e.sock
	case "AGENTYARD_STATE":
		return e.state
	case "AGENTYARD_AGENT":
		return "frontend"
	case "CLAUDE_JOB_DIR":
		return e.job
	}
	return ""
}

// run runs one hook and returns its stdout and how long it took.
func (e *hookEnv) run(event, input string) (string, time.Duration) {
	return e.runWith(event, strings.NewReader(input))
}

func (e *hookEnv) runWith(event string, stdin io.Reader) (string, time.Duration) {
	var out, errb bytes.Buffer
	start := time.Now()
	Hook(context.Background(), HookOptions{
		Event: event, Stdin: stdin, Stdout: &out, Stderr: &errb, Getenv: e.getenv, Start: start,
		TTY: func() string { return e.tty },
	})
	return out.String(), time.Since(start)
}

func (e *hookEnv) spool() []wire.HookParams {
	b, err := os.ReadFile(filepath.Join(e.state, SpoolName))
	if err != nil {
		return nil
	}
	var out []wire.HookParams
	for l := range bytes.SplitSeq(bytes.TrimSpace(b), []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		var p wire.HookParams
		if err := json.Unmarshal(l, &p); err != nil {
			e.t.Fatalf("bad spool line %q: %v", l, err)
		}
		out = append(out, p)
	}
	return out
}

func spoolEvents(ps []wire.HookParams) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Event)
	}
	return out
}

// A hook of a session Claude Code keeps in the background says so.
func TestHookOfABackgroundSession(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.handle(wire.MethodHook, func(*fakeCall) (any, *wire.Error) { return wire.HookResult{}, nil })
	e.run("Stop", `{"session_id":"s1"}`)
	e.job = "/home/agent/.claude/jobs/s2"
	e.run("Stop", `{"session_id":"s2"}`)
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hooks) != 2 || b.hooks[0].Events[0].Detached || !b.hooks[1].Events[0].Detached || b.hooks[1].Events[0].Job != "s2" {
		t.Errorf("hooks = %+v", b.hooks)
	}
}

func TestHookAckedAndBrief(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.handle(wire.MethodHook, func(fc *fakeCall) (any, *wire.Error) {
		var p wire.HookParams
		fc.m.DecodeParams(&p)
		if p.Event == "SessionStart" {
			return wire.HookResult{Stdout: "agentyard brief: you are `frontend`"}, nil
		}
		return wire.HookResult{}, nil
	})

	out, _ := e.run("SessionStart", `{"hook_event_name":"SessionStart","source":"startup","session_id":"s1"}`)
	if out != "agentyard brief: you are `frontend`\n" {
		t.Errorf("SessionStart stdout = %q", out)
	}
	out, _ = e.run("Stop", `{"hook_event_name":"Stop","background_tasks":[]}`)
	if out != "" {
		t.Errorf("Stop printed %q; a hook prints nothing but the broker's answer", out)
	}
	out, _ = e.run("", `{"hook_event_name":"UserPromptSubmit","prompt":"hi"}`) // event from the input
	if out != "" {
		t.Errorf("stdout = %q", out)
	}
	out, _ = e.run("Notification", "not json\n")
	if out != "" {
		t.Errorf("stdout = %q", out)
	}

	if got := b.hookEvents(); !slices.Equal(got, []string{"SessionStart", "Stop", "UserPromptSubmit", "Notification"}) {
		t.Fatalf("broker got %v", got)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.hooks[0]
	if h.AgentHint != "frontend" || h.TTY != "/dev/pts/7" || h.SentNs == 0 || h.Replayed {
		t.Errorf("hook params = %+v", h)
	}
	var in map[string]any
	if err := json.Unmarshal(h.Input, &in); err != nil || in["session_id"] != "s1" {
		t.Errorf("input = %s (%v)", h.Input, err)
	}
	if string(b.hooks[3].Input) != `"not json"` {
		t.Errorf("non-JSON input sent as %s, want a JSON string", b.hooks[3].Input)
	}
	for _, hp := range b.hellos {
		if hp.Proto != wire.Proto || hp.Role != wire.RoleHook {
			t.Errorf("hello = %+v", hp)
		}
	}
	if len(b.hellos) != 4 {
		t.Errorf("%d hellos for 4 hooks: every connection starts with one", len(b.hellos))
	}
	if sp := e.spool(); len(sp) != 0 {
		t.Errorf("spool = %v after acked hooks", spoolEvents(sp))
	}
}

func TestHookSpoolsWhileDownAndReplaysInOrder(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.handle(wire.MethodHook, func(fc *fakeCall) (any, *wire.Error) {
		var p wire.HookParams
		fc.m.DecodeParams(&p)
		if p.Event == "SessionStart" {
			return wire.HookResult{Stdout: "brief"}, nil
		}
		return wire.HookResult{}, nil
	})
	b.stop() // the socket file stays: connection refused, as for a broker that died

	for _, ev := range []string{"UserPromptSubmit", "PreToolUse", "Stop"} {
		out, took := e.run(ev, fmt.Sprintf(`{"hook_event_name":%q}`, ev))
		if out != "" {
			t.Errorf("%s printed %q while the broker was down", ev, out)
		}
		if took > 300*time.Millisecond {
			t.Errorf("%s took %s with the broker down", ev, took)
		}
	}
	sp := e.spool()
	if got := spoolEvents(sp); !slices.Equal(got, []string{"UserPromptSubmit", "PreToolUse", "Stop"}) {
		t.Fatalf("spool = %v", got)
	}
	for _, p := range sp {
		if !p.Replayed || p.TTY != "/dev/pts/7" || len(p.Input) == 0 {
			t.Errorf("spooled %+v", p)
		}
	}

	b.restart()
	out, _ := e.run("SessionStart", `{"hook_event_name":"SessionStart","source":"resume"}`)
	if out != "brief\n" {
		t.Errorf("SessionStart after replay printed %q", out)
	}
	want := []string{"UserPromptSubmit(r)", "PreToolUse(r)", "Stop(r)", "SessionStart"}
	if got := b.hookEvents(); !slices.Equal(got, want) {
		t.Errorf("broker got %v, want %v", got, want)
	}
	if sp := e.spool(); len(sp) != 0 {
		t.Errorf("spool not drained: %v", spoolEvents(sp))
	}
}

func TestHookPartialReplayKeepsOrder(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.stop()
	for _, ev := range []string{"A", "B", "C"} {
		e.run(ev, "{}")
	}
	b.restart()
	n := 0
	b.handle(wire.MethodHook, func(fc *fakeCall) (any, *wire.Error) {
		n++
		if n == 2 { // ack A, then die on B
			fc.drop()
			return nil, nil
		}
		return wire.HookResult{}, nil
	})
	e.run("D", "{}")
	if got := spoolEvents(e.spool()); !slices.Equal(got, []string{"B", "C", "D"}) {
		t.Fatalf("spool = %v, want B C D (A acked; D after the rest)", got)
	}
	b.handle(wire.MethodHook, nil)
	e.run("E", "{}")
	want := []string{"A(r)", "B(r)", "B(r)", "C(r)", "D(r)", "E"}
	if got := b.hookEvents(); !slices.Equal(got, want) {
		t.Errorf("broker got %v, want %v", got, want)
	}
	if len(e.spool()) != 0 {
		t.Errorf("spool = %v", spoolEvents(e.spool()))
	}
}

func TestHookBrokerErrorIsAnAck(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.handle(wire.MethodHook, func(*fakeCall) (any, *wire.Error) {
		return nil, &wire.Error{Code: wire.CodeInternal, Message: "no local agent x"}
	})
	if out, _ := e.run("Stop", "{}"); out != "" {
		t.Errorf("printed %q", out)
	}
	if sp := e.spool(); len(sp) != 0 {
		t.Errorf("an error answer was spooled: %v (it would poison the spool)", spoolEvents(sp))
	}
}

func TestHookTimeLimits(t *testing.T) {
	t.Run("hello never answered", func(t *testing.T) {
		e := newHookEnv(t)
		b := newFakeBroker(t, e.dir)
		b.setHello(func() (any, *wire.Error) { return nil, nil }) // accepts, never answers (the VM proxy with no host listener can look like this)
		out, took := e.run("Stop", "{}")
		if out != "" || took < 350*time.Millisecond || took > 550*time.Millisecond {
			t.Errorf("stdout %q after %s; want nothing after ~400 ms", out, took)
		}
		if got := spoolEvents(e.spool()); !slices.Equal(got, []string{"Stop"}) {
			t.Errorf("spool = %v", got)
		}
	})
	t.Run("slow ack", func(t *testing.T) {
		e := newHookEnv(t)
		b := newFakeBroker(t, e.dir)
		b.handle(wire.MethodHook, func(*fakeCall) (any, *wire.Error) {
			time.Sleep(time.Second)
			return wire.HookResult{}, nil
		})
		_, took := e.run("PreToolUse", "{}")
		if took > 900*time.Millisecond { // on a slow computer, and before the ack
			t.Errorf("took %s; the budget is 400 ms", took)
		}
		if got := spoolEvents(e.spool()); !slices.Equal(got, []string{"PreToolUse"}) {
			t.Errorf("spool = %v", got)
		}
	})
	t.Run("SessionStart waits up to 2 s for the brief", func(t *testing.T) {
		e := newHookEnv(t)
		b := newFakeBroker(t, e.dir)
		b.handle(wire.MethodHook, func(*fakeCall) (any, *wire.Error) {
			time.Sleep(time.Second)
			return wire.HookResult{Stdout: "late brief"}, nil
		})
		out, took := e.run("SessionStart", "{}")
		if out != "late brief\n" || took > 1500*time.Millisecond {
			t.Errorf("stdout %q after %s", out, took)
		}
		b.handle(wire.MethodHook, func(*fakeCall) (any, *wire.Error) {
			time.Sleep(3 * time.Second)
			return wire.HookResult{Stdout: "too late"}, nil
		})
		out, took = e.run("SessionStart", "{}")
		if out != "" || took > 2200*time.Millisecond {
			t.Errorf("stdout %q after %s; want nothing by 2 s", out, took)
		}
	})
	t.Run("stdin never closes", func(t *testing.T) {
		e := newHookEnv(t)
		b := newFakeBroker(t, e.dir)
		pr, pw := io.Pipe()
		defer pw.Close()
		_, took := e.runWith("Stop", pr)
		if took > 550*time.Millisecond {
			t.Errorf("took %s", took)
		}
		// The hook doesn't wait for the broker to record the event: wait
		// for it here (a loaded machine can take a moment).
		waitFor(t, "the event, without its input", func() bool { return slices.Equal(b.hookEvents(), []string{"Stop"}) })
	})
}

func TestHookOutsideAgentyardDoesNothing(t *testing.T) {
	e := newHookEnv(t) // no broker, no socket file, no state folder: not an agent
	e.state = filepath.Join(e.dir, "none")
	out, took := e.run("Stop", "{}")
	if out != "" || took > 50*time.Millisecond {
		t.Errorf("stdout %q after %s", out, took)
	}
	if _, err := os.Stat(e.state); err == nil {
		t.Error("it made a state folder")
	}
}

// A daemon that ends in order takes the agents' sockets with it: what an agent
// says before the next one is there isn't lost.
func TestHookKeptWhileTheDaemonRestarts(t *testing.T) {
	e := newHookEnv(t)
	if out, took := e.run("SessionStart", `{"hook_event_name":"SessionStart","source":"startup"}`); out != "" || took > 300*time.Millisecond {
		t.Errorf("stdout %q after %s", out, took)
	}
	if got := spoolEvents(e.spool()); !slices.Equal(got, []string{"SessionStart"}) {
		t.Fatalf("kept %v", got)
	}
	b := newFakeBroker(t, e.dir)
	e.run("Stop", `{"hook_event_name":"Stop"}`)
	if got := b.hookEvents(); !slices.Equal(got, []string{"SessionStart(r)", "Stop"}) {
		t.Errorf("the next daemon got %v", got)
	}
}

func TestHookConcurrentWhileDown(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.stop()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			e.run(fmt.Sprintf("E%d", i), `{"pad":"`+strings.Repeat("x", 2000)+`"}`)
		})
	}
	wg.Wait()
	late, _ := filepath.Glob(filepath.Join(e.state, SpoolName+".late", "*.jsonl"))
	if n := len(e.spool()) + len(late); n != 20 {
		t.Fatalf("spool has %d of 20 hooks (lines lost or torn under concurrency)", n)
	}
	b.restart()
	e.run("Last", "{}")
	got := b.hookEvents()
	if len(got) != 21 || got[20] != "Last" {
		t.Errorf("broker got %d hooks, last %v", len(got), got[len(got)-1])
	}
}

func TestTTYFromProc(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Linux guest's /proc, faked with links that Windows writes with backslashes")
	}
	root := t.TempDir()
	old := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = old })
	write := func(pid, stat string) {
		os.MkdirAll(filepath.Join(root, pid, "fd"), 0o755)
		os.WriteFile(filepath.Join(root, pid, "stat"), []byte(stat), 0o644)
	}
	// pid (comm) state ppid pgrp session tty_nr ...; /dev/pts/3 is major 136, minor 3.
	write("self", "40 (agentyard) S 30 40 20 34819 40 0 0")
	if got := controllingTTY(); got != "/dev/pts/3" {
		t.Errorf("tty_nr: got %q", got)
	}
	// A minor past 255 uses the high minor bits.
	write("self", fmt.Sprintf("40 (a b) S 30 40 20 %d 40", (136<<8)|(300&0xff)|((300&^0xff)<<12)))
	if got := controllingTTY(); got != "/dev/pts/300" {
		t.Errorf("tty_nr with a big minor: got %q", got)
	}
	// No controlling tty: walk up to a parent whose stdin is a pty.
	write("self", "40 (sh) S 30 40 40 0 -1")
	write("30", "30 (node) S 20 30 20 0 -1")
	write("20", "20 (claude) S 1 20 20 0 -1")
	os.Symlink("pipe:[123]", filepath.Join(root, "30", "fd", "0"))
	os.Symlink("/dev/pts/0", filepath.Join(root, "20", "fd", "0"))
	if got := controllingTTY(); got != "/dev/pts/0" {
		t.Errorf("parent walk: got %q", got)
	}
	os.Remove(filepath.Join(root, "20", "fd", "0"))
	if got := controllingTTY(); got != "" {
		t.Errorf("no tty anywhere: got %q", got)
	}
}

// A hook that can't get the spool's lock in time isn't lost: it waits in
// the late folder, and the next hook that holds the lock replays it.
func TestHookSpoolBusyGoesLate(t *testing.T) {
	e := newHookEnv(t)
	b := newFakeBroker(t, e.dir)
	b.stop()
	held, err := openSpool(filepath.Join(e.state, SpoolName), time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	e.run("Busy", "{}")
	late, _ := filepath.Glob(filepath.Join(e.state, SpoolName+".late", "*.jsonl"))
	if len(late) != 1 || len(e.spool()) != 0 {
		t.Fatalf("late %v, spool %v", late, e.spool())
	}
	if err := held.close(); err != nil {
		t.Fatal(err)
	}
	b.restart()
	e.run("Next", "{}")
	if got := b.hookEvents(); !slices.Equal(got, []string{"Busy(r)", "Next"}) {
		t.Errorf("broker got %v", got)
	}
	if late, _ := filepath.Glob(filepath.Join(e.state, SpoolName+".late", "*")); len(late) != 0 {
		t.Errorf("late files left: %v", late)
	}
}
