package spec

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness/agy"
)

// agyArgv is the agy part of a launch: from its binary to the envelope.
func agyArgv(t *testing.T, argv []string, exe string) []string {
	t.Helper()
	i := slices.Index(argv, exe)
	if i < 0 {
		t.Fatalf("no %s in %v", exe, argv)
	}
	return argv[i:]
}

// In a dev container agy gets its home by --gemini_dir, the session
// settings by --settings, and the API key as a placeholder the swap proxy
// replaces (x-goog-api-key), shaped like a real key.
func TestAgyInADevContainer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("dev containers aren't offered on Windows yet")
	}
	_, p, err := containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: agy, auth: { agy: { api_key: env:GEMINI_KEY } } }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agy", "--gemini_dir=/state/gemini", "--no-server", "--settings=/state/gemini/agentyard-settings.json", "--dangerously-skip-permissions", "-i", EnvelopeArg}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "agy"); !slices.Equal(got, want) {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != "GEMINI_API_KEY" || p.Credentials[0].Prefix != "AIza" || !p.Credentials[0].InEnvFile {
		t.Errorf("credentials %+v", p.Credentials)
	}
	if !slices.Contains(p.Container.Relay.Allow, agy.APIKeyHost) {
		t.Errorf("egress %v", p.Container.Relay.Allow)
	}
	renderedFile(t, p, agy.SessionSettings)

	// Reuse: the token is a placeholder shaped like a Google access token.
	_, p, err = containerPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: devcontainer, harness: agy, auth: { agy: { mode: reuse } } }\n  b: { path: $ROOT/b }\n", docker)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != "AGENTYARD_AGY_TOKEN" || p.Credentials[0].Prefix != "ya29." || p.Credentials[0].InEnvFile {
		t.Errorf("reuse credentials %+v", p.Credentials)
	}
	for _, h := range agy.ReuseHosts {
		if !slices.Contains(p.Container.Relay.Allow, h) {
			t.Errorf("egress %v lacks %s", p.Container.Relay.Allow, h)
		}
	}
	renderedFile(t, p, agy.Token)
}

func TestAgyInGVisor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs only on Linux")
	}
	_, p, err := gvisorPlan(t, "projects:\n  a: { path: $ROOT/a, isolation: gvisor, harness: agy, auth: { agy: { api_key: env:GEMINI_KEY } } }\n  b: { path: $ROOT/b }\n", gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agy", "--gemini_dir=/state/gemini", "--no-server", "--settings=/state/gemini/agentyard-settings.json", "--dangerously-skip-permissions", "-i", EnvelopeArg}
	if got := agyArgv(t, p.Rex.NewSession.Argv, "agy"); !slices.Equal(got, want) {
		t.Errorf("launch %v", got)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Prefix != "AIza" {
		t.Errorf("credentials %+v", p.Credentials)
	}
}

// With no isolation agy is this account's own (the one setup installed),
// its home the agent's state dir by --gemini_dir, and its login the OS
// keyring's, read in place: nothing is copied or projected.
func TestAgyUnisolated(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "runtime", "bin", "agy") // setup's link
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, nil, 0o755)
	s, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.StateDir(dir), "gemini")
	argv := agyArgv(t, p.Rex.NewSession.Argv, exe)
	want := []string{exe, "--gemini_dir=" + home, "--no-server", "--settings=" + filepath.Join(home, agy.SessionSettings), "-i", EnvelopeArg}
	if !slices.Equal(argv, want) {
		t.Errorf("launch %v", argv)
	}
	if p.AuthMode != "host" || len(p.Credentials) != 0 {
		t.Errorf("auth %s %+v", p.AuthMode, p.Credentials)
	}
	joined := strings.Join(p.Rex.NewSession.Argv, " ")
	if !strings.Contains(joined, "AGY_CLI_DISABLE_AUTO_UPDATE=true") || !strings.Contains(joined, "AGENTYARD_HARNESS=agy") {
		t.Errorf("env: %s", joined)
	}
	for _, f := range p.Render {
		if !strings.HasPrefix(f.Path, home+string(filepath.Separator)) || strings.HasSuffix(f.Path, agy.Token) {
			t.Errorf("rendered %s", f.Path)
		}
	}
	for _, f := range []string{agy.Settings, agy.SessionSettings, agy.HooksFile, agy.MCPFile, agy.Onboarding} {
		renderedFile(t, p, f)
	}
	if c := renderedFile(t, p, agy.HooksFile).Content; !strings.Contains(c, "/opt/sm/agentyard guest hook --harness agy Stop") {
		t.Errorf("hooks %s", c)
	}

	// An API key: a placeholder the swap proxy replaces.
	t.Setenv("GEMINI_KEY", "x")
	_, p, err = hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy, auth: { agy: { api_key: env:GEMINI_KEY } } }\n", Env{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMode != AuthAPIKey || len(p.Credentials) != 1 || p.Credentials[0].Prefix != "AIza" {
		t.Errorf("api key: %s %+v", p.AuthMode, p.Credentials)
	}
	if !strings.Contains(renderedFile(t, p, agy.SessionSettings).Content, `"modelProvider": "gemini"`) {
		t.Error("session settings without modelProvider gemini")
	}
}
