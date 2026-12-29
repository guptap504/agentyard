package spec

import (
	"encoding/json"
	"errors"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hostPlan plans an unisolated agent for an account with a Claude login
// of its own (hostPlanNoLogin: without one).
func hostPlan(t *testing.T, mesh string, env Env) (*Spec, *Plan, error) {
	env.OwnLogin = true
	return hostPlanWith(t, mesh, env)
}

func hostPlanWith(t *testing.T, mesh string, env Env) (*Spec, *Plan, error) {
	t.Helper()
	m, _ := setup(t, mesh, map[string]string{"a": ""})
	s := mustResolve(t, m, "a")
	if env.Dir == "" {
		env.Dir = t.TempDir()
	}
	env.TZ, env.Isolation, env.HostExe = "UTC", IsolationNone, "/opt/sm/agentyard"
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
		"AGENTYARD_SOCK=" + filepath.Join(dir, "agents", "a.sock"),
		"AGENTYARD_STATE=" + s.StateDir(dir),
		"AGENTYARD_AGENT=a",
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
		if strings.HasSuffix(filepath.ToSlash(f.Path), "/settings.json") {
			if err := json.Unmarshal([]byte(f.Content), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if c := settings.Hooks["Stop"][0].Hooks[0].Command; c != "/opt/sm/agentyard guest hook Stop" {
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
	conv := filepath.Join(home, ".claude", "projects", claude.NonAlnum.ReplaceAllString(s.Path, "-"))
	if err := os.MkdirAll(conv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "x.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if p, _ = PlanSpawn(s, Env{Dir: t.TempDir(), TZ: "UTC", Isolation: IsolationNone, HostExe: "/x", UserHome: home, OwnLogin: true}); !slices.Contains(p.Rex.NewSession.Argv, "--continue") {
		t.Errorf("no --continue: %v", p.Rex.NewSession.Argv)
	}
}

func TestHostPlanRefusesWhatNeedsAVM(t *testing.T) {
	for _, mesh := range []string{
		"projects:\n  a: { path: $ROOT/a, rex: vm }\n",
	} {
		if _, _, err := hostPlan(t, mesh, Env{}); !errors.Is(err, ErrNeedsSandbox) {
			t.Errorf("%s: %v", mesh, err)
		}
	}
}

func TestHostExecRunsInTheFolder(t *testing.T) {
	got := HostExec("/p q", []string{"vim", "x"})
	want := []string{"sh", "-c", hostPrelude + `cd "$1" && shift && exec "$@"`, "agentyard-agent", "/p q", "vim", "x"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Without a login of its own, or when the spec says forward or names a
// key, Claude holds a placeholder from a 0600 env file the launch sources:
// never on the command line. A login of its own is used as it is.
func TestHostPlanSwapsInTheDaemonsCredential(t *testing.T) {
	cases := []struct {
		name, mesh string
		own        bool
		env        string // "" = no swap
		file       string
	}{
		{"own login", "projects:\n  a: { path: $ROOT/a }\n", true, "", ""},
		{"no login", "projects:\n  a: { path: $ROOT/a }\n", false, "CLAUDE_CODE_OAUTH_TOKEN", "claude-access-token"},
		{"forward", "projects:\n  a: { path: $ROOT/a, auth: {claude: {mode: forward}} }\n", true, "CLAUDE_CODE_OAUTH_TOKEN", "claude-access-token"},
		{"api key", "projects:\n  a: { path: $ROOT/a, auth: {claude: {mode: api_key, api_key: env:K}} }\n", true, "AGENTYARD_CLAUDE_API_KEY", "a.anthropic-api-key"}, // printed by its apiKeyHelper: never asks to approve
		{"login", "projects:\n  a: { path: $ROOT/a, auth: {claude: {mode: login}} }\n", false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			s, p, err := hostPlanWith(t, c.mesh, Env{Dir: dir, OwnLogin: c.own})
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(p.Rex.NewSession.Argv, " ")
			if c.env == "" {
				if len(p.Credentials) != 0 || p.HostEnv != "" || strings.Contains(joined, "--env-file") {
					t.Errorf("swapped with its own login: %+v %s", p.Credentials, joined)
				}
				return
			}
			envFile := filepath.Join(s.StateDir(dir), "host", "env")
			if len(p.Credentials) != 1 || p.Credentials[0].Env != c.env || p.Credentials[0].File != filepath.Join(dir, "secrets", c.file) || p.HostEnv != envFile {
				t.Fatalf("credentials %+v, env file %q", p.Credentials, p.HostEnv)
			}
			if !strings.Contains(joined, "guest launch --cd "+s.Path+" --login-env") || !strings.Contains(joined, "--env-file "+envFile+" ") || strings.Contains(joined, c.env+"=") {
				t.Errorf("launch: %s", joined)
			}
		})
	}
}

func TestHostPlanOnWindows(t *testing.T) {
	old, oldL := hostOS, HostLauncher
	hostOS, HostLauncher = "windows", `C:\ay\agentyard.exe`
	t.Cleanup(func() { hostOS, HostLauncher = old, oldL })
	dir := t.TempDir()
	bin := filepath.Join(dir, "runtime", "bin")
	claude := filepath.Join(dir, "claude.exe")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(claude, nil, 0o755)
	os.WriteFile(filepath.Join(bin, "claude.path"), []byte(claude+"\n"), 0o644)
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "--")
	launch := argv[i+1:]
	// agentyard guest launch, not env and sh.
	want := []string{`C:\ay\agentyard.exe`, "guest", "launch", "--cd", s.Path, "--env", "AGENTYARD_SOCK=" + filepath.Join(dir, "agents", "a.sock")}
	if !slices.Equal(launch[:len(want)], want) || slices.Contains(launch, "sh") || slices.Contains(launch, "env") {
		t.Errorf("launch %q", launch)
	}
	j := slices.Index(launch, "--")
	if j < 0 || launch[j+1] != claude {
		t.Errorf("claude isn't the recorded one: %q", launch)
	}
	if got := HostExec(`C:\p`, nil); !slices.Equal(got, []string{`C:\ay\agentyard.exe`, "guest", "launch", "--cd", `C:\p`, "--"}) {
		t.Errorf("a shell: %q", got)
	}
	// Hooks name agentyard with forward slashes, unquoted: PowerShell and
	// Git Bash both run that.
	if got := hookExe(`C:\ay\agentyard.exe`); got != "C:/ay/agentyard.exe" {
		t.Errorf("hook exe %q", got)
	}
}

// An agent with start commands has its launch run them, at each isolation
// that has one; without, its command line is what it was.
func TestStartLaunch(t *testing.T) {
	const with = "projects:\n  a: { path: $ROOT/a, shell_start: \"export SECRET=1\" }\n"
	_, p, err := hostPlan(t, with, Env{})
	if err != nil {
		t.Fatal(err)
	}
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "launch")
	if i < 0 || argv[i+1] != "--start" || p.ShellStart != "export SECRET=1" || strings.Contains(strings.Join(argv, " "), "SECRET") {
		t.Errorf("%v", argv)
	}
	if b, _ := json.Marshal(p); strings.Contains(string(b), "SECRET") {
		t.Error("the plan says them")
	}
	if _, p, _ = hostPlan(t, "projects:\n  a: { path: $ROOT/a }\n", Env{}); slices.Contains(p.Rex.NewSession.Argv, "--start") {
		t.Errorf("without: %v", p.Rex.NewSession.Argv)
	}
	was := hostOS
	hostOS = "windows"
	defer func() { hostOS = was }()
	_, p, err = hostPlan(t, with, Env{})
	if err != nil {
		t.Fatal(err)
	}
	if a := strings.Join(p.Rex.NewSession.Argv, " "); !strings.Contains(a, "guest launch --start --report ") || !strings.Contains(a, " --keep ") || strings.Contains(a, "--login-env") {
		t.Errorf("on Windows: %s", a)
	}
}
