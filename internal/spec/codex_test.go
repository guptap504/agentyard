package spec

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/harness/codex"
)

func codexFile(t *testing.T, p *Plan, name string) RenderedFile {
	t.Helper()
	for _, f := range p.Render {
		if strings.HasSuffix(filepath.ToSlash(f.Path), "/codex/"+name) {
			return f
		}
	}
	t.Fatalf("no rendered %s in %v", name, p.Render)
	return RenderedFile{}
}

func codexConfig(t *testing.T, p *Plan) map[string]any {
	t.Helper()
	var v map[string]any
	if _, err := toml.Decode(codexFile(t, p, codex.ConfigFile).Content, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// In a VM Codex's home is /state/codex by CODEX_HOME, the reused login a
// placeholder smolvm swaps on chatgpt.com only (auth.openai.com is never
// reachable, so it can't refresh), and the launch an interactive session
// with no approvals or sandbox of Codex's own.
func TestCodexPlanVM(t *testing.T) {
	dir := t.TempDir()
	s, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex, model: gpt-5.5-codex, instructions: Be brief., auth: { codex: { mode: reuse } } }\n", "", Env{Dir: dir})
	if s.Toolchain.HarnessVersion != codex.Version {
		t.Errorf("version %s", s.Toolchain.HarnessVersion)
	}
	if p.AuthMode != AuthReuse {
		t.Errorf("auth %s", p.AuthMode)
	}
	create := createOf(p)
	joined := strings.Join(create, " ")
	if hosts := flagValues(create, "--allow-host"); !slices.Equal(hosts, []string{codex.ChatGPTHost}) {
		t.Errorf("egress %v", hosts)
	}
	for _, want := range []string{
		"--secret-file AGENTYARD_CODEX_TOKEN=" + filepath.Join(dir, "secrets", codex.TokenFile),
		"--credential codex=AGENTYARD_CODEX_TOKEN@chatgpt.com",
		"-e CODEX_HOME=/state/codex", "-e AGENTYARD_HARNESS=codex",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("create lacks %q: %s", want, joined)
		}
	}
	// smolvm can't keep the login to Codex's paths on chatgpt.com: the
	// start says so.
	if len(p.Credentials) != 1 || !slices.Equal(p.Credentials[0].Paths[codex.ChatGPTHost], codex.ChatGPTPaths) ||
		!strings.Contains(p.Credentials[0].Warn, "every path of chatgpt.com") {
		t.Errorf("VM reuse credential %+v", p.Credentials)
	}
	for _, bad := range []string{codex.AuthHost, "raw.githubusercontent.com", "CLAUDE_CONFIG_DIR", "api.anthropic.com"} {
		if strings.Contains(joined, bad) {
			t.Errorf("create has %q", bad)
		}
	}
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "codex")
	if i < 0 || !slices.Equal(argv[i:], []string{"codex", "--model", "gpt-5.5-codex", "--dangerously-bypass-approvals-and-sandbox", EnvelopeArg}) {
		t.Errorf("launch %v", argv)
	}
	if p.Launch.ContinueText() != "resume --last" {
		t.Errorf("continue %q", p.Launch.ContinueText())
	}

	c := codexConfig(t, p)
	if c["approval_policy"] != "never" || c["sandbox_mode"] != "danger-full-access" || c["check_for_update_on_startup"] != false || c["model"] != "gpt-5.5-codex" {
		t.Errorf("config %v", c)
	}
	feat := c["features"].(map[string]any)
	if feat["daemon_auto_start"] != false || feat["plugins"] != false || feat["apps"] != false {
		t.Errorf("features %v", feat)
	}
	if c["analytics"].(map[string]any)["enabled"] != false || c["otel"].(map[string]any)["exporter"] != "none" {
		t.Errorf("telemetry %v %v", c["analytics"], c["otel"])
	}
	if tr := c["projects"].(map[string]any)["/workspace"].(map[string]any)["trust_level"]; tr != "trusted" {
		t.Errorf("trust %v", tr)
	}
	ay := c["mcp_servers"].(map[string]any)["agentyard"].(map[string]any)
	if ay["command"] != "/opt/agentyard/agentyard" || ay["default_tools_approval_mode"] != "approve" || ay["tool_timeout_sec"].(int64) < 3600 {
		t.Errorf("mcp %v", ay)
	}
	if env := ay["env"].(map[string]any); env["AGENTYARD_HARNESS"] != "codex" {
		t.Errorf("mcp env %v", env)
	}
	st := c["hooks"].(map[string]any)["state"].(map[string]any)
	if len(st) != len(codex.HookEvents) {
		t.Errorf("hook trust %v", st)
	}
	key := "/state/codex/hooks.json:session_start:0:0"
	if h, ok := st[key].(map[string]any); !ok || !strings.HasPrefix(h["trusted_hash"].(string), "sha256:") {
		t.Errorf("no trust for %s: %v", key, st)
	}
	if hk := codexFile(t, p, codex.HooksFile).Content; !strings.Contains(hk, `"/opt/agentyard/agentyard guest hook --harness codex Stop"`) {
		t.Errorf("hooks %s", hk)
	}
	if ins := codexFile(t, p, codex.InstructionsFile); !strings.Contains(ins.Content, "Be brief.") {
		t.Errorf("instructions %+v", ins)
	}
	if a := codexFile(t, p, codex.AuthFile); a.Merge != "login" || a.Content != "" {
		t.Errorf("auth.json %+v", a)
	}

	// An API key: api.openai.com only.
	_, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex, auth: { codex: { api_key: keychain:openai-key } } }\n", "", Env{Dir: dir})
	create = createOf(p)
	if hosts := flagValues(create, "--allow-host"); !slices.Equal(hosts, []string{codex.APIHost}) {
		t.Errorf("api key egress %v", hosts)
	}
	if !strings.Contains(strings.Join(create, " "), "--credential openai=AGENTYARD_CODEX_KEY@api.openai.com") {
		t.Errorf("api key create %v", create)
	}

	// No mode named and no host login: the agent signs in itself, and
	// only then may it reach auth.openai.com.
	_, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex }\n", "", Env{Dir: t.TempDir(), HostLogin: func(string) bool { return false }})
	if p.AuthMode != AuthLogin || len(p.Credentials) != 0 || !slices.Contains(flagValues(createOf(p), "--allow-host"), codex.AuthHost) {
		t.Errorf("login: %s %+v %v", p.AuthMode, p.Credentials, flagValues(createOf(p), "--allow-host"))
	}
	_, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex }\n", "", Env{Dir: t.TempDir(), HostLogin: func(string) bool { return true }})
	if p.AuthMode != AuthReuse {
		t.Errorf("default with a host login: %s", p.AuthMode)
	}
}

func TestCodexInADevContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: codex, auth: { codex: { api_key: env:OPENAI_KEY } } }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "codex"); !slices.Equal(got, []string{"codex", "--dangerously-bypass-approvals-and-sandbox", EnvelopeArg}) {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != "AGENTYARD_CODEX_KEY" || p.Credentials[0].Prefix != "sk-" || p.Credentials[0].InEnvFile {
		t.Errorf("credentials %+v", p.Credentials)
	}
	if !slices.Contains(p.Container.Relay.Allow, codex.APIHost) {
		t.Errorf("egress %v", p.Container.Relay.Allow)
	}
	codexFile(t, p, codex.AuthFile)

	_, p, err = containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: codex, auth: { codex: { mode: reuse } } }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != "AGENTYARD_CODEX_TOKEN" || !p.Credentials[0].HostLogin || p.Credentials[0].InEnvFile ||
		!slices.Equal(p.Credentials[0].Paths[codex.ChatGPTHost], codex.ChatGPTPaths) || p.Credentials[0].Warn != "" {
		t.Errorf("reuse credentials %+v", p.Credentials)
	}
	if !slices.Contains(p.Container.Relay.Allow, codex.ChatGPTHost) || slices.Contains(p.Container.Relay.Allow, codex.AuthHost) {
		t.Errorf("reuse egress %v", p.Container.Relay.Allow)
	}
}

func TestCodexInGVisor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs only on Linux")
	}
	_, p, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor, harness: codex, auth: { codex: { api_key: env:OPENAI_KEY } } }\n  b: { path: $ROOT/b }\n", gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "codex"); !slices.Equal(got, []string{"codex", "--dangerously-bypass-approvals-and-sandbox", EnvelopeArg}) {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Prefix != "sk-" {
		t.Errorf("credentials %+v", p.Credentials)
	}
}

// With no isolation Codex's home is the agent's state dir (never
// ~/.codex), the account's own login is reused through the swap proxy
// (Codex holds a placeholder in its auth.json), and Codex asks when a
// command needs more than its own sandbox gives.
func TestCodexUnisolated(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "runtime", "bin", "codex") // setup's link
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, nil, 0o755)
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.StateDir(dir), "codex")
	argv := agyArgv(t, p.Rex.NewSession.Argv, exe)
	if !slices.Equal(argv, []string{exe, EnvelopeArg}) {
		t.Errorf("launch %v", argv)
	}
	joined := strings.Join(p.Rex.NewSession.Argv, " ")
	if !strings.Contains(joined, "CODEX_HOME="+home) || !strings.Contains(joined, "AGENTYARD_HARNESS=codex") {
		t.Errorf("env: %s", joined)
	}
	if p.AuthMode != AuthReuse || len(p.Credentials) != 1 || !p.Credentials[0].HostLogin || p.HostEnv == "" ||
		!slices.Equal(p.Credentials[0].Paths[codex.ChatGPTHost], codex.ChatGPTPaths) || p.Credentials[0].Warn != "" {
		t.Errorf("auth %s %+v %q", p.AuthMode, p.Credentials, p.HostEnv)
	}
	for _, f := range p.Render {
		if !strings.HasPrefix(f.Path, home+string(filepath.Separator)) {
			t.Errorf("rendered %s outside %s", f.Path, home)
		}
	}
	c := codexConfig(t, p)
	if c["approval_policy"] != "on-request" || c["sandbox_mode"] != "workspace-write" {
		t.Errorf("unisolated permissions %v %v", c["approval_policy"], c["sandbox_mode"])
	}
	real, _ := filepath.EvalSymlinks(dir)
	if _, ok := c["hooks"].(map[string]any)["state"].(map[string]any)[filepath.Join(real, strings.TrimPrefix(home, dir), "hooks.json")+":stop:0:0"]; !ok { // Codex follows links
		t.Errorf("hook trust keys %v", c["hooks"])
	}
	if hk := codexFile(t, p, codex.HooksFile).Content; !strings.Contains(hk, "/opt/sm/agentyard guest hook --harness codex Stop") {
		t.Errorf("hooks %s", hk)
	}

	// Skip asked for: no approvals or sandbox.
	_, p, err = hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex, permissions: skip }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if argv := agyArgv(t, p.Rex.NewSession.Argv, exe); !slices.Equal(argv, []string{exe, "--dangerously-bypass-approvals-and-sandbox", EnvelopeArg}) {
		t.Errorf("skip launch %v", argv)
	}

	// login: nothing bound; Codex signs in in its window.
	_, p, err = hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: codex, auth: { codex: { mode: login } } }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMode != AuthLogin || len(p.Credentials) != 0 || p.HostEnv != "" {
		t.Errorf("login %s %+v", p.AuthMode, p.Credentials)
	}
}
