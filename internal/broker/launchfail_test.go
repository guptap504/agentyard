package broker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

const staleExec = "Error: agent operation failed: run interactive: File exists (os error 17)"

func TestLaunchReason(t *testing.T) {
	for _, c := range []struct {
		lines []string
		want  string
	}{
		{[]string{"", staleExec, "", ""}, staleExec},
		{[]string{"booting", "sh: 1: claude: not found"}, "sh: 1: claude: not found"},
		{[]string{"a", "b", "c", "d", "e"}, "c d e"},
		{nil, ""},
		{[]string{"❯ No, exit", "enter to confirm · esc to cancel", "", "It didn't start because", "this folder isn't trusted."}, "It didn't start because this folder isn't trusted."},
		{[]string{"Trust it?", "❯ No, exit", "enter to confirm · esc to cancel"}, "Trust it? ❯ No, exit"},
	} {
		if got := launchReason(c.lines); got != c.want {
			t.Errorf("launchReason(%q) = %q, want %q", c.lines, got, c.want)
		}
	}
	if got := launchReason([]string{"error " + strings.Repeat("x", 1000)}); len(got) > maxLaunchErr+3 {
		t.Errorf("not cut: %d", len(got))
	}
}

// smolvm's broken exec: the VM is restarted once and the agent comes up,
// in the same start (its progress ends ready).
func TestLaunchStaleExecRestartsVM(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 1, []string{staleExec}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "backend idle after the VM restart", func() bool {
		h.advance(500 * time.Millisecond)
		return h.state("backend") == state.Idle
	})
	evs := log.take("backend")
	var note bool
	for _, e := range evs {
		if e.Step == progress.StepRecover && strings.Contains(e.Msg, "exec is broken") {
			note = true
		}
		if e.Final() && e.Status == progress.Fail {
			t.Errorf("the start failed: %s", e.Msg)
		}
	}
	if !note {
		t.Errorf("no recovery note:\n%s", dump(evs))
	}
	calls := h.vm.Calls()
	if !slices.Contains(calls, "stop backend-agent") {
		t.Errorf("VM not restarted: %v", calls)
	}
	if h.claude("backend").launches != 2 {
		t.Errorf("launches %d", h.claude("backend").launches)
	}
	if l := h.live("backend"); l["start_error"] != nil {
		t.Errorf("a recovered start keeps no error: %v", l)
	}
}

// A harness that dies at launch for another reason: the window's words
// end the start, and the agent shows error with them until asked again.
func TestLaunchDiesWithReason(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.crashes, c.crash = 5, []string{"booting", "sh: 1: claude: not found"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	var fail *progress.Event
	eventually(t, "the start's failure", func() bool {
		h.advance(200 * time.Millisecond)
		for _, e := range log.take("backend") {
			if e.Final() && e.Status == progress.Fail {
				e := e
				fail = &e
			}
		}
		return fail != nil
	})
	if !strings.Contains(fail.Msg, "claude: not found") {
		t.Errorf("failure: %q", fail.Msg)
	}
	eventually(t, "error with the reason", func() bool {
		l := h.live("backend")
		return l["state"] == "error" && strings.Contains(asString(l["start_error"]), "claude: not found")
	})
	if l := h.live("backend"); l["state_reason"] != "start_failed" {
		t.Errorf("live %v", l)
	}
	n := h.claude("backend").launches
	h.advance(10 * time.Second)
	if got := h.claude("backend").launches; got != n {
		t.Errorf("relaunched without a message or a person: %d → %d", n, got)
	}
	dead := h.claude("backend").block
	// Asked again, it tries again, and this time it works; the dead
	// launch's window is closed first.
	h.mu.Lock()
	c.crashes = 0
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if l := h.live("backend"); l["start_error"] != nil {
		t.Errorf("error kept after a good start: %v", l)
	}
	if !slices.Contains(h.rex.Closes(), dead) {
		t.Errorf("dead window %s not closed: %v", dead, h.rex.Closes())
	}
}

// A launch that hangs with no SessionStart: start_timeout says what its
// window shows.
func TestLaunchTimeoutShowsWindow(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	c := h.claude("backend")
	h.mu.Lock()
	c.hang = []string{"Waiting for the network…", "Error: connect ECONNREFUSED 10.0.0.1:443"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	var fail *progress.Event
	eventually(t, "the timeout", func() bool {
		h.advance(time.Second)
		for _, e := range log.take("backend") {
			if e.Final() && e.Status == progress.Fail {
				e := e
				fail = &e
			}
		}
		return fail != nil
	})
	if !strings.HasPrefix(fail.Msg, "error (start_timeout)") || !strings.Contains(fail.Msg, "ECONNREFUSED") {
		t.Errorf("failure: %q", fail.Msg)
	}
	eventually(t, "the reason in live", func() bool {
		return strings.Contains(asString(h.live("backend")["start_error"]), "ECONNREFUSED")
	})
}

// A launch that asks something in its window (a first run's theme, a folder's
// trust) waits for the user: blocked, not a failed start, and soon.
func TestLaunchAsks(t *testing.T) {
	h := newHarness(t)
	c := h.claude("backend")
	h.mu.Lock()
	c.hang = []string{"Is this a project you trust?", "❯ No, exit", "  Yes", "enter to confirm · esc to cancel"}
	h.mu.Unlock()
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	var l registry.Live
	eventually(t, "its question", func() bool {
		h.advance(time.Second)
		live, _ := h.b.Live(t.Context())
		l = live["backend"]
		return l.State != state.Starting && l.State != state.Stopped
	})
	if l.State != state.Blocked || l.StateReason != state.ReasonAsks || l.StartError != "" {
		t.Errorf("%s %q %q", l.State, l.StateReason, l.StartError)
	}
	h.advance(5 * time.Minute)
	if live, _ := h.b.Live(t.Context()); live["backend"].State != state.Blocked {
		t.Errorf("later: %+v", live["backend"])
	}
}

func asString(v any) string { s, _ := v.(string); return s }

// A conversation Claude can't continue: the launch with --continue exits
// at once (status 0), so the agent starts again with a new one, once, and
// says so. Every agent window is kept on exit (--keep-open) to be read.
func TestLaunchContinueDiesStartsFresh(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	c := h.claude("backend")
	h.mu.Lock()
	c.stale = []string{"No conversation found to continue"}
	h.mu.Unlock()
	n := len(h.rex.Launches())
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle again", func() bool {
		h.advance(200 * time.Millisecond)
		return h.state("backend") == state.Idle && len(h.rex.Launches()) >= n+2
	})
	ls := h.rex.Launches()[n:]
	if !slices.Contains(ls[0].Argv, "--continue") {
		t.Fatalf("the restart didn't continue: %q", ls[0].Argv)
	}
	if slices.Contains(ls[1].Argv, "--continue") {
		t.Errorf("the retry continued again: %q", ls[1].Argv)
	}
	for _, l := range ls {
		if !slices.Contains(l.Argv, "--keep-open") {
			t.Errorf("agent window not kept on exit: %q", l.Argv)
		}
	}
	var noted string
	for _, e := range log.take("backend") {
		if strings.Contains(e.Msg, "new conversation") {
			noted = e.Msg
		}
	}
	if !strings.Contains(noted, "No conversation found to continue") {
		t.Errorf("no note with the reason: %q", noted)
	}
	if !slices.Contains(h.rex.Closes(), ls[0].Block.ID) {
		t.Errorf("dead window %s not closed: %v", ls[0].Block.ID, h.rex.Closes())
	}
	// Once up again, a later restart continues the new conversation.
	h.mu.Lock()
	c.stale = nil
	h.mu.Unlock()
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "idle after the next restart", func() bool {
		h.advance(200 * time.Millisecond)
		return h.state("backend") == state.Idle && len(h.rex.Launches()) >= n+3
	})
	if l := h.rex.Launches()[n+2]; !slices.Contains(l.Argv, "--continue") {
		t.Errorf("the next restart didn't continue: %q", l.Argv)
	}
}

func TestKeepOpen(t *testing.T) {
	got := keepOpen([]string{"rex", "window", "new", "-s", "x", "agent", "--json", "--", "claude", "--continue"})
	want := []string{"rex", "window", "new", "-s", "x", "agent", "--json", "--keep-open", "--", "claude", "--continue"}
	if !slices.Equal(got, want) {
		t.Errorf("keepOpen = %q", got)
	}
	if again := keepOpen(got); !slices.Equal(again, want) {
		t.Errorf("twice: %q", again)
	}
	if other := keepOpen([]string{"smolvm", "--", "x"}); slices.Contains(other, "--keep-open") {
		t.Errorf("not rex: %q", other)
	}
}

// A dead launch's window is closed by the next start, or a stop, also when
// the daemon that knew of it is gone: each counts towards the windows a Rex
// session may have. A tab beside it stays, even an exited one.
func TestDeadLaunchWindowsDontPileUp(t *testing.T) {
	h := newHarness(t, withStore())
	c := h.claude("backend")
	crash := func(n int) {
		h.mu.Lock()
		c.crashes, c.crash = n, []string{"sh: 1: claude: not found"}
		h.mu.Unlock()
	}
	session := func() string {
		id, _, _ := h.rex.FindSession(t.Context(), "backend")
		return id
	}
	windows := func() (out []string) {
		wins, _ := h.rex.Layout(t.Context(), session())
		for _, w := range wins {
			out = append(out, w.Label)
		}
		return out
	}
	crash(100)
	dies := func() {
		t.Helper()
		n := h.claude("backend").launches
		if err := h.b.Up("backend"); err != nil {
			t.Fatal(err)
		}
		eventually(t, "error", func() bool {
			h.advance(200 * time.Millisecond)
			return h.claude("backend").launches > n && h.live("backend")["state"] == "error"
		})
		h.advance(time.Second)
		// The last one's stays: agentyard open shows why it died.
		if got := windows(); !slices.Equal(got, []string{"agent"}) {
			t.Errorf("after a dead launch: windows %q", got)
		}
	}
	for range 3 {
		dies()
		h.restartBroker()
		h.advance(time.Second)
	}
	dies()
	tab, err := h.rex.NewWindow(t.Context(), []string{"rex", "window", "new", "-s", "backend", "notes", "--keep-open", "--", "true"})
	if err != nil {
		t.Fatal(err)
	}
	h.rex.ExitWith(tab.ID, 0)
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if got := windows(); !slices.Equal(got, []string{"notes"}) {
		t.Errorf("stopped: windows %q", got)
	}
}

// A harness that is dead before Rex answers with its window's block: its
// child_exited comes before anyone could know whose it is. It's said within
// a second or so all the same, in a new session and in one that's watched
// already, and one that can't be run at all isn't started twice.
func TestLaunchDeadAtOnce(t *testing.T) {
	long := make([]string, 500)
	for i := range long {
		long[i] = fmt.Sprint("line ", i)
	}
	for _, c := range []struct {
		name     string
		code     int
		says     []string
		launches int // of the second start, which continues
		want     string
	}{
		{"code 0 saying nothing", 0, []string{""}, 2, "(code 0)"},
		{"code 1", 1, []string{"broken here"}, 2, "(code 1)"},
		{"a signal", -1, []string{"Segmentation fault"}, 2, "(killed by a signal)"},
		{"more than the window holds", 3, long, 2, "line 499"},
		{"a missing program", 127, []string{"agentyard guest launch: exec: claude: not found"}, 1, "(code 127)"},
		{"no permission to run it", 126, []string{"sh: 1: claude: Permission denied"}, 1, "(code 126)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log eventLog
			h := newHarness(t, withEvents(&log))
			cl := h.claude("backend")
			h.mu.Lock()
			cl.crashes, cl.crash, cl.atOnce, cl.code = 100, c.says, true, c.code
			h.mu.Unlock()
			for i, launches := range []int{1, c.launches} {
				n := h.claude("backend").launches
				from := h.clk.Now()
				if err := h.b.Up("backend"); err != nil {
					t.Fatal(err)
				}
				var fail *progress.Event
				eventually(t, "the start's failure", func() bool {
					h.advance(100 * time.Millisecond)
					for _, e := range log.take("backend") {
						if e.Final() && e.Status == progress.Fail {
							fail = &e
						}
					}
					return fail != nil
				})
				if took := h.clk.Now().Sub(from); took > 5*time.Second {
					t.Errorf("start %d: said after %s", i+1, took)
				}
				if !strings.Contains(fail.Msg, c.want) {
					t.Errorf("start %d: %q, want %q in it", i+1, fail.Msg, c.want)
				}
				if st := h.state("backend"); st != state.Error {
					t.Errorf("start %d: it's %s afterwards", i+1, st)
				}
				if got := h.claude("backend").launches - n; i > 0 && got != launches {
					t.Errorf("start %d launched it %d times, want %d", i+1, got, launches)
				}
				h.b.mu.Lock() // the next start continues, as one with a conversation does
				h.b.agents["backend"].fresh = false
				h.b.mu.Unlock()
			}
		})
	}
}

// A harness that takes long to come up isn't dead.
func TestSlowLaunchIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	h.claude("backend").late = 25 * time.Second
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	for range 240 {
		h.advance(100 * time.Millisecond)
		if st := h.state("backend"); st == state.Error || st == state.Stopped && h.claude("backend").launches > 0 {
			t.Fatalf("it's %s while it starts", st)
		}
	}
	eventually(t, "idle", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Idle })
	if n := h.claude("backend").launches; n != 1 {
		t.Errorf("launched %d times", n)
	}
}

// A long reason is cut between characters, not inside one: the cut falls
// in the middle of a 界 here (three bytes, from byte 399).
func TestLaunchReasonCutsWholeCharacters(t *testing.T) {
	got := launchReason([]string{"error " + strings.Repeat("x", maxLaunchErr-7) + strings.Repeat("界", 50)})
	if !utf8.ValidString(got) {
		t.Fatalf("cut inside a character: %q", got)
	}
	if want := "error " + strings.Repeat("x", maxLaunchErr-7) + "…"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

const (
	convWindow = "f3c599ff-95e4-476e-9a66-1860aaf5b0d6"
	convMoved  = "201e2a30-b5a1-433f-869d-36512f05aad4"
	stillRuns  = "Your most recent conversation is running in the background (session " + convMoved + "). Use `claude agents` to find and attach to it"
)

// keepTranscript is Claude keeping session id for addr.
func (h *harness) keepTranscript(addr, id string) {
	h.t.Helper()
	d := filepath.Join(h.dir, "state", addr, "claude", "projects", "-workspace")
	if err := errors.Join(os.MkdirAll(d, 0o700), os.WriteFile(filepath.Join(d, id+".jsonl"), []byte("{}\n"), 0o600)); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) say(addr string, e hn.Event) {
	h.t.Helper()
	if _, err := h.b.Hook(addr, wire.HookParams{Event: e.Name, Events: []hn.Event{e}}, h.clk.Now()); err != nil {
		h.t.Fatal(err)
	}
}

// moveAway is ← in addr's window: its conversation goes on in the background.
func (h *harness) moveAway(addr string) {
	h.say(addr, hn.Event{Kind: hn.SessionStart, Name: "SessionStart", SessionID: convWindow})
	h.say(addr, hn.Event{Kind: hn.SessionStart, Name: "SessionStart", Source: "fork", SessionID: convMoved, Detached: true, Job: "201e2a30", MovedFrom: convWindow})
	h.keepTranscript(addr, convWindow)
	h.keepTranscript(addr, convMoved)
}

func reopens(argv []string) bool {
	s := " " + strings.Join(argv, " ") + " "
	return strings.Contains(s, " guest launch --first claude --first stop --first 201e2a30 ") && strings.Contains(s, " --resume "+convMoved+" ") && !strings.Contains(s, "--continue")
}

// The user's conversation went to the harness's background: a restart takes
// it up again from there, at once, also in the daemon after this one, and
// with the message it's started for. From then on it's in the window.
func TestRestartReopensABackgroundConversation(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.moveAway("backend")
	h.restartBroker()
	n := len(h.rex.Launches())
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	ls := h.rex.Launches()[n:]
	if len(ls) != 1 || !reopens(ls[0].Argv) || h.state("backend") != state.Idle {
		t.Fatalf("%s, %d launches: %q", h.state("backend"), len(ls), ls[0].Argv)
	}
	h.b.Restart("backend")
	h.advance(3 * time.Second)
	if l := h.rex.Launches()[n+1]; !slices.Contains(l.Argv, "--continue") || slices.Contains(l.Argv, "--first") {
		t.Errorf("in the window again, and restarted: %q", l.Argv)
	}

	// Stopped with it in the background, then started for a task.
	h.moveAway("backend")
	h.b.Stop("backend")
	h.up("frontend")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if !reopens(l.Argv) || !strings.HasPrefix(l.Argv[len(l.Argv)-1], "[a2a") {
		t.Errorf("for a task: %q", l.Argv)
	}
}

// Continuing finds a conversation open in the background that isn't the
// agent's own (another task's): the agent's own is resumed by its id, and
// the other one isn't touched.
func TestAnotherConversationInTheWay(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.say("backend", hn.Event{Kind: hn.SessionStart, Name: "SessionStart", SessionID: convWindow})
	h.keepTranscript("backend", convWindow)
	h.claude("backend").stale = []string{stillRuns}
	n := len(h.rex.Launches())
	h.b.Restart("backend")
	eventually(t, "idle again", func() bool {
		h.advance(200 * time.Millisecond)
		return h.state("backend") == state.Idle && len(h.rex.Launches()) >= n+2
	})
	if ls := h.rex.Launches()[n:]; len(ls) != 2 || !strings.Contains(strings.Join(ls[1].Argv, " "), " --resume "+convWindow) || slices.Contains(ls[1].Argv, "--first") {
		t.Errorf("%d launches, the last %q", len(ls), ls[len(ls)-1].Argv)
	}
}

// A conversation in the background that can't be taken back: the agent says
// so, with its id and what to do, and never starts an empty one in its place.
func TestBackgroundConversationThatStays(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.b.mu.Lock()
	h.b.agents["backend"].conv = hn.Conversation{} // an older agentyard started it
	h.b.mu.Unlock()
	h.claude("backend").stale = []string{stillRuns}
	n := len(h.rex.Launches())
	h.b.Restart("backend")
	eventually(t, "error", func() bool { h.advance(200 * time.Millisecond); return h.state("backend") == state.Error })
	h.advance(10 * time.Minute)
	if ls := h.rex.Launches()[n:]; len(ls) != 1 {
		t.Errorf("%d launches, the last %q", len(ls), ls[len(ls)-1].Argv)
	}
	live, _ := h.b.Live(t.Context())
	if e := live["backend"].StartError; !strings.Contains(e, "claude attach "+convMoved) || !strings.Contains(e, "claude stop "+convMoved) {
		t.Errorf("it says %q", e)
	}
	// The user ended it, as told: it continues.
	h.mu.Lock()
	h.agent["backend"].stale = nil
	h.mu.Unlock()
	h.up("backend")
	if l := h.rex.Launches()[n+1]; !slices.Contains(l.Argv, "--continue") {
		t.Errorf("after that: %q", l.Argv)
	}
}

// Reset forgets where the conversation was: its state is wiped.
func TestResetForgetsTheConversation(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.moveAway("backend")
	h.b.Stop("backend")
	h.advance(time.Second)
	if _, _, _, err := h.b.Reset("backend"); err != nil {
		t.Fatal(err)
	}
	h.up("backend")
	if l := h.rex.Launches()[len(h.rex.Launches())-1]; slices.Contains(l.Argv, "--first") || slices.Contains(l.Argv, "--resume") {
		t.Errorf("%q", l.Argv)
	}
}
