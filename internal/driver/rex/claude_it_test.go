package rex

// A manual integration test against a real Claude Code running in a VM in
// a Rex block that the caller set up (see the package README notes in the
// final report). It runs only when every AGENTYARD_IT_CLAUDE_* variable is
// set:
//
//	AGENTYARD_IT_CLAUDE_REX    the throwaway Rex server, unix:///…/rx.sock
//	AGENTYARD_IT_CLAUDE_BLOCK  the agent block (Claude idle at an empty box)
//	AGENTYARD_IT_CLAUDE_VM     the smolvm machine Claude runs in
//	AGENTYARD_IT_CLAUDE_STATE  the host state dir mounted at /state
//
// It spends one short haiku turn.

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/state"
)

func claudeEnv(t *testing.T) (server, block, vm, stateDir string) {
	t.Helper()
	server, block = os.Getenv("AGENTYARD_IT_CLAUDE_REX"), os.Getenv("AGENTYARD_IT_CLAUDE_BLOCK")
	vm, stateDir = os.Getenv("AGENTYARD_IT_CLAUDE_VM"), os.Getenv("AGENTYARD_IT_CLAUDE_STATE")
	if server == "" || block == "" || vm == "" || stateDir == "" {
		t.Skip("needs AGENTYARD_IT_CLAUDE_{REX,BLOCK,VM,STATE}: a real Claude in a VM in a throwaway Rex server")
	}
	return
}

// pgrepBadge is the broker's badge command today (broker.badgeArgv).
func pgrepBadge(seq string) []string {
	return []string{"sh", "-c", `p=$(readlink /proc/$(pgrep -xo claude)/fd/0) && printf '%s' "$1" > "$p"`, "agentyard-badge", seq}
}

// ttyBadge writes to a pty the SessionStart hook reported (wire.HookParams
// TTY), checking it's still a character device.
func ttyBadge(tty, seq string) []string {
	return []string{"sh", "-c", `[ -c "$1" ] && printf '%s' "$2" > "$1"`, "agentyard-badge", tty, seq}
}

func vmExec(t *testing.T, vm string, argv ...string) string {
	t.Helper()
	out, err := exec.Command("smolvm", append([]string{"machine", "exec", "--name", vm, "--"}, argv...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("smolvm machine exec %v: %v\n%s", argv, err, out)
	}
	return string(out)
}

func TestITClaudeWriteAndBadge(t *testing.T) {
	server, block, vm, stateDir := claudeEnv(t)
	ctx := context.Background()
	d := New(WithServer(server))

	c, err := d.Capture(ctx, block)
	if err != nil || c.Exited {
		t.Fatalf("capture: %v exited=%v", err, c.Exited)
	}
	if r := screen.Classify(c.VT, c.Rows, c.CursorRow, c.CursorCol); r.Box != state.BoxEmpty {
		t.Fatalf("Claude's box isn't empty: %+v\n%s", r, c.VT)
	}
	session, err := d.sessionOf(ctx, block)
	if err != nil {
		t.Fatal(err)
	}
	var evs events
	stop, err := d.Watch(ctx, session, evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// Badge, the broker's way: a child record into Claude's guest pty from
	// a separate, non-tty exec. It never touches Claude's own root record.
	msg := "frontend → t-b1: badge from the rex driver test"
	start := time.Now()
	vmExec(t, vm, pgrepBadge(osc7501("working", msg))...)
	t.Logf("pgrep badge exec took %s", time.Since(start))
	b := evs.wait(t, 5*time.Second, "badge record", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "agentyard" && ev.Status.State == "working"
	})
	if b.Block != block || b.Status.Msg != msg || b.Status.App != "agentyard" {
		t.Fatalf("badge event = %+v", b)
	}
	// The pty the SessionStart hook saw: /proc/<claude>/fd/0 from the hook's
	// parent (the probe hook writes it under /state/agentyard-hook).
	tty := strings.TrimSpace(vmExec(t, vm, "sh", "-c", `readlink /proc/$(pgrep -xo claude)/fd/0`))
	vmExec(t, vm, ttyBadge(tty, "\x1b]7501;state=clear:id=agentyard\x1b\\")...)
	evs.wait(t, 5*time.Second, "badge cleared", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "agentyard" && ev.Status.State == "clear"
	})
	time.Sleep(300 * time.Millisecond)
	if c, _ := d.Capture(ctx, block); screen.Classify(c.VT, c.Rows, c.CursorRow, c.CursorCol).Box != state.BoxEmpty {
		t.Fatalf("the badge disturbed Claude's screen:\n%s", c.VT)
	}

	// One write: bracketed paste plus Enter. Claude submits it as one
	// prompt, byte for byte (checked in its transcript).
	envelope := "[a2a · from smtest · task t-b1] Reply with exactly the word ACK-SMTEST-B1 and nothing else."
	before := time.Now()
	if err := d.Write(ctx, block, "\x1b[200~"+envelope+"\x1b[201~\r"); err != nil {
		t.Fatal(err)
	}
	evs.wait(t, 15*time.Second, "Claude working", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.ID == "" && ev.Status.App == "claude-code" && ev.Status.State == "working"
	})
	deadline := time.Now().Add(60 * time.Second)
	for {
		c, err = d.Capture(ctx, block)
		if err == nil && strings.Count(c.VT, "ACK-SMTEST-B1") >= 2 { // the prompt line and the reply
			if r := screen.Classify(c.VT, c.Rows, c.CursorRow, c.CursorCol); r.Box == state.BoxEmpty {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no reply on screen:\n%s", c.VT)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if got := userPrompts(t, filepath.Join(stateDir, "claude", "projects", "-workspace"), before); !contains(got, envelope) {
		t.Fatalf("transcript prompts since the write = %q, want exactly %q", got, envelope)
	}
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// userPrompts reads the typed prompts from Claude's newest transcripts.
func userPrompts(t *testing.T, dir string, since time.Time) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	sort.Slice(files, func(i, j int) bool {
		a, _ := os.Stat(files[i])
		b, _ := os.Stat(files[j])
		return a.ModTime().After(b.ModTime())
	})
	var out []string
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || st.ModTime().Before(since) {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		for sc.Scan() {
			var e struct {
				Type    string `json:"type"`
				Message struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "user" || e.Message.Role != "user" {
				continue
			}
			var s string
			if json.Unmarshal(e.Message.Content, &s) == nil {
				out = append(out, s)
				continue
			}
			var parts []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(e.Message.Content, &parts) == nil {
				for _, p := range parts {
					if p.Type == "text" {
						out = append(out, p.Text)
					}
				}
			}
		}
		fh.Close()
	}
	return out
}

// Close versus crash with a real Claude, and why `pgrep -xo claude` picks
// the wrong pty once a second Claude runs in the VM. It closes the agent's
// window, relaunches it, and finally stops the VM (then starts it again).
// It sends no prompt.
func TestITClaudeCloseRelaunchCrash(t *testing.T) {
	server, block, vm, stateDir := claudeEnv(t)
	ctx := context.Background()
	d := New(WithServer(server))
	session, err := d.sessionOf(ctx, block)
	if err != nil {
		t.Fatal(err)
	}
	var evs events
	stop, err := d.Watch(ctx, session, evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	claudeArgv := []string{"smolvm", "machine", "exec", "-it", "-e", "COLORTERM=truecolor", "--name", vm, "--", "claude", "--model", "haiku", "--permission-mode", "default"}
	waitBox := func(b string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			c, err := d.Capture(ctx, b)
			if err == nil && screen.Classify(c.VT, c.Rows, c.CursorRow, c.CursorCol).Box == state.BoxEmpty {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("Claude in %s never showed an empty box:\n%s", b, c.VT)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	resize := func(b string) {
		d.blockCall(ctx, session, b, "resize", map[string]any{"columns": 120, "rows": 40}, nil)
	}

	// A person's second Claude in the same VM (debugging, say).
	human, err := d.NewWindow(ctx, append([]string{"rex", "window", "new", "-s", session, "human", "--focus=false", "--json", "--"}, claudeArgv...))
	if err != nil {
		t.Fatal(err)
	}
	resize(human.ID)
	waitBox(human.ID)
	t.Logf("guest claudes: %s", vmExec(t, vm, "sh", "-c", `for p in $(pgrep -x claude); do echo "$p $(readlink /proc/$p/fd/0)"; done`))

	// 1. A person closes the agent's window: block_closed, no child_exited.
	var w struct {
		Blocks []struct {
			ID     string `json:"block_id"`
			Window string `json:"window_id"`
		} `json:"blocks"`
	}
	d.call(ctx, "session.list_blocks", map[string]any{"session_id": session}, &w)
	var wid string
	for _, b := range w.Blocks {
		if b.ID == block {
			wid = b.Window
		}
	}
	if err := d.call(ctx, "session.close_window", map[string]any{"session_id": session, "window_id": wid}, nil); err != nil {
		t.Fatal(err)
	}
	if ev := evs.wait(t, 10*time.Second, "block_closed", blockIs(driver.EventBlockClosed, block)); !ev.ByUser {
		t.Fatal("closing the agent window: ByUser=false")
	}
	time.Sleep(500 * time.Millisecond)
	evs.none(t, "child_exited for a closed window", blockIs(driver.EventChildExited, block))
	t.Logf("after close, guest claudes: %s", vmExec(t, vm, "sh", "-c", `for p in $(pgrep -x claude); do echo "$p $(readlink /proc/$p/fd/0)"; done`))

	// 2. Relaunch the agent. Its SessionStart hook (the probe) records the
	//    pty from the hook's side.
	agent, err := d.NewWindow(ctx, append([]string{"rex", "window", "new", "-s", session, "agent", "--focus=false", "--json", "--"}, claudeArgv...))
	if err != nil {
		t.Fatal(err)
	}
	resize(agent.ID)
	waitBox(agent.ID)
	probes, _ := filepath.Glob(filepath.Join(stateDir, "agentyard-hook", "probe-*"))
	sort.Strings(probes)
	if len(probes) == 0 {
		t.Fatal("no SessionStart probe record")
	}
	probe, _ := os.ReadFile(probes[len(probes)-1])
	t.Logf("SessionStart probe (newest):\n%s", probe)
	tty := ""
	for _, l := range strings.Split(string(probe), "\n") {
		if strings.Contains(l, "comm=claude") {
			for _, f := range strings.Fields(l) {
				if strings.HasPrefix(f, "fd0=") {
					tty = strings.TrimPrefix(f, "fd0=")
				}
			}
		}
	}
	t.Logf("guest claudes: %s", vmExec(t, vm, "sh", "-c", `for p in $(pgrep -x claude); do echo "$p $(readlink /proc/$p/fd/0)"; done; echo oldest=$(pgrep -xo claude)`))

	// 3. The broker's pgrep badge lands in the oldest Claude: the human's.
	vmExec(t, vm, pgrepBadge(osc7501("working", "pgrep badge"))...)
	ev := evs.wait(t, 5*time.Second, "pgrep badge", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.Msg == "pgrep badge"
	})
	t.Logf("pgrep badge went to %s (agent %s, human %s)", short(ev.Block), short(agent.ID), short(human.ID))
	if ev.Block != human.ID {
		t.Logf("pgrep picked the agent this time")
	}
	// The pty the agent's own SessionStart hook saw goes to the agent.
	if tty == "" {
		t.Fatal("probe recorded no claude pty")
	}
	vmExec(t, vm, ttyBadge(tty, osc7501("working", "tty badge"))...)
	ev = evs.wait(t, 5*time.Second, "tty badge", func(ev driver.Event) bool {
		return ev.Kind == driver.EventProgramStatus && ev.Status.Msg == "tty badge"
	})
	if ev.Block != agent.ID {
		t.Fatalf("hook-recorded pty badge went to %s, not the agent %s", ev.Block, agent.ID)
	}

	// 4. The VM stops under both Claudes: child_exited (1) then
	//    block_closed, not by a person.
	if out, err := exec.Command("smolvm", "machine", "stop", "--name", vm).CombinedOutput(); err != nil {
		t.Fatalf("machine stop: %v %s", err, out)
	}
	for _, b := range []string{agent.ID, human.ID} {
		ex := evs.wait(t, 15*time.Second, "child_exited "+short(b), blockIs(driver.EventChildExited, b))
		cl := evs.wait(t, 15*time.Second, "block_closed "+short(b), blockIs(driver.EventBlockClosed, b))
		t.Logf("%s: exit %d, closed byUser=%v", short(b), ex.ExitCode, cl.ByUser)
		if cl.ByUser {
			t.Fatal("VM stop reported as a person's close")
		}
	}
	if out, err := exec.Command("smolvm", "machine", "start", "--name", vm).CombinedOutput(); err != nil {
		t.Fatalf("machine start: %v %s", err, out)
	}
	t.Logf("events:%s", fmtEvents(evs.all()))
}
