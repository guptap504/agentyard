package spec

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/opencode"
)

func opencodeFile(t *testing.T, p *Plan, rel string) RenderedFile {
	t.Helper()
	for _, f := range p.Render {
		if strings.HasSuffix(filepath.ToSlash(f.Path), "/opencode/"+rel) {
			return f
		}
	}
	t.Fatalf("no rendered %s in %v", rel, p.Render)
	return RenderedFile{}
}

// In a microVM OpenCode's config dir is in the agent state, the key is a
// smolvm placeholder in the provider's variable, and egress is the
// provider's API and OpenCode's model list (CatalogHosts).
func TestOpencodeInAVM(t *testing.T) {
	dir := t.TempDir()
	_, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: opencode, model: anthropic/claude-opus-5-5, auth: { opencode: { api_key: keychain:anthropic-key } } }\n", "", Env{Dir: dir})
	create := createOf(p)
	joined := strings.Join(create, " ")
	for _, want := range []string{
		"-e OPENCODE_CONFIG_DIR=/state/opencode/config", "-e AGENTYARD_HARNESS=opencode", "-e OPENCODE_DISABLE_AUTOUPDATE=1",
		"-e OPENCODE_DISABLE_CLAUDE_CODE=1",
		"--secret-file ANTHROPIC_API_KEY=" + filepath.Join(dir, "secrets", "a.opencode-api-key"),
		"--credential opencode-anthropic=ANTHROPIC_API_KEY@api.anthropic.com",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("create lacks %q: %s", want, joined)
		}
	}
	if hosts := flagValues(create, "--allow-host"); !slices.Equal(hosts, []string{"api.anthropic.com", "models.dev", "opencode.ai"}) {
		t.Errorf("egress %v", hosts)
	}
	for _, bad := range []string{"CLAUDE_CONFIG_DIR", "OPENCODE_DISABLE_MODELS_FETCH", "OPENCODE_DISABLE_FREE_MODELS"} {
		if slices.ContainsFunc(create, func(a string) bool { return strings.Contains(a, bad) }) {
			t.Errorf("create has %q", bad)
		}
	}
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "opencode")
	if i < 0 || !slices.Equal(argv[i:], []string{"opencode", "--standalone", "--auto", "--session", opencode.SessionID, "--prompt", EnvelopeArg}) {
		t.Errorf("launch %v", argv)
	}
	if c := opencodeFile(t, p, opencode.ConfigFile).Content; !strings.Contains(c, `"model": "anthropic/claude-opus-5-5"`) || !strings.Contains(c, `"codemode": false`) {
		t.Errorf("opencode.json %s", c)
	}
	if c := opencodeFile(t, p, opencode.PluginFile).Content; !strings.Contains(c, `const HOOK = ["/opt/agentyard/agentyard","guest","hook","--harness","opencode"]`) {
		t.Errorf("plugin %.300s", c)
	}
}

// A template installs the pinned tarball for its architecture, and links
// the agent's data and state into /state.
func TestOpencodeTemplate(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a, harness: opencode }\n  c: { path: $ROOT/c }\n", map[string]string{"a": "", "c": ""})
	a, c := mustResolve(t, m, "a"), mustResolve(t, m, "c")
	if a.TemplateHash() == c.TemplateHash() || a.Toolchain.HarnessVersion != opencode.Version {
		t.Errorf("template %s %s", a.TemplateHash(), a.Toolchain.HarnessVersion)
	}
	script, err := a.InitScript()
	if err != nil {
		t.Fatal(err)
	}
	art, _ := opencode.Build(opencode.Version, "linux/amd64")
	for _, want := range []string{"u=" + art.URL + " sha=" + art.SHA256, "sha256sum -c -", "exec /opt/opencode/opencode", "ln -s /state/opencode/data/opencode /home/agent/.local/share/opencode"} {
		if !strings.Contains(script, want) {
			t.Errorf("init.sh lacks %q", want)
		}
	}
	if strings.Contains(script, "claude.ai/install.sh") {
		t.Error("the opencode template installs claude")
	}
}

// In a dev container and in gVisor the key is a placeholder shaped like
// the provider's, from the env file, which the swap proxy replaces.
func TestOpencodeInContainers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers and gVisor aren't offered on Windows")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: opencode }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Account != "anthropic" || p.Credentials[0].Prefix != "sk-ant-api03-" || !p.Credentials[0].InEnvFile || !p.Credentials[0].HostLogin {
		t.Errorf("credentials %+v", p.Credentials)
	}
	if !slices.Contains(p.Container.Relay.Allow, "api.anthropic.com") {
		t.Errorf("egress %v", p.Container.Relay.Allow)
	}
	opencodeFile(t, p, opencode.PluginFile)
	_, p, err = gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor, harness: opencode, model: openai/gpt-5.5 }\n  b: { path: $ROOT/b }\n", gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Account != "openai" || p.Credentials[0].Prefix != "sk-proj-" {
		t.Errorf("gvisor credentials %+v", p.Credentials)
	}
}

// Unisolated, OpenCode gets the agent's own config, data and state dirs
// (never the user's sessions or logins), and the reused key through the
// daemon's swap proxy.
func TestOpencodeUnisolated(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "runtime", "bin", "opencode")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, nil, 0o755)
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: opencode }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.StateDir(dir), "opencode")
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, exe)
	if i < 0 || !slices.Equal(argv[i:], []string{exe, "--standalone", "--session", opencode.SessionID, "--prompt", EnvelopeArg}) {
		t.Errorf("launch %v", argv)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"OPENCODE_CONFIG_DIR=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "AGENTYARD_HARNESS=opencode"} {
		if !strings.Contains(joined, want) {
			t.Errorf("launch lacks %s: %s", want, joined)
		}
	}
	if p.AuthMode != AuthReuse || len(p.Credentials) != 1 || p.Credentials[0].Prefix != "sk-ant-api03-" || p.HostEnv == "" {
		t.Errorf("auth %s %+v %q", p.AuthMode, p.Credentials, p.HostEnv)
	}
	for _, f := range p.Render {
		if !strings.HasPrefix(f.Path, home+string(filepath.Separator)) {
			t.Errorf("rendered %s outside %s", f.Path, home)
		}
	}
}

// The harness's plan warnings reach the plan: an OpenCode agent whose
// model's provider has no usable login in the host's OpenCode (the host's
// list, Env.HostLogins) is told what the host has and what to do before
// its start fails.
func TestPlanWarningsFromTheHarness(t *testing.T) {
	logins := func(ms ...harness.LoginMeta) func(string) ([]harness.LoginMeta, error) {
		return func(h string) ([]harness.LoginMeta, error) {
			if h != "opencode" {
				return nil, nil
			}
			return ms, nil
		}
	}
	mesh := "projects:\n  a: { path: $ROOT/a, harness: opencode, model: openai/gpt-5.5 }\n"
	_, p := agyPlan(t, mesh, "", Env{HostLogins: logins(harness.LoginMeta{AuthMethod: "anthropic", TokenType: "key"})})
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "no OpenAI login") || !strings.Contains(p.Warnings[0], "Anthropic API key") || !strings.Contains(p.Warnings[0], "api_key") {
		t.Errorf("warnings %q", p.Warnings)
	}
	if _, p = agyPlan(t, mesh, "", Env{HostLogins: logins(harness.LoginMeta{AuthMethod: "openai", TokenType: "key"})}); len(p.Warnings) != 0 {
		t.Errorf("the provider's login: warnings %q", p.Warnings)
	}
	if _, p = agyPlan(t, mesh, "", Env{}); len(p.Warnings) != 0 {
		t.Errorf("no list: warnings %q", p.Warnings)
	}
}
