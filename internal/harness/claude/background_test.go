package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

const (
	sidA = "f3c599ff-95e4-476e-9a66-1860aaf5b0d6"
	sidB = "201e2a30-b5a1-433f-869d-36512f05aad4"
)

func TestBackground(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "201e2a30")
	env := func(v string) func(string) string {
		return func(k string) string { return map[string]string{"CLAUDE_JOB_DIR": v}[k] }
	}
	if _, _, ok := background(env("")); ok {
		t.Error("the window's own session is in the background")
	}
	if job, from, ok := background(env(dir)); job != "201e2a30" || from != "" || !ok { // no state yet
		t.Errorf("%q %q %v", job, from, ok)
	}
	os.Mkdir(dir, 0o700)
	for state, want := range map[string]string{`{"state":"working","movedFromSessionId":"` + sidA + `"}`: sidA, `{"state":"working"}`: "", `{"movedFromSess`: "", `[]`: ""} {
		os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600)
		if _, from, ok := background(env(dir)); from != want || !ok {
			t.Errorf("%s: from %q, %v", state, from, ok)
		}
	}
}

func TestReopen(t *testing.T) {
	cfg := t.TempDir()
	keep := func(id string) {
		d := filepath.Join(cfg, "projects", "-workspace")
		os.MkdirAll(d, 0o700)
		os.WriteFile(filepath.Join(d, id+".jsonl"), []byte("{}\n"), 0o600)
	}
	is := func(name string, c harness.Conversation, first, args string) {
		t.Helper()
		f, a := reopen("claude", cfg)(c)
		if strings.Join(f, " ") != first || strings.Join(a, " ") != args {
			t.Errorf("%s: %q %q, want %q %q", name, f, a, first, args)
		}
	}
	moved := harness.Conversation{Session: sidA, Moved: sidB, Job: "201e2a30"}
	is("nothing kept", moved, "claude stop 201e2a30", "")
	keep(sidA)
	is("no turn there yet", moved, "claude stop 201e2a30", "--resume "+sidA)
	keep(sidB)
	is("moved", moved, "claude stop 201e2a30", "--resume "+sidB)
	is("no job named", harness.Conversation{Session: sidA, Moved: sidB}, "claude stop "+sidB, "--resume "+sidB)
	is("in the window", harness.Conversation{Session: sidA}, "", "--resume "+sidA)
	// What an agent makes up never reaches the command line.
	for _, bad := range []string{"--dangerously-skip-permissions", "../" + sidA, sidA + "\n--model", strings.ToUpper(sidA), "", "201e2a30"} {
		keep(filepath.Base(bad))
		is("made up "+bad, harness.Conversation{Session: bad, Moved: bad, Job: "--all"}, "", "")
	}
	// Nor is a link followed out of the agent's own folder.
	link := "00000000-0000-4000-8000-000000000000"
	os.Symlink("/etc/hosts", filepath.Join(cfg, "projects", "-workspace", link+".jsonl"))
	is("a link", harness.Conversation{Session: link}, "", "")
}

// Every kind of launch can take a conversation back.
func TestEveryLaunchReopens(t *testing.T) {
	home := t.TempDir()
	for _, in := range []harness.Input{
		{Isolation: harness.IsolationVM, StateDir: home, GuestState: "/state", Workdir: "/workspace"},
		{Isolation: harness.IsolationNone, StateDir: home, UserHome: home, Project: "/p"},
		{Isolation: harness.IsolationNone, StateDir: home, UserHome: home, Project: "/p", Apart: true},
	} {
		in.Agentyard = harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}}
		c, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if c.Launch.Reopen == nil {
			t.Fatalf("%s, apart %v: can't", in.Isolation, in.Apart)
		}
		cfg := filepath.Join(home, "claude")
		if in.Isolation == harness.IsolationNone && !in.Apart {
			cfg = filepath.Join(home, ".claude")
		}
		d := filepath.Join(cfg, "projects", "x")
		os.MkdirAll(d, 0o700)
		os.WriteFile(filepath.Join(d, sidB+".jsonl"), nil, 0o600)
		if _, args := c.Launch.Reopen(harness.Conversation{Moved: sidB}); !slices.Equal(args, []string{"--resume", sidB}) {
			t.Errorf("%s, apart %v: %q", in.Isolation, in.Apart, args)
		}
		os.RemoveAll(cfg)
	}
}

func TestStillOpen(t *testing.T) {
	for _, said := range []string{
		"Your most recent conversation is running in the background (session " + sidB + "). Use `claude\nagents` to find and attach to it, or `claude --resume` to pick another session.",
		"Your most recent conv\nersation is running i\nn the background (ses\nsion 201e2a30-b5a1-43\n3f-869d-36512f05aad4)", // a narrow window
		"That session is running in the background (201e2a30). Run `claude attach 201e2a30` to open it",
	} {
		if s := stillOpen(said); !strings.Contains(s, "claude stop 201e2a30") {
			t.Errorf("%q: %q", said, s)
		}
	}
	for _, said := range []string{"", "No conversation found to continue", "a task is running in the background (session --all)", "3 agents running in the background"} {
		if s := stillOpen(said); s != "" {
			t.Errorf("%q: %q", said, s)
		}
	}
}
