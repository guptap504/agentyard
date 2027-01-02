package agent_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	uib "github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

func card(m *coretest.Mesh, agent string) *registry.Card {
	for i := range m.Snap.Cards {
		if m.Snap.Cards[i].Address == agent {
			return &m.Snap.Cards[i]
		}
	}
	panic("no " + agent)
}

// until draws until text shows, with a call held.
func until(r *uitest.Rig, text string) {
	r.T.Helper()
	for range 2000 {
		if r.App.Drain(); r.HasText(text) {
			return
		}
		r.Frame()
		time.Sleep(time.Millisecond)
	}
	r.T.Fatalf("no %q: %q", text, r.Texts())
}

func answer(r *uitest.Rig, i int) { r.Sys.Answer = func(native.Question) int { return i } }

func TestStoppedPageStarts(t *testing.T) {
	r := uitest.New(t)
	r.Go("billing")
	r.Has("Start billing", "~/code/billing")
	r.Shots("page-stopped")
	r.Key(0, ui.KeyEnter) // the button has the focus
	r.Settle()
	r.Called("Open billing")
}

func TestFailedPageSaysWhy(t *testing.T) {
	r := uitest.New(t)
	r.Go("mobile")
	r.Has("the folder ~/code/mobile isn't there", "Start mobile")
	r.Shots("page-failed")
}

// A build says far more lines than the app keeps steps: the start's own
// stay on screen, with the bar of the one under way.
func TestStepsOutlastABuildsOutput(t *testing.T) {
	r := uitest.New(t)
	release := r.Daemon.Hold("Open")
	defer release()
	r.Daemon.SetState("billing", state.Starting, "")
	r.Refresh()
	say := func(e progress.Event) {
		e.Agent, e.Op, e.Time = "billing", progress.OpUp, time.Now()
		r.Daemon.Push(e)
	}
	r.App.ShowAgent("billing")
	say(progress.Event{Step: progress.StepSpec, Status: progress.OK, Msg: "spec resolved"})
	say(progress.Event{Step: progress.StepTemplateStep, Status: progress.Start, Msg: "2/6 machine start"})
	until(r, "2/6 machine start")
	for i := range 900 {
		say(progress.Event{Step: progress.StepTemplateOutput, Status: progress.Info, Msg: fmt.Sprint("a line of the build ", i)})
	}
	say(progress.Event{Step: progress.StepTemplateStep, Status: progress.Start, Msg: "3/6 the last step"})
	until(r, "3/6 the last step")
	r.Has("spec resolved", "2/6 machine start")
}

// Opening it says why it failed and what to do: the reason isn't there twice.
func TestAFailedOpenSaysItOnce(t *testing.T) {
	const why = "the VM needs 1024 MB of memory, and this machine has 700 MB free"
	r := uitest.New(t)
	r.Daemon.Fail("Open", errors.New("mobile: start failed: "+why+" (it isn't retried until that's fixed: stop something there)"))
	r.Daemon.Update(func(m *coretest.Mesh) { card(m, "mobile").StartError = why })
	r.Refresh()
	r.Go("mobile")
	r.Has(why)
	r.Click("Start mobile")
	until(r, "stop something there")
	if n := strings.Count(strings.Join(r.Texts(), "\n"), why); n != 1 {
		t.Errorf("it's said %d times: %q", n, r.Texts())
	}
	r.Shots("page-open-failed")
}

func TestStartingShowsSteps(t *testing.T) {
	r := uitest.New(t)
	release := r.Daemon.Hold("Open")
	defer release()
	r.Daemon.SetState("billing", state.Starting, "")
	r.Refresh()
	now := time.Now()
	say := func(e progress.Event) {
		e.Agent, e.Op, e.Time = "billing", progress.OpUp, now
		r.Daemon.Push(e)
	}
	say(progress.Event{Step: "vm", Status: progress.OK, Msg: "an older start's step"})
	say(progress.Event{Step: progress.StepSpec, Status: progress.OK, Msg: "spec resolved", Elapsed: 12 * time.Millisecond})
	say(progress.Event{Step: "image", Status: progress.Start, Msg: "pull the base image"})
	say(progress.Event{Step: "image", Status: progress.Info, Msg: "pull the base image", Bytes: &progress.Bytes{Done: 10 << 20, Total: 40 << 20}})
	r.App.ShowAgent("billing")
	until(r, "Pull the base image")
	r.Has("Starting…", "spec resolved", "12 ms")
	r.Hasnt("an older start's step", "Start billing")
	r.Shots("page-starting")
	say(progress.Event{Step: "image", Status: progress.OK, Msg: "base image ready", Elapsed: 3 * time.Second})
	until(r, "base image ready")
	r.Hasnt("Pull the base image")
}

// A template's build is a few steps in plain words, each once, and the one
// under way says for how long it has been.
func TestStartingShowsABuild(t *testing.T) {
	r := uitest.New(t)
	release := r.Daemon.Hold("Open")
	defer release()
	r.Daemon.SetState("billing", state.Building, "")
	r.Refresh()
	say := func(e progress.Event) {
		e.Agent, e.Op, e.Time = "billing", progress.OpUp, time.Now()
		r.Daemon.Push(e)
	}
	say(progress.Event{Step: progress.StepSpec, Status: progress.OK, Msg: "spec resolved"})
	say(progress.Event{Step: progress.StepTemplate, Status: progress.Start, Msg: "building the template"})
	say(progress.Event{Step: progress.StepTemplateStep, Status: progress.Start, Msg: "1/6 machine create"})
	say(progress.Event{Step: progress.StepTemplateStep, Status: progress.OK, Msg: "1/6 machine create", Elapsed: 30 * time.Millisecond})
	say(progress.Event{Step: progress.StepTemplateStep, Status: progress.Start, Msg: "2/6 machine start (runs init)"})
	r.App.ShowAgent("billing")
	until(r, "2/6 install the agent and its tools")
	if n := strings.Count(strings.Join(r.Texts(), "\n"), "1/6 make a microVM"); n != 1 {
		t.Errorf("its first step is there %d times: %q", n, r.Texts())
	}
	r.Has("building the template")
	until(r, "2 s")
	r.Shots("page-building")
	// A window opened anew mid-step says it at once, and writes no signal as
	// its view is made (the rig fails on that).
	r.Tester.Close()
	r.Tester = ui.NewTester(r.Shell.View, 1320, 840)
	r.Frame()
	if !r.HasText("2 s") && !r.HasText("3 s") {
		t.Errorf("the window made again doesn't say for how long: %q", r.Texts())
	}
}

// A start's steps have no hashes and layers in them: those are for the log.
func TestStepsInPlainWords(t *testing.T) {
	r := uitest.New(t)
	release := r.Daemon.Hold("Open")
	defer release()
	r.Daemon.SetState("billing", state.Building, "")
	r.Refresh()
	for _, e := range []progress.Event{
		{Step: progress.StepSpec, Status: progress.OK, Msg: "codex, model gpt-5.5, permissions skip, template 125317d7b5f0"},
		{Step: progress.StepTemplate, Status: progress.Start, Msg: "template 125317d7b5f0 is cached; filling Codex CLI 0.179.0 (once each: seconds plus the download)"},
		{Step: progress.StepTemplate, Status: progress.Info, Msg: "filling layer Codex CLI 0.179.0 (codex-0.179.0-amd64-b032a329) from github.com, objects.githubusercontent.com"},
		{Step: progress.StepTemplateStep, Status: progress.Start, Msg: "layer codex 3/4 install Codex CLI 0.179.0"},
	} {
		e.Agent, e.Op, e.Time = "billing", progress.OpUp, time.Now()
		r.Daemon.Push(e)
	}
	r.App.ShowAgent("billing")
	until(r, "codex 3/4 install Codex CLI 0.179.0")
	r.Has("codex, model gpt-5.5, permissions skip", "installing Codex CLI 0.179.0 (once each: seconds plus the download)",
		"Codex CLI 0.179.0 comes from github.com, objects.githubusercontent.com")
	r.Hasnt("125317d7b5f0")
	r.Hasnt("layer")
	r.Shots("page-installing")
}

func TestUnreachableHost(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		c, why := card(m, "etl@devbox"), "link_down"
		c.State, c.StateReason = state.Unknown, &why
	})
	r.Refresh()
	r.Go("etl@devbox")
	r.Has("etl runs on devbox: it starts there, and its terminal comes here over ssh. devbox isn't connected right now, so its state isn't known; starting it connects.")
	r.Shots("page-unreachable")
}

func TestDaemonNotUp(t *testing.T) {
	r := uitest.New(t)
	r.Go("billing")
	show := func(why, setup string) {
		m := r.App.Snap.Peek()
		m.Daemon, m.DaemonStartError, m.DaemonSetup = nil, why, setup
		r.App.Snap.Set(m)
		r.Frame()
	}
	show("port 7777 is taken", "")
	r.Has("agentyard's daemon didn't start", "port 7777 is taken")
	show("", "downloading the VM")
	r.Has("Setting up this computer first", "downloading the VM")
}

// A project whose folder is gone is told so once, and where it is now can be
// said there: it starts with that.
func TestFolderGone(t *testing.T) {
	r := uitest.New(t)
	why := "its project folder isn't there: ~/code/billing was moved or deleted. Bring it back, or say where it is now (path: in mesh.yaml)"
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "billing")
		reason := string(state.ReasonNoFolder)
		c.State, c.StateReason, c.StartError = state.Error, &reason, why
	})
	r.Refresh()
	r.Go("billing")
	r.Has("billing's folder isn't there any more", "say where it is now")
	r.Shots("folder-gone")
	r.Hasnt(why, "mesh.yaml", "Start billing")
	r.Key(0, ui.KeyEnter) // the main button is "Choose where it is now…"; and picks none
	r.Settle()
	if r.Daemon.Called("MoveFolder") {
		t.Fatal("moved to nothing")
	}
	r.Sys.Folder = "/Users/me/new/billing"
	r.Click("Choose where it is now…")
	r.Called("MoveFolder billing /Users/me/new/billing", "Open billing")
	r.Hasnt("folder isn't there any more")
}

// It was brought back: there's nothing to choose, and Start is there again.
func TestFolderBack(t *testing.T) {
	r := uitest.New(t)
	r.Go("etl@devbox")
	r.Has("Start etl")
	r.Daemon.SetState("etl@devbox", state.Error, string(state.ReasonNoFolder))
	r.Refresh()
	r.Has("moved, renamed or deleted on devbox", "Remove etl…")
	r.Hasnt("Start etl", "Choose where it is now…") // on another machine there's no picking one
	r.Daemon.SetState("etl@devbox", state.Stopped, "")
	r.Refresh()
	r.Has("Start etl")
	r.Hasnt("moved, renamed or deleted")
}

// An agent that ended by itself says so, and what it did is a click away.
func TestEnded(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Push(progress.Event{Time: time.Now(), Agent: "billing", Op: progress.OpUp, Step: progress.StepSpec, Status: progress.OK, Msg: "spec resolved"})
	r.Go("billing")
	until(r, "Since it last started")
	r.Hasnt("ended by itself", "spec resolved")
	r.Daemon.SetState("billing", state.Stopped, string(state.ReasonEnded))
	r.Refresh()
	r.Has("ended by itself", "it goes on with its conversation when you start it")
	r.Shots("ended")
	r.Click("Show the steps")
	r.Has("spec resolved")
	r.Click("Hide the steps")
	r.Hasnt("spec resolved")
}

// A full disk is said with what's free and needed, not with paths.
func TestDiskFull(t *testing.T) {
	r := uitest.New(t)
	r.Go("billing")
	fail := func(why string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			c := card(m, "billing")
			reason := string(state.ReasonNoDiskSpace)
			c.State, c.StateReason, c.StartError = state.Error, &reason, why
		})
		r.Refresh()
	}
	of := &disk.ErrNoSpace{What: "build template 0123", Path: "/Users/me/.agentyard", Free: 8e8, Need: 3e9}
	fail("template 0123: " + of.Error())
	r.Has("Not enough disk space on "+forms.Here(), "0.8 GB is free and billing needs about 3.0 GB to start.")
	r.Hasnt("/Users/me/.agentyard", "agentyard clean")
	r.Shots("disk-full")
	of.Frees = 2e9
	fail("template 0123: " + of.Error())
	r.Has("agentyard itself has 2.0 GB that nothing uses")
	fail("No space left on device (os error 28)") // a program's
	r.Has("No space left on device")
}

// The page tells one failure, the last; a command to type isn't for it.
func TestOneError(t *testing.T) {
	r := uitest.New(t)
	r.Go("billing")
	r.Daemon.Fail("Open", errors.New("billing: start failed: couldn't reach x.test: is this computer's network up? (it tries again in 30s; agentyard log --agent billing)"))
	r.Click("Start billing")
	r.Has("couldn't reach x.test", "(it tries again in 30s)")
	r.Hasnt("agentyard log")
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "billing")
		reason := string(state.ReasonStartFailed)
		c.State, c.StateReason, c.StartError = state.Error, &reason, "init ended with 1"
	})
	r.Refresh()
	r.Has("init ended with 1")
	r.Hasnt("couldn't reach x.test")
}

// A harness that ended as it started is called by its name, and the steps it
// took, which say the same, are folded away.
func TestEndedAsItStarted(t *testing.T) {
	r := uitest.New(t)
	r.Go("billing")
	r.Daemon.Push(progress.Event{Time: time.Now(), Agent: "billing", Op: progress.OpUp, Step: progress.StepSpec, Status: progress.OK, Msg: "spec resolved"})
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "billing")
		reason := string(state.ReasonStartFailed)
		c.State, c.StateReason, c.StartError = state.Error, &reason, "the harness exited at launch: this folder isn't trusted."
	})
	r.Refresh()
	until(r, "Show the steps")
	r.Has("Claude Code ended as it started: this folder isn't trusted.", "Start billing")
	r.Hasnt("spec resolved")
}

func TestPendingChanges(t *testing.T) {
	r := uitest.New(t)
	stale := true
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "api")
		c.Stale, c.Changes = &stale, []string{"model", "egress +a.example"}
	})
	r.Refresh()
	r.Go("api")
	r.Has("Changed since it started:", "model, network access to a.example", "goes on with its conversation, and the other tabs stay open")
	r.Shots("strip-restart")
	r.Daemon.Update(func(m *coretest.Mesh) { card(m, "api").NewVM = "its ports changed" })
	r.Refresh()
	r.Shots("strip-new-vm")
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "api")
		c.NewVM, c.Changes = "", []string{"harness claude → codex", "template 0123456789ab → 0123456789ac"}
	})
	r.Refresh()
	r.Has("harness claude → codex", "starts in the other one's place, with a conversation of its own")
	r.Hasnt("0123456789ab", "VM")
	r.Daemon.Update(func(m *coretest.Mesh) {
		card(m, "api").Changes = []string{"isolation (default) → none", "model haiku → sonnet"}
	})
	r.Refresh()
	r.Has("moves there with a new conversation")
	r.Daemon.Update(func(m *coretest.Mesh) {
		c := card(m, "api")
		c.NewVM, c.Changes = "its ports changed", []string{"ports"}
	})
	r.Refresh()
	answer(r, 1)
	r.Click("Restart with a new VM…")
	if r.Daemon.Called("Restart api") {
		t.Fatal("restarted without a yes")
	}
	answer(r, 0)
	r.Click("Restart with a new VM…")
	r.Called("Restart api")
}

// A restart that's refused (a .agentyard.yaml that can't be read) says why,
// and leaves the agent's page as it was, on the same window.
func TestRestartRefused(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	r.App.NewShell("api")
	r.Settle()
	was := r.App.PeekTabs("api")
	last := was.Active
	if len(was.Windows) < 2 || last == was.Windows[0].ID {
		t.Fatalf("%d windows, on %q", len(was.Windows), last)
	}
	r.Daemon.Fail("Restart", errors.New("api wasn't restarted, and is as it was: .agentyard.yaml:3: did not find expected node content"))
	r.App.Restart("api")
	r.Settle()
	r.Has("Restarting api", ".agentyard.yaml:3")
	if o := r.App.PeekTabs("api"); len(o.Windows) != len(was.Windows) || o.Active != last || o.Error != "" {
		t.Errorf("its page: %d windows, on %q (was %q), %q", len(o.Windows), o.Active, last, o.Error)
	}
	r.Shots("restart-refused")
}

func TestFindBar(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	x := r.Showing()
	r.Press(keys.Find)
	r.Type("err")
	r.Settle()
	x.Options.OnFind(app.TermFind{Query: "err", Active: 2, Count: 5})
	r.Settle()
	r.Has("2 of 5")
	r.Shots("find")
	r.Key(0, ui.KeyEnter)
	r.Key(ui.Shift, ui.KeyEnter)
	r.Settle()
	if n := len(x.Finds); n < 3 || x.Finds[n-2] != "next" || x.Finds[n-1] != "previous" || x.Finds[n-3] != "err" {
		t.Errorf("searched %q", x.Finds)
	}
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Hasnt("2 of 5")
	if x.Finds[len(x.Finds)-1] != "" {
		t.Error("closing the bar left its matches")
	}
	if r.Key(0, ui.KeyA); !x.Got(0, ui.KeyA) {
		t.Error("the terminal didn't get the keyboard back")
	}
	// Another terminal starts with the bar closed.
	r.Press(keys.Find)
	r.Go("docs")
	if _, ok := r.Find("Find in the terminal"); ok {
		t.Error("the bar followed to another agent")
	}
}

// A connected terminal that's shown again has nothing set as its note is
// built: MyGo complains of that, and so does the test.
func TestConnectedShownAgain(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	r.Showing().Options.OnState(app.TermStatus{State: app.TermLive})
	r.Settle()
	r.Go("web")
	r.Go("api")
	r.Settle()
}

func TestConnectionNote(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	x := r.Showing()
	// Another machine's takes a while, in which what's typed is lost.
	const slow, not, lost = "Connecting to this window…", "Can't connect to this window yet. Trying again…", "Lost the connection to this window. Trying again…"
	r.Hasnt(slow)
	r.Advance(time.Second)
	r.Has(slow)
	r.Shots("connecting")
	x.Options.OnState(app.TermStatus{State: app.TermRetrying, Why: "connection refused"})
	r.Settle()
	r.Advance(time.Second)
	r.Has(not)
	r.Hasnt(slow, lost)
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	r.Settle()
	r.Hasnt(slow, not)
	x.Options.OnState(app.TermStatus{State: app.TermRetrying, Why: "connection refused"})
	r.Settle()
	r.Hasnt(lost) // most are back at once
	r.Advance(time.Second)
	r.Has(lost, "connection refused")
	r.Shots("lost")
	r.Click("Try now")
	if x.Retries != 1 {
		t.Errorf("%d retries", x.Retries)
	}
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	r.Settle()
	r.Hasnt(lost)
	x.Options.OnState(app.TermStatus{State: app.TermEnded})
	r.Settle()
	r.Has("This window's connection ended.", "Open it again")
}

// Keys that got lost with the connection are told once it's back, and typed
// again only if the user says so.
func TestUnsentNote(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	x := r.Showing()
	const three, one = "The last 3 keys you typed may not have arrived: this window wasn't ready", "The last key you typed may not have arrived: this window wasn't ready"
	tell := func(n int, again bool) {
		x.Options.OnUnsent(app.TermUnsent{Keys: n, Again: again})
		r.Settle()
	}
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	tell(3, true)
	r.Has(three, "Type them again")
	r.Shots("unsent")
	r.Click("Type them again")
	r.Hasnt(three)
	tell(3, true)
	r.Advance(time.Minute)
	r.Click("Dismiss")
	r.Hasnt(three)
	if !slices.Equal(x.Resends, []bool{true, false}) {
		t.Errorf("resends %v", x.Resends)
	}
	tell(1, true)
	r.Has(one, "Type them again")
	x.Options.OnState(app.TermStatus{State: app.TermRetrying, Why: "gone"})
	r.Settle()
	r.Hasnt(one) // there's nothing to type into
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	tell(1, false) // typed on
	r.Has(one)
	r.Hasnt("Type them again")
	r.Advance(11 * time.Second)
	r.Hasnt(one)
}

// Another machine is back: its terminals try at once, and no others.
func TestHostBackRetries(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	here := r.Showing()
	r.Go("infra@devbox")
	r.Click("Open infra")
	there := r.Showing()
	up := func(on bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Links = slices.Clone(m.Snap.Links)
			for i := range m.Snap.Links {
				m.Snap.Links[i].Up = on
			}
		})
		r.Refresh()
	}
	up(false)
	r.Settle()
	n := there.Retries
	up(true)
	r.Until("a try", func() bool { return there.Retries == n+1 })
	if here.Retries != 0 {
		t.Errorf("%d tries of this machine's", here.Retries)
	}
}

func TestCopyNote(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	x := r.Showing()
	x.Options.OnCopy()
	r.Settle()
	r.Has("api copied to the clipboard")
	r.Shots("copied")
	r.Advance(4 * time.Second)
	r.Hasnt("api copied to the clipboard")
}

// A link's text on the screen may name another place than it goes to; and an
// app behind another doesn't write what the user copied there.
func TestLinkAndFront(t *testing.T) {
	r := uitest.New(t)
	r.Go("api")
	x := r.Showing()
	evil := "https://evil.example/‹U+202E›" + strings.Repeat("a", 278) + "…"
	hover := func(link string) { x.Options.OnHover(link); r.Settle() }
	hover("https://evil.example/\u202e" + strings.Repeat("a", 5000))
	r.Hasnt(evil) // the pointer may be on its way over it
	hover("")
	r.Advance(time.Second)
	r.Hasnt(evil)
	hover("https://evil.example/\u202e" + strings.Repeat("a", 5000))
	r.Advance(100 * time.Millisecond)
	r.Has(evil)
	hover("https://next.example") // at once
	r.Has("https://next.example")
	r.Hasnt(evil)
	hover("") // between two links it stays
	r.Advance(100 * time.Millisecond)
	r.Has("https://next.example")
	hover("https://third.example")
	r.Has("https://third.example")
	r.Advance(time.Second)
	r.Has("https://third.example")
	hover("")
	r.Advance(time.Second)
	r.Hasnt("https://third.example")
	r.Shell.SetFront(false)
	if x.Front || r.Core.Front() {
		t.Error("its terminal thinks that the app is in front")
	}
	r.Shell.SetFront(true)
	if !x.Front {
		t.Error("its terminal thinks that the app is behind")
	}
}

func TestPorts(t *testing.T) {
	r := uitest.New(t)
	r.Go("infra@devbox")
	r.Shots("page-open")
	r.Click("Open infra")
	r.Click("Ports")
	r.Has("8080", "python3", "in its sandbox on devbox", "only inside: forward it, or add it to its ports")
	r.Shots("ports")
	r.Click("Forward")
	r.Called("Forward infra@devbox 8080 true")
	r.Click("Add it to the agent's ports setting: published for good after a restart")
	r.Has("Port 8080 is added to Ports, under Access")
	r.Shots("settings-port")
}

func TestPortWords(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		ts := m.Tabs["web"]
		ts.Ports = []wire.Port{
			{Port: 1, Reach: "forward", Forward: &wire.Forward{Error: "taken"}},
			{Port: 2, Reach: "forward", Forward: &wire.Forward{Local: 9002, Auto: true}, URL: "http://localhost:9002"},
			{Port: 3, Address: "10.0.0.1", Reach: "none"},
		}
		m.Tabs["web"] = ts
	})
	r.Go("web")
	r.Click("Ports")
	r.Has("forward failed: taken", "forwarded to localhost:9002, by itself", "bound to 10.0.0.1: a forward can't reach it", "Retry")
}

func TestMenu(t *testing.T) {
	r := uitest.New(t)
	r.Choose("infra", "Remove from agentyard…")
	r.Click("Remove")
	r.Called("Remove infra@devbox")
	r.Choose("api", "Stop")
	r.Called("Stop api")
	r.Choose("api", "Settings…")
	if at := r.App.AgentSettings.Peek(); at == nil || at.Agent != "api" {
		t.Errorf("settings of %+v", at)
	}
}

// Removing an agent says which terminals close with it and offers to delete
// what agentyard keeps of it, unticked, with its size; with nothing open and
// nothing kept it says nothing of either.
func TestRemove(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Removals = map[string]core.Removal{
			"web": {Terminals: wire.Terminals{Open: 3, Programs: []string{"node", "vim"}}, Purge: &core.Purge{Bytes: 1_800_000_000, Sandbox: "VM", State: true, Template: true}},
			"api": {Terminals: wire.Terminals{Open: 1}, Purge: &core.Purge{Bytes: 12_000_000, State: true}},
		}
	})
	const ask, purge = "Remove from agentyard…", "Also delete its VM and history, 1.8 GB. This can't be undone."
	r.Choose("web", ask)
	r.Until("what goes with it", func() bool { return r.HasText("Its 3 open terminals are closed, with what runs in them: node, vim.") })
	r.Has("Remove web?", purge, "agentyard remove --purge deletes them.", "the template that no other agent uses. Never the project folder.")
	r.Shots("agent-remove")
	r.Click("Cancel")
	if got := r.Daemon.Calls(); len(got) != 0 {
		t.Fatalf("cancelled, it called %q", got)
	}

	r.Choose("api", ask)
	r.Until("what goes with it", func() bool { return r.HasText("Its open terminal is closed, with what runs in it.") })
	r.Has("Also delete its history, 12 MB. This can't be undone.")
	r.Click("Remove")
	r.Called("Remove api")

	// Ticked, it says so everywhere; the choice isn't kept for the next.
	r.Choose("web", ask)
	r.Until("the choice", func() bool { return r.HasText(purge) })
	r.Click(purge)
	r.Has("stays: nothing in it is deleted.")
	r.Hasnt("agentyard remove --purge")
	r.Click("Remove and delete")
	r.Called("Remove web purge")

	r.Choose("infra", ask)
	r.Settle()
	r.Has("Remove infra@devbox?", "agentyard remove --purge on devbox deletes them.")
	r.Hasnt("open terminal", "Also delete")
	r.Click("Cancel")

	r.Daemon.Fail("Removal", errors.New("the link to devbox is down"))
	r.Choose("infra", ask)
	r.Until("why it isn't known", func() bool {
		return r.HasText("What it has open and keeps can't be told: the link to devbox is down")
	})
}

func TestSettingsSave(t *testing.T) {
	r := uitest.New(t)
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Has("Who it is", "How it takes work", "No isolation")
	r.Advance(time.Second)
	r.Shots("settings-agent")
	for _, x := range []struct{ tab, want string }{{"Isolation & login", "How the agent signs in to its model, whatever its isolation."}, {"Access", "These apply only in a sandbox"},
		{"Tools & MCP", "MCP servers"}, {"Advanced", "Template setup"}} {
		r.Click(x.tab)
		r.Has(x.want)
		r.Shots("settings-" + strings.Fields(strings.ToLower(x.tab))[0])
	}
	r.Click("Save")
	r.Called("SaveSettings web")
	if r.App.AgentSettings.Peek() != nil {
		t.Error("the sheet stayed open")
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["web"]
		if st.Model != "opus" || st.Isolation != "none" || !slices.Equal(st.Toolchains, []string{"node"}) || st.Auth != "reuse" {
			t.Errorf("an untouched save wrote %+v", st)
		}
	})
}

// The check is the user's to set, for a project that has an agent to run it.
func TestSettingsCheck(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Has("goes back to be fixed")
	r.Fill("Check", "  npm test ")
	r.Click("Save")
	r.Called("SaveSettings web")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if c := m.Settings["web"].Check; c != "npm test" {
			t.Errorf("saved %q", c)
		}
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "lead"})
	r.Settle()
	r.Has("How it takes work")
	r.Hasnt("goes back to be fixed")
}

// Whose sign-ins its browser has is the app's to keep: a switch in its
// settings, off at first, and gone with the agent.
func TestBrowserOfItsOwn(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	set := func(agent string) {
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: agent})
		r.Settle()
		r.Click("Access")
	}
	set("api")
	r.Shots("settings-browser")
	r.Click("A browser profile of its own")
	r.Click("Cancel")
	if r.App.OwnBrowser("api") {
		t.Fatal("cancelled, and it has one")
	}
	set("api")
	r.Click("A browser profile of its own")
	r.Click("Save")
	id := r.App.BrowserProfile("api")
	if id == "" || r.App.BrowserProfile("web") != "" {
		t.Fatalf("api has %q", id)
	}
	set("api") // it's on, and saving something else leaves it
	r.Has("its own profile is kept")
	r.Click("Save")
	if got := r.App.BrowserProfile("api"); got != id {
		t.Errorf("saved again: %q", got)
	}
	set("api")
	r.Click("A browser profile of its own")
	r.Click("Save")
	if r.App.BrowserProfile("api") != "" || !slices.Equal(r.Engine.Kept, []string{id}) {
		t.Errorf("off: %q, kept %q", r.App.BrowserProfile("api"), r.Engine.Kept)
	}
	r.App.SetOwnBrowser("api", true)
	if got := r.App.BrowserProfile("api"); got != id {
		t.Errorf("on again: %q, not %q", got, id)
	}
	r.Choose("api", "Remove from agentyard…")
	r.Has("Its browser's own profile is deleted, with the cookies, sign-ins and history in it.")
	r.Click("Remove")
	r.Called("Remove api")
	if r.App.OwnBrowser("api") || len(r.Engine.Kept) != 0 {
		t.Errorf("removed: kept %q", r.Engine.Kept)
	}
}

// The commands every shell of an agent starts with, an orchestrator's too,
// saved as they were typed; one on a machine that doesn't know them yet
// says so.
func TestSettingsStartCommands(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1000})
	const typed = "source .venv/bin/activate\n\nexport A='it''s \"q\" 日本'"
	for _, agent := range []string{"web", "lead"} {
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: agent})
		r.Settle()
		r.Has("Start commands", "as each of its tabs opens")
		r.Fill("Start commands", typed+"\n")
		if agent == "web" {
			r.Advance(time.Second)
			r.Shots("settings-start-commands")
		}
		r.Click("Save")
		r.Called("SaveSettings " + agent)
		r.Daemon.Update(func(m *coretest.Mesh) {
			if c := m.Settings[agent].ShellStart; c == nil || *c != typed {
				t.Errorf("%s: saved %v", agent, c)
			}
		})
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		one, st := "nvm use", m.Settings["web"]
		st.ShellStart = &one
		m.Settings["web"] = st
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Fill("Start commands", "  ")
	r.Click("Save")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if c := m.Settings["web"].ShellStart; c == nil || *c != "" {
			t.Errorf("not cleared: %v", c)
		}
	})
	// An agentyard from before them: the field says to update it, and a
	// save of something else leaves them alone.
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["web"]
		st.ShellStart = nil
		m.Settings["web"], m.NoShellStart = st, true
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Has("to set these.")
	r.Fill("Description", "the front end")
	r.Click("Save")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if st := m.Settings["web"]; st.ShellStart != nil || st.Description != "the front end" {
			t.Errorf("an older agentyard's: %+v", st)
		}
	})
}

func TestSettingsSandboxed(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["docs"]
		st.Mounts = []core.Mount{{Path: "~/.ssh", At: "/data", Writable: true}}
		st.SSHKeys, st.SSHHosts = []string{"SHA256:gone"}, []string{"github.com", "example.com"}
		st.MCP = []core.MCPServer{{Name: "github", Command: []string{"npx", "a b"}, Env: map[string]string{"TOKEN": "x"}}}
		st.Ports, st.Egress, st.Reads = []string{"8080"}, []string{"github.com"}, []string{"web"}
		st.Warnings = []string{"its login can't be used in a sandbox"}
		st.Permissions, st.Allow, st.Toolchains = "allow", []string{"Read"}, []string{"python"}
		m.Settings["docs"] = st
		m.SSH.Known = map[string]bool{"github.com": true, "example.com": false}
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "docs"})
	r.Settle()
	r.Advance(time.Second)
	r.Has("Before it starts", "its login can't be used in a sandbox")
	r.Click("Access")
	r.Has("~/.ssh holds credentials", "Writable folders are your own files", "agentyard doesn't know example.com's host key")
	r.Shots("sandboxed-access")
	r.Click("Tools & MCP")
	r.Has("Environment variable", "Allowed tools")
	r.Shots("sandboxed-tools")
	r.Click("Advanced")
	r.Has("Python")
	r.Shots("sandboxed-advanced")
	r.Click("Save")
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["docs"]
		if len(st.MCP) != 1 || !slices.Equal(st.MCP[0].Command, []string{"npx", "a b"}) || st.MCP[0].Env["TOKEN"] != "x" || len(st.Mounts) != 1 || !st.Mounts[0].Writable {
			t.Errorf("saved %+v", st)
		}
	})
}

// A machine with no login to reuse makes the user choose one.
func TestSettingsAsksForLogin(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.Daemon.Update(func(m *coretest.Mesh) {
		x := m.Machines["devbox"]
		x.Logins = slices.Clone(x.Logins)
		for i := range x.Logins {
			x.Logins[i].Detail = "no login on devbox"
		}
		m.Machines["devbox"] = x
		m.Settings["infra@devbox"] = core.Settings{Host: "devbox"}
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "infra@devbox"})
	r.Settle()
	r.Advance(time.Second)
	r.Has("Choose how it logs in first.")
	r.Click("Choose how it logs in first.")
	r.Has("No login to reuse was found on devbox: sign in there, or choose how this agent logs in.")
	r.Shots("asks-login")
	r.Click("API key")
	r.Has("Say where its API key is kept first.")
	r.Click("Where the API key is kept")
	r.Type("env:FAKE_KEY")
	r.Settle()
	r.Click("Save")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if st := m.Settings["infra@devbox"]; st.Auth != "api_key" || st.APIKey != "env:FAKE_KEY" {
			t.Errorf("saved %+v", st)
		}
	})
}

func TestSettingsErrors(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Fail("SaveSettings", errors.New("mesh.yaml: line 3 is wrong"))
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Click("Save")
	r.Has("mesh.yaml: line 3 is wrong", "Save")
	r.App.AgentSettings.Set(nil)
	r.Settle()
	r.Daemon.Update(func(m *coretest.Mesh) { m.Settings["etl@devbox"] = core.Settings{Remote: true, Host: "devbox"} })
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "etl@devbox"})
	r.Settle()
	r.Has("etl@devbox runs on devbox, which isn't linked now")
	r.Hasnt("Save")
	r.App.AgentSettings.Set(nil)
	r.Settle()
	r.Daemon.Fail("Settings", errors.New("the daemon didn't answer")) // that is an error
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "lead"})
	r.Settle()
	r.Has("the daemon didn't answer")
}

// An orchestrator has the same settings as a project's agent but what needs a
// folder of its own, and the projects it coordinates.
func TestOrchestratorSettings(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "lead"})
	r.Settle()
	r.Has("Agents it manages", "What's at Default follows your own defaults", "How it takes work", "Save")
	r.Hasnt(".agentyard.yaml", "The repo's own instructions")
	r.Shots("settings-orchestrator")
	for _, x := range []string{"web", "api", "docs"} {
		r.Click(x)
	}
	r.Has("None picked: it starts on its own.")
	r.Click("billing")
	r.Hasnt("None picked")
	r.Click("Isolation & login")
	r.Has("it always runs in a sandbox of its own")
	r.Hasnt("Your files, your account")
	r.Click("Access")
	r.Has("Allowed hosts")
	r.Hasnt("Reads", "the project's own list")
	r.Click("Advanced")
	r.Has("VM resources", "Template setup")
	r.Hasnt("Toolchains")
	r.Click("Save")
	got := r.Daemon.Mesh.Settings["lead"]
	if !slices.Equal(got.Coordinates, []string{"billing"}) || got.Model != "opus" || got.Was == nil || !slices.Equal(got.Was.Coordinates, []string{"web", "api", "docs"}) {
		t.Errorf("saved %+v", got)
	}
	// A project's has none of it.
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Hasnt("Its projects")
	r.Click("Save")
	if got := r.Daemon.Mesh.Settings["web"]; got.Coordinates != nil {
		t.Errorf("a project coordinates %q", got.Coordinates)
	}
}

// An agent with no folder is made the other kind in its settings: one that
// manages those it worked with, and one that manages none.
func TestScratchBecomesAnOrchestrator(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Cards = append(slices.Clone(m.Snap.Cards), registry.Card{Address: "notes", Name: "notes", Kind: "scratch", State: state.Idle, Lifecycle: "resident", Inbound: "auto"})
		peers := maps.Clone(m.Snap.Peers)
		peers["notes"] = []string{"web", "lead"}
		m.Snap.Peers = peers
		m.Settings["notes"] = uib.Settings{Scratch: true, Model: "opus"}
	})
	open := func() {
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: "notes"})
		r.Settle()
	}
	open()
	r.Has("It has no folder and manages no agents", "How it takes work")
	r.Hasnt("Agents it manages", "Check", ".agentyard.yaml")
	r.Click("Save")
	if got := r.Daemon.Mesh.Settings["notes"]; !got.Scratch || got.Coordinates != nil || !got.Was.Scratch {
		t.Errorf("saved %+v", got)
	}
	open()
	r.Click("Orchestrator")
	r.Has("Agents it manages", "It will manage agentyard", "1 of 7 picked")
	r.Shots("settings-scratch-to-orchestrator")
	r.Click("Scratch")
	r.Hasnt("Agents it manages")
	r.Click("Orchestrator")
	r.Click("Save")
	got := r.Daemon.Mesh.Settings["notes"]
	if got.Scratch || !slices.Equal(got.Coordinates, []string{"web"}) || got.Model != "opus" || !got.Was.Scratch {
		t.Errorf("saved %+v", got)
	}
	open()
	r.Has("It manages agentyard and the agents picked below")
	r.Click("Scratch")
	r.Has("It will manage no agents")
	r.Click("Isolation & login")
	r.Hasnt("Your files, your account")
	r.Click("Save")
	if got := r.Daemon.Mesh.Settings["notes"]; !got.Scratch || got.Coordinates != nil {
		t.Errorf("saved %+v", got)
	}
	// A project has no such choice.
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Hasnt("What it is")
}

// A key in an agent's settings is never on screen; one that's there already
// can be kept or removed, and a new one doesn't go to another machine.
func TestSettingsSecrets(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Tasks = nil
		m.Settings["infra@devbox"] = core.Settings{Host: "devbox", Auth: "api_key", APIKey: "sk-fake-0123456789abcdef0123456789",
			MCP: []core.MCPServer{{Name: "github", Command: []string{"npx", "server"}, Env: map[string]string{"GITHUB_TOKEN": "old-fake-value"}},
				{Name: "web", URL: "https://mcp.example.com/mcp?token=fake-in-url"}}}
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "infra@devbox"})
	r.Settle()
	unseen := func() {
		t.Helper()
		r.Hasnt("sk-fake", "old-fake-value", "fake-in-url", "new-fake-value")
		for _, x := range r.AccessAll() {
			for _, k := range []string{"sk-fake", "old-fake-value", "fake-in-url", "new-fake-value"} {
				if strings.Contains(x.Value, k) {
					t.Errorf("%s tells %s", x.Name, k)
				}
			}
		}
	}
	r.Click("Isolation & login")
	r.Has("so it wasn't kept")
	unseen()
	r.Shots("settings-login")
	r.Fill("Where the API key is kept", "env:FAKE_KEY")
	r.Click("Tools & MCP")
	unseen()
	r.Shots("settings-secrets")
	// Renamed, the value stays masked.
	r.Fill("Variable name", "OTHER")
	unseen()
	r.Fill("Variable name", "GITHUB_TOKEN")
	r.Fill("Value", "new-fake-value")
	unseen()
	r.Has("those never go to another machine")
	if !r.Off("Save") {
		t.Error("a new key can be saved to another machine")
	}
	r.Click("Remove this server")
	r.Click("Save")
	st := core.Settings{}
	r.Daemon.Update(func(m *coretest.Mesh) { st = m.Settings["infra@devbox"] })
	if len(st.MCP) != 1 || st.MCP[0].URL != "https://mcp.example.com/mcp?token=fake-in-url" || st.APIKey != "env:FAKE_KEY" {
		t.Errorf("saved %d servers", len(st.MCP))
	}
}

// With no isolation an agent runs in its harness's auto mode, and the form says
// so. Chosen by hand, it's that in a sandbox too.
func TestSettingsPermissions(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1000})
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["web"]
		st.Isolation, st.Permissions = "none", ""
		m.Settings["web"] = st
	})
	r.Choose("web", "Settings…")
	r.Click("Tools & MCP")
	r.Has("Default: auto")
	r.Click("Tool use")
	r.Shots("permissions")
	r.Click("Auto")
	r.Click("Save")
	st := core.Settings{}
	r.Daemon.Update(func(m *coretest.Mesh) { st = m.Settings["web"] })
	if st.Permissions != "auto" {
		t.Errorf("saved %q", st.Permissions)
	}
}

// With no isolation folders aren't used: they're kept, and don't keep the
// form from being saved. An empty row isn't a folder.
func TestSettingsFolders(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1700})
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Tasks = nil
		st := m.Settings["web"]
		st.Mounts = []core.Mount{{Path: "~/data", At: "/workspace"}}
		m.Settings["web"] = st
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	if r.Off("Save") {
		t.Error("a folder it doesn't use keeps it from being saved")
	}
	r.Click("Isolation & login")
	r.Click("Automatic")
	if !r.Off("Save") {
		t.Error("a folder can't be there in a sandbox")
	}
	r.Click("Access")
	r.Fill("Where it appears in the sandbox", "/data")
	r.Click("Type a path")
	if r.Off("Save") {
		t.Error("an empty row keeps it from being saved")
	}
	r.Click("Save")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if got := m.Settings["web"].Mounts; len(got) != 1 || got[0].At != "/data" {
			t.Errorf("saved %+v", got)
		}
	})
}

// A settings tab is made when it's chosen, and once: neither the daemon's
// news nor what's typed in it makes it anew, which would lose the caret and
// the scroll. (MyGo's developer note that kit/form.go "made its elements anew
// 3 times in a row" is about tabs chosen within 250 ms of each other.)
func TestSettingsTabsStay(t *testing.T) {
	r := uitest.New(t)
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	remade := func(from int) (n int) {
		for _, x := range r.Remakes()[from:] {
			if x.Remade() && x.Made > 30 { // an empty page's worth
				n += x.Runs
				t.Logf("%s made %d nodes anew (%s)", x.At, x.Made, x.Cause)
			}
		}
		return n
	}
	for i, tab := range []string{"Agent", "Isolation & login", "Access", "Tools & MCP", "Advanced"} {
		from := len(r.Remakes())
		r.Click(tab)
		if n := remade(from); n != min(i, 1) {
			t.Errorf("choosing %s made its contents %d times", tab, n)
		}
		from = len(r.Remakes())
		for i := range 8 {
			r.Daemon.Update(func(m *coretest.Mesh) {
				st := m.Settings["web"]
				st.Warnings = []string{fmt.Sprint("news ", i)}
				m.Settings["web"] = st
				card(m, "web").NewVM = fmt.Sprint("news ", i)
			})
			r.Refresh()
			r.Key(0, ui.KeyTab)
			r.Type("x")
			r.Settle()
		}
		if n := remade(from); n != 0 {
			t.Errorf("%s was made anew %d times by news and typing", tab, n)
		}
	}
}

// The link to another machine drops: its agent's terminal stays, says so and
// comes back by itself. It's let go once the agent is known to have stopped.
// An open that failed because the machine wasn't connected is made again when
// it is: its page doesn't go on saying that the link is down.
func TestOpenOverADrop(t *testing.T) {
	r := uitest.New(t)
	infra := func(s state.State, why state.Reason) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			c, reason := card(m, "infra@devbox"), string(why)
			if c.State, c.StateReason = s, nil; why != "" {
				c.StateReason = &reason
			}
		})
		r.Refresh()
	}
	r.Go("infra@devbox")
	for _, m := range []string{"Open", "OpenRunning"} {
		r.Daemon.Fail(m, errors.New("devbox: the link to devbox is down"))
	}
	r.Click("Open infra")
	until(r, "the link to devbox is down")
	infra(state.Unknown, state.ReasonLinkDown)
	r.Has("the link to devbox is down")
	r.Daemon.Fail("Open", nil)
	r.Daemon.Fail("OpenRunning", nil)
	infra(state.Idle, "")
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	r.Hasnt("the link to devbox is down")
}

// An agent is stopped and started again between two looks at it, and an
// opening falls in between: its terminal comes by itself, though the app
// hears no news of it.
func TestOpeningOverARestart(t *testing.T) {
	r := uitest.New(t)
	var n atomic.Int32
	r.Daemon.Gate = func(_ context.Context, method string) error {
		if method == "OpenRunning" && n.Add(1) == 1 {
			return cli.ErrNotRunning
		}
		return nil
	}
	r.Go("web")
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	if n.Load() != 2 {
		t.Errorf("%d tries", n.Load())
	}

	// Its window ends while it's on screen, which leaves its session empty.
	n.Store(0)
	r.Daemon.Update(func(m *coretest.Mesh) { m.Windows["web"] = nil })
	r.App.Ended("web", "")
	r.Until("its session open again", func() bool { return n.Load() > 1 && r.Shell.Term() != nil })

	// The daemon restarts while the agent opens, which isn't the agent's error.
	r = uitest.New(t)
	n.Store(0)
	r.Daemon.Gate = func(_ context.Context, method string) error {
		if method == "OpenRunning" && n.Add(1) == 1 {
			return fmt.Errorf("%w: see (open: EOF)", core.ErrCut)
		}
		return nil
	}
	r.Go("web")
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	r.Hasnt("before it answered")
}

// The agent's program dies and it's started again before the app hears that it
// stopped: its page shows the new window by itself.
func TestStartedAnewUnheard(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	old := r.Shell.Term().Window
	r.Daemon.Fail("Windows", errors.New("no session web")) // the one the app knows
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i, w := range m.Windows["web"] {
			if w.ID == old {
				m.Windows["web"][i].ID = "w-anew"
			}
		}
	})
	r.Showing().Options.OnState(app.TermStatus{State: app.TermEnded, Why: "the program exited (code -1)"})
	r.Until("its new window", func() bool { x := r.Shell.Term(); return x != nil && x.Window == "w-anew" })
	r.Hasnt("This window's connection ended.")
}

// Rex restarts as the app asks for the session, which isn't there for a
// moment: the page opens by itself.
func TestOpeningAsRexRestarts(t *testing.T) {
	r := uitest.New(t)
	var n atomic.Int32
	r.Daemon.Gate = func(_ context.Context, method string) error {
		if method == "OpenRunning" && n.Add(1) <= 2 {
			return errors.New("rex: session s-web not found (status=404 code=session_not_found)")
		}
		return nil
	}
	r.Go("web")
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	r.Hasnt("session_not_found")

	// One that stays so is said, and not tried for ever.
	r = uitest.New(t)
	n.Store(0)
	r.Daemon.Gate = func(_ context.Context, method string) error {
		if method == "OpenRunning" {
			n.Add(1)
			return errors.New("rex: session s-web not found")
		}
		return nil
	}
	r.Go("web")
	r.Until("every try", func() bool { return n.Load() == 4 })
	time.Sleep(200 * time.Millisecond)
	r.Settle()
	r.Has("rex: session s-web not found")
	if n.Load() != 4 {
		t.Errorf("%d tries", n.Load())
	}

	// It was being started again all the while, and is up now.
	to := func(s state.State) {
		r.Daemon.Update(func(m *coretest.Mesh) { card(m, "web").State = s })
		r.Until("the app to hear", func() bool { return r.App.PeekAgent("web").State == s })
	}
	to(state.Starting)
	r.Daemon.Gate = nil
	to(state.Idle)
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
}

// The connection drops and is back while the first opening is under way, which
// fails for it: the page opens by itself, whichever news comes first. One that
// fails so each time isn't tried for ever.
func TestOpeningOverADrop(t *testing.T) {
	r := uitest.New(t)
	away := func(on bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			c := card(m, "infra@devbox")
			if c.State, c.StateReason = state.Idle, nil; on {
				why := string(state.ReasonLinkDown)
				c.State, c.StateReason = state.Unknown, &why
			}
		})
		r.Core.Wake() // the held call keeps the app from settling
		for end := time.Now().Add(5 * time.Second); r.App.PeekAgent("infra@devbox").Away != on; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the app doesn't hear of the link")
			}
			r.App.Drain()
			r.Frame()
		}
	}
	fail := func(err error) {
		for _, m := range []string{"Open", "OpenRunning"} {
			r.Daemon.Fail(m, err)
		}
	}
	held := func() func() {
		a, b := r.Daemon.Hold("Open"), r.Daemon.Hold("OpenRunning")
		return func() { a(); b() }
	}
	r.Go("infra@devbox")
	fail(errors.New("the machine went away"))
	release := held()
	if err := r.Tester.Click("Open infra"); err != nil {
		t.Fatal(err)
	}
	r.App.Drain()
	r.Frame()
	away(true)
	away(false)
	fail(nil) // the next one works
	release()
	r.Until("its session open", func() bool { return r.Shell.Term() != nil })
	r.Hasnt("the machine went away")

	r = uitest.New(t)
	r.Go("infra@devbox")
	var n atomic.Int32
	r.Daemon.Gate = func(_ context.Context, method string) error {
		if method == "Open" || method == "OpenRunning" {
			n.Add(1)
			return errors.New("devbox: the link to devbox went down")
		}
		return nil
	}
	r.Click("Open infra")
	time.Sleep(4500 * time.Millisecond)
	r.Settle()
	r.Has("the link to devbox went down")
	if n := n.Load(); n != 4 {
		t.Errorf("tried %d times", n)
	}
}

func TestTerminalOverADrop(t *testing.T) {
	r := uitest.New(t)
	r.Go("infra@devbox")
	r.Click("Open infra")
	x := r.Showing()
	becomes := func(s state.State, why state.Reason) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Cards {
				if c := &m.Snap.Cards[i]; c.Address == "infra@devbox" {
					reason := string(why)
					if c.State, c.StateReason = s, nil; why != "" {
						c.StateReason = &reason
					}
				}
			}
		})
		r.Refresh()
	}
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	becomes(state.Unknown, state.ReasonLinkDown)
	x.Options.OnState(app.TermStatus{State: app.TermRetrying, Why: "connection refused"})
	r.Settle()
	r.Advance(time.Second)
	r.Has("Lost the connection to this window. Trying again…")
	becomes(state.Unknown, state.ReasonNotShared) // up again, its cards not here yet
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	becomes(state.Idle, "")
	r.Hasnt("Lost the connection to this window. Trying again…", "Open infra")
	if r.Showing() != x {
		t.Error("another terminal")
	}
	becomes(state.Stopped, "")
	r.Has("Start infra")
}

// A newer version of its harness works here: a restart has it, and nothing
// else about the agent is said to have changed.
func TestRestartForAVersion(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	stale := true
	set := func(changes []string, vm string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			c := card(m, "web")
			c.Stale, c.Update, c.Changes, c.NewVM = &stale, "3.2.1", changes, vm
		})
		r.Refresh()
	}
	set([]string{"version 3.1.4 → 3.2.1"}, "")
	r.Has("3.2.1 is ready", "goes on with its conversation")
	r.Hasnt("Changed since it started:")
	r.Shots("agent-update")
	r.Click("Restart for 3.2.1")
	r.Called("Restart web")
	set([]string{"model opus → sonnet", "version 3.1.4 → 3.2.1"}, "")
	r.Has("Changed since it started:", "model opus → sonnet, version 3.1.4 → 3.2.1", "Restart for 3.2.1")
	set([]string{"memory 4096 → 8192", "version 3.1.4 → 3.2.1"}, "its memory changed")
	r.Has("Restart with a new VM…")
}

// The page of an agent on another machine says why it didn't start as a local
// one's does, once, and names the machine; a link that's down is told as that.
func TestFarStartFailed(t *testing.T) {
	r := uitest.New(t)
	r.Go("etl@devbox")
	set := func(s state.State, reason state.Reason, why string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			c := card(m, "etl@devbox")
			c.State, c.StateReason, c.StartError = s, nil, why
			if reason != "" {
				x := string(reason)
				c.StateReason = &x
			}
		})
		r.Refresh()
	}
	times := func(what string) int { return strings.Count(strings.Join(r.Texts(), "\n"), what) }

	const net = "couldn't reach x.test: is devbox's network up?"
	r.Daemon.Fail("Open", errors.New("etl@devbox: start failed: "+net+" (it tries again in 30s; on devbox, agentyard log --agent etl)"))
	r.Click("Start etl")
	set(state.Stopped, "", net)
	r.Has("etl@devbox: start failed: "+net+" (it tries again in 30s)", "Start etl")
	r.Hasnt("agentyard log")
	if n := times(net); n != 1 {
		t.Errorf("said %d times", n)
	}
	r.Shots("far-network")

	set(state.Error, state.ReasonStartFailed, "step 3 (install): exit status 1")
	r.Has("step 3 (install): exit status 1")
	r.Hasnt(net)
	set(state.Error, state.ReasonNoDiskSpace, "not enough disk space to build it: 1.1 GB free on the volume of /v, needs about 5.4 GB; on devbox, agentyard clean frees 2.1 GB")
	r.Has("Not enough disk space on devbox", "agentyard clean, in a terminal on devbox, shows and removes it")
	r.Shots("far-disk")
	set(state.Error, state.ReasonNoLogin, "No Some Agent login was found on devbox. Looked in: ~/.some")
	r.Has("No Some Agent login was found on devbox", "Sign in…")
	set(state.Error, state.ReasonStartFailed, "") // an older agentyard there: what it says, no more
	r.Has("start failed")
	set(state.Unknown, state.ReasonLinkDown, "")
	r.Hasnt("start failed", "exit status 1", net)
}
