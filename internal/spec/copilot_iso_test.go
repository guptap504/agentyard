package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness/copilot"
)

// copilotFile is the planned file name under the agent's Copilot home.
func copilotFile(t *testing.T, p *Plan, name string) RenderedFile {
	t.Helper()
	for _, f := range p.Render {
		if strings.HasSuffix(filepath.ToSlash(f.Path), "/copilot/"+name) {
			return f
		}
	}
	t.Fatalf("no rendered %s in %v", name, p.Render)
	return RenderedFile{}
}

// In a VM Copilot holds a fake token: smolvm sets the whole Authorization
// header from a file beside the projected token, on the Copilot API hosts
// alone; api.github.com stays closed, and Copilot gets its endpoint from
// settings.json instead.
func TestCopilotInAVM(t *testing.T) {
	dir := t.TempDir()
	s, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: copilot, model: gpt-5.4, egress: [github.com] }\n", "", Env{Dir: dir})
	if s.Toolchain.HarnessVersion != copilot.Version || p.AuthMode != AuthReuse {
		t.Errorf("version %s auth %s", s.Toolchain.HarnessVersion, p.AuthMode)
	}
	create := createOf(p)
	joined := strings.Join(create, " ")
	tok := filepath.Join(dir, "secrets", copilot.TokenFile)
	for _, want := range []string{
		"--secret-file AGENTYARD_COPILOT_TOKEN=" + tok + ".header",
		"--credential copilot=AGENTYARD_COPILOT_TOKEN@" + strings.Join(copilot.APIHosts, ",") + ":set-header=Authorization",
		"-e COPILOT_HOME=/state/copilot", "-e COPILOT_GITHUB_TOKEN=" + copilot.VMToken, "-e COPILOT_AUTO_UPDATE=false",
		"-e COPILOT_CACHE_HOME=" + copilot.GuestCache, "-e AGENTYARD_HARNESS=copilot",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("create lacks %q: %s", want, joined)
		}
	}
	hosts := flagValues(create, "--allow-host")
	if slices.Contains(hosts, copilot.GitHubAPI) || !slices.Contains(hosts, copilot.APIIndividual) || !slices.Contains(hosts, "github.com") {
		t.Errorf("egress %v", hosts)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Header != "Authorization" || p.Credentials[0].HeaderFile() != tok+".header" || !p.Credentials[0].HostLogin {
		t.Errorf("credentials %+v", p.Credentials)
	}
	argv := agyArgv(t, p.Rex.NewSession.Argv, "copilot")
	want := []string{"copilot", "--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps", "--model", "gpt-5.4", "--yolo", "-i", EnvelopeArg}
	if !slices.Equal(argv, want) {
		t.Errorf("launch %v", argv)
	}
	var st map[string]any
	json.Unmarshal([]byte(copilotFile(t, p, copilot.Settings).Content), &st)
	if st["copilotUrl"] != "https://"+copilot.APIIndividual || st["autoUpdate"] != false || st["memory"] != false || st["model"] != "gpt-5.4" {
		t.Errorf("settings %v", st)
	}
	var cfg map[string]any
	json.Unmarshal([]byte(copilotFile(t, p, copilot.ConfigJSON).Content), &cfg)
	if !slices.Equal(anyStrings(cfg["trustedFolders"]), []string{"/workspace"}) {
		t.Errorf("config %v", cfg)
	}
	var mcp struct {
		Servers map[string]struct {
			Type    string
			Command string
			Args    []string
			Timeout int
			Env     map[string]string
		} `json:"mcpServers"`
	}
	json.Unmarshal([]byte(copilotFile(t, p, copilot.MCPFile).Content), &mcp)
	ay := mcp.Servers["agentyard"]
	if ay.Command != guestBinary || ay.Timeout < 30*60*1000 || ay.Env["AGENTYARD_HARNESS"] != "copilot" {
		t.Errorf("mcp %+v", mcp)
	}
	if c := copilotFile(t, p, copilot.HooksFile).Content; !strings.Contains(c, guestBinary+" guest hook --harness copilot sessionStart") || !strings.Contains(c, `"notification"`) {
		t.Errorf("hooks %s", c)
	}

	// login: no credential, and the sign-in's hosts.
	_, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: copilot, auth: { copilot: { mode: login } } }\n", "", Env{Dir: dir})
	hosts = flagValues(createOf(p), "--allow-host")
	if len(p.Credentials) != 0 || !slices.Contains(hosts, copilot.GitHubAPI) || !slices.Contains(hosts, "github.com") {
		t.Errorf("login: %+v %v", p.Credentials, hosts)
	}
	if strings.Contains(copilotFile(t, p, copilot.Settings).Content, "copilotUrl") {
		t.Error("login mode with a copilotUrl")
	}

	// api_key: the key file, the same header swap.
	_, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: copilot, auth: { copilot: { api_key: keychain:copilot-pat } } }\n", "", Env{Dir: dir})
	if p.AuthMode != AuthAPIKey || len(p.Credentials) != 1 || p.Credentials[0].File != filepath.Join(dir, "secrets", "a"+copilot.KeyFile) || p.Credentials[0].Header == "" {
		t.Errorf("api key: %s %+v", p.AuthMode, p.Credentials)
	}
}

// In a dev container or gVisor, Copilot holds the swap proxy's
// placeholder, shaped like a GitHub token; the proxy swaps it in on the
// Copilot API hosts and answers copilot_internal itself, on a GitHub host
// of Copilot's own: api.github.com isn't Copilot's to reach.
func TestCopilotInADevContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: copilot, permissions: default }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"copilot", "--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps", "--allow-tool", "agentyard", "-i", EnvelopeArg}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "copilot"); !slices.Equal(got, want) {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != copilot.TokenEnv || p.Credentials[0].Prefix != "gho_" || !p.Credentials[0].InEnvFile || p.Credentials[0].Header != "" {
		t.Errorf("credentials %+v", p.Credentials)
	}
	if slices.Contains(p.Credentials[0].Hosts, copilot.GitHubAPI) {
		t.Errorf("swapped on %v", p.Credentials[0].Hosts)
	}
	for _, h := range append([]string{copilot.AnswerHost}, copilot.APIHosts...) {
		if !slices.Contains(p.Container.Relay.Allow, h) {
			t.Errorf("egress %v lacks %s", p.Container.Relay.Allow, h)
		}
	}
	if slices.Contains(p.Container.Relay.Allow, copilot.GitHubAPI) {
		t.Errorf("egress %v has %s", p.Container.Relay.Allow, copilot.GitHubAPI)
	}
	if b, _ := json.Marshal(p); !strings.Contains(string(b), copilot.GHHostEnv) || !strings.Contains(string(b), copilot.GHHost) {
		t.Errorf("no %s in the container's environment", copilot.GHHostEnv)
	}
	if strings.Contains(copilotFile(t, p, copilot.Settings).Content, "copilotUrl") {
		t.Error("a copilotUrl outside a VM")
	}
}

func TestCopilotInGVisor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs only on Linux")
	}
	_, p, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor, harness: copilot }\n  b: { path: $ROOT/b }\n", gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "copilot"); !slices.Contains(got, "--yolo") || got[len(got)-1] != EnvelopeArg {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Prefix != "gho_" {
		t.Errorf("credentials %+v", p.Credentials)
	}
}

// Unisolated Copilot is the one setup installed, its home the agent's
// state dir (never ~/.copilot), and its login the host's, as a
// placeholder the daemon's swap proxy replaces.
func TestCopilotUnisolated(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "runtime", "bin", "copilot") // setup's link
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, nil, 0o755)
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: copilot }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.StateDir(dir), "copilot")
	argv := agyArgv(t, p.Rex.NewSession.Argv, exe)
	if argv[len(argv)-2] != "-i" || slices.Contains(argv, "--yolo") {
		t.Errorf("launch %v", argv)
	}
	if p.AuthMode != AuthReuse || len(p.Credentials) != 1 || p.Credentials[0].Env != copilot.TokenEnv || p.Credentials[0].Prefix != "gho_" {
		t.Errorf("auth %s %+v", p.AuthMode, p.Credentials)
	}
	joined := strings.Join(p.Rex.NewSession.Argv, " ")
	for _, want := range []string{"COPILOT_HOME=" + home, "COPILOT_AUTO_UPDATE=false", "AGENTYARD_HARNESS=copilot", copilot.GHHostEnv + "=" + copilot.GHHost} {
		if !strings.Contains(joined, want) {
			t.Errorf("env lacks %s: %s", want, joined)
		}
	}
	for _, f := range p.Render {
		if !strings.HasPrefix(f.Path, home+string(filepath.Separator)) {
			t.Errorf("rendered %s", f.Path)
		}
	}
	quoted, _ := json.Marshal(s.Path) // as config.json holds it (Windows' backslashes escaped)
	if f := copilotFile(t, p, copilot.ConfigJSON); f.Merge != "top" || !strings.Contains(f.Content, string(quoted)) {
		t.Errorf("config %+v", f)
	}
	if c := copilotFile(t, p, copilot.HooksFile).Content; !strings.Contains(c, "guest hook --harness copilot agentStop") {
		t.Errorf("hooks %s", c)
	}
}
