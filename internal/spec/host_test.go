package spec

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hostPlan(t *testing.T, mesh string, env Env) (*Spec, *Plan, error) {
	t.Helper()
	m, _ := setup(t, mesh, map[string]string{"a": ""})
	s := mustResolve(t, m, "a")
	if env.Dir == "" {
		env.Dir = t.TempDir()
	}
	env.TZ, env.Isolation, env.HostExe = "UTC", IsolationNone, "/opt/sm/smolmesh"
	p, err := PlanSpawn(s, env)
	return s, p, err
}

func TestHostPlanRunsTheUsersClaudeInTheFolder(t *testing.T) {
	dir := t.TempDir()
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, instructions: Be brief. }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if p.Isolation != IsolationNone || p.Template.Hash != "" || len(p.Instance.Recreate) != 0 || len(p.Credentials) != 0 {
		t.Errorf("a host plan makes no VM: %+v", p)
	}
	argv := p.Rex.NewSession.Argv
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		"SMOLMESH_SOCK=" + filepath.Join(dir, "agents", "a.sock"),
		"SMOLMESH_STATE=" + s.StateDir(dir),
		"SMOLMESH_AGENT=a",
		"--settings " + filepath.Join(s.StateDir(dir), "host", "settings.json"),
		"--mcp-config " + filepath.Join(s.StateDir(dir), "host", "mcp.json"),
		"--append-system-prompt-file",
		// No sandbox: Claude asks before each tool use unless the spec says skip.
		"--permission-mode default",
		s.Path,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("launch lacks %q:\n%s", want, joined)
		}
	}
	if argv[len(argv)-1] != EnvelopeArg {
		t.Errorf("the envelope isn't last: %v", argv)
	}
	if slices.Contains(argv, "CLAUDE_CONFIG_DIR") || strings.Contains(joined, "smolvm") {
		t.Errorf("a host launch uses the account's own Claude config, not a VM: %s", joined)
	}

	var settings struct {
		Hooks       map[string][]struct{ Hooks []struct{ Command string } }
		Permissions struct{ DefaultMode string }
		Env         map[string]string
	}
	for _, f := range p.Render {
		if strings.HasSuffix(f.Path, "/settings.json") {
			if err := json.Unmarshal([]byte(f.Content), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if c := settings.Hooks["Stop"][0].Hooks[0].Command; c != "/opt/sm/smolmesh guest hook Stop" {
		t.Errorf("hook %q", c)
	}
	if settings.Permissions.DefaultMode != "default" || settings.Env != nil {
		t.Errorf("settings %+v", settings)
	}
}

func TestHostPlanSkipsPromptsOnlyWhenTheSpecSaysSo(t *testing.T) {
	_, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, permissions: skip }\n", Env{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.Rex.NewSession.Argv, " "), "--permission-mode bypassPermissions") {
		t.Errorf("an explicit skip is kept: %v", p.Rex.NewSession.Argv)
	}
}

func TestHostPlanContinuesTheUsersConversation(t *testing.T) {
	home := t.TempDir()
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a }\n", Env{UserHome: home})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(p.Rex.NewSession.Argv, "--continue") {
		t.Error("--continue with no conversation")
	}
	conv := filepath.Join(home, ".claude", "projects", nonAlnum.ReplaceAllString(s.Path, "-"))
	if err := os.MkdirAll(conv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "x.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if p, _ = PlanSpawn(s, Env{Dir: t.TempDir(), TZ: "UTC", Isolation: IsolationNone, HostExe: "/x", UserHome: home}); !slices.Contains(p.Rex.NewSession.Argv, "--continue") {
		t.Errorf("no --continue: %v", p.Rex.NewSession.Argv)
	}
}

func TestHostPlanRefusesWhatNeedsAVM(t *testing.T) {
	for _, mesh := range []string{
		"projects:\n  a: { path: $ROOT/a, harness: agy }\n",
		"projects:\n  a: { path: $ROOT/a, rex: vm }\n",
	} {
		if _, _, err := hostPlan(t, mesh, Env{}); !errors.Is(err, ErrNeedsSandbox) {
			t.Errorf("%s: %v", mesh, err)
		}
	}
}

func TestHostExecRunsInTheFolder(t *testing.T) {
	got := HostExec("/p q", []string{"vim", "x"})
	want := []string{"sh", "-c", `cd "$1" && shift && exec "$@"`, "smolmesh-agent", "/p q", "vim", "x"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}
