package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
)

// signing is a lifeDaemon whose agents may need a login.
func (d *lifeDaemon) SignIn(_ context.Context, p control.SignInParams) (control.SignInResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p.Action == control.SignInInstall {
		d.calls = append(d.calls, "install "+p.Harness)
		if n := d.need; n != nil {
			n.NotInstalled, n.Argv, n.Command = false, []string{"/r/codex", "login"}, "/r/codex login"
		}
		return control.SignInResult{}, nil
	}
	if d.need == nil || p.Agent != "backend" {
		return control.SignInResult{}, nil
	}
	n := *d.need
	return control.SignInResult{Need: &n}, nil
}

func codexNeed() *signin.Need {
	return &signin.Need{Agent: "backend", Harness: "codex", Label: "Codex", State: signin.Missing, OS: "darwin",
		Places:  []harness.Place{{Kind: harness.PlaceFile, Name: "/u/.codex/auth.json"}, {Kind: harness.PlaceItem, Name: "Codex\x1b[2J Auth", Store: "macOS Keychain"}},
		Command: "'/r/a b/codex' login", Argv: []string{"/r/a b/codex", "login"}, AgentHow: "Sign in on its screen."}
}

func TestStartAsksForALogin(t *testing.T) {
	for _, c := range []struct {
		cmd, typed string
		works      bool // the sign-in makes a login
		set        func(*signin.Need)
		want       string // what the daemon and the terminal were asked
		code       int
	}{
		{"up backend", "\n", true, nil, "run /r/a b/codex login; up backend", 0},
		{"up backend", "here\n", true, nil, "run /r/a b/codex login; up backend", 0},
		{"up backend", "here\nc\n", false, nil, "run /r/a b/codex login", 1},
		{"up backend", "agent\n", false, nil, "up backend", 0},
		{"up backend", "cancel\n", false, nil, "", 1},
		{"up backend", "", false, nil, "", 1},
		{"up backend", "what\nc\n", false, nil, "", 1},
		{"up backend frontend", "c\n", false, nil, "up frontend", 0},
		{"open backend", "\n", true, nil, "run /r/a b/codex login; open backend", 0},
		{"restart backend", "\n", true, nil, "run /r/a b/codex login; restart backend", 0},
		{"up backend", "\n", true, func(n *signin.Need) { n.NotInstalled, n.Argv, n.Command = true, nil, "" }, "install codex; run /r/codex login; up backend", 0},
		{"up backend", "agent\nc\n", false, func(n *signin.Need) { n.AgentHow, n.AgentWhy = "", "it can't" }, "", 1},
		{"up backend", "here\nc\n", false, func(n *signin.Need) { n.Instead = "set it to file" }, "", 1},
		{"up backend", "\n9\n2\n", true, func(n *signin.Need) {
			n.Argv, n.Pick = []string{"pi", "login", "x"}, []harness.SignInPick{{ID: "x", Label: "X"}, {ID: "y", Label: "Y"}}
		}, "run pi login y; up backend", 0},
	} {
		t.Run(c.cmd+" "+strings.ReplaceAll(c.typed, "\n", "|"), func(t *testing.T) {
			f, d := askFixture(t, c.typed)
			d.asks, d.need = nil, codexNeed()
			if c.set != nil {
				c.set(d.need)
			}
			f.env.Exec = func(_ context.Context, name string, args ...string) error {
				d.mu.Lock()
				defer d.mu.Unlock()
				d.calls = append(d.calls, "run "+name+" "+strings.Join(args, " "))
				if !c.works {
					return errors.New("exit status 1")
				}
				d.need = nil
				return nil
			}
			args := strings.Fields(c.cmd)
			if args[0] != "open" {
				args = append([]string{args[0], "--no-wait"}, args[1:]...)
			}
			if code := f.run(args...); code != c.code || d.made() != c.want {
				t.Errorf("exit %d, did %q, want %q\n%s%s", code, d.made(), c.want, f.out, f.err)
			}
			o := f.out.String()
			for _, w := range []string{"No Codex login was found on this Mac", "/u/.codex/auth.json", "in the macOS Keychain"} {
				if !strings.Contains(o, w) {
					t.Errorf("doesn't say %q:\n%s", w, o)
				}
			}
			if strings.Contains(o, "\x1b") {
				t.Error("raw control characters")
			}
			b, _ := os.ReadFile(filepath.Join(f.home, ".agentyard/mesh.yaml"))
			if set := strings.Contains(string(b), "codex: {mode: login}"); set != (c.want == "up backend") {
				t.Errorf("mode login in mesh.yaml: %v\n%s", set, b)
			}
		})
	}
}

func TestSetAuthOfAnOrchestrator(t *testing.T) {
	f := newFixture(t)
	file := filepath.Join(f.home, ".agentyard/mesh.yaml")
	os.WriteFile(file, []byte("projects:\n  backend: { path: "+f.home+"/code/backend } # mine\norchestrator:\n  lead: { coordinates: [backend] }\n"), 0o600)
	for _, a := range []string{"lead", "backend"} {
		if err := config.SetAuth(file, f.home, a, "codex", config.HarnessAuth{Mode: spec.AuthLogin}); err != nil {
			t.Fatal(a, err)
		}
	}
	m, err := config.LoadMesh(file, f.home)
	if err != nil {
		t.Fatal(err)
	}
	if o := m.Orchestrator("lead"); o == nil || len(o.Coordinates) != 1 {
		t.Errorf("%+v", o)
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "# mine") || strings.Count(string(b), "mode: login") != 2 {
		t.Errorf("%s", b)
	}
	if err := config.SetAuth(file, f.home, "nobody", "codex", config.HarnessAuth{Mode: "login"}); err == nil {
		t.Error("an agent that isn't there")
	}
}

func TestShellLine(t *testing.T) {
	if got := shellLine([]string{"/a b/it's", "login"}, "linux"); got != `'/a b/it'\''s' 'login'` {
		t.Error(got)
	}
	got := strings.Fields(shellLine([]string{`C:\it's\codex.exe`, "login"}, "windows"))
	b, err := base64.StdEncoding.DecodeString(got[len(got)-1])
	if err != nil || !strings.Contains(strings.ReplaceAll(string(b), "\x00", ""), `& 'C:\it''s\codex.exe' 'login'`) {
		t.Errorf("%v %q", got, b)
	}
}
