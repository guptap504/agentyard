package claude_test

import (
	"context"
	"encoding/json"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
)

const ph = "SMOL_PLACEHOLDER_CLAUDE_0123456789ABCDEF0123456789ABCDEF"

type fakeVM struct {
	out   string
	calls [][]string
}

func (f *fakeVM) Output(_ context.Context, name string, _ smolvm.ExecOpts, argv []string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, argv...))
	return []byte(f.out), nil
}

type fakeCreds struct{ n int }

func (f *fakeCreds) Ensure(context.Context, *spec.Spec, *spec.Plan) error { f.n++; return nil }

func setup(t *testing.T, mesh, repoSpec string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	s, home := resolve(t, mesh, repoSpec)
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	return s, p, home
}

func resolve(t *testing.T, mesh, repoSpec string) (*spec.Spec, string) {
	t.Helper()
	home, proj := t.TempDir(), t.TempDir()
	if repoSpec != "" {
		os.WriteFile(filepath.Join(proj, config.SpecFileName), []byte(repoSpec), 0o644)
	}
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+mesh+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	return s, home
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func TestRenderFresh(t *testing.T) {
	s, p, home := setup(t, "", "agent: { instructions: \"Reply with diffs.\" }\n")
	// What creds would have projected: non-secret meta only matters here.
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(creds.StoreOf(home, claude.Adapter{}).Token, []byte("sk-ant-oat01-FAKE"), 0o600)
	os.WriteFile(creds.StoreOf(home, claude.Adapter{}).Meta, []byte(`{"expiresAt":1,"scopes":["user:inference","user:profile","user:sessions:claude_code"],"subscriptionType":"max","rateLimitTier":"tier"}`), 0o600)
	vm, cr := &fakeVM{out: ph}, &fakeCreds{}
	now := time.UnixMilli(1797500000000)
	r := &render.Renderer{VM: vm, Creds: cr, Home: home, Now: func() time.Time { return now }}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if cr.n != 1 {
		t.Error("credentials not ensured")
	}
	if got := strings.Join(vm.calls[0], " "); got != `a-agent sh -c printf %s "$AGENTYARD_CLAUDE_TOKEN"` {
		t.Errorf("placeholder exec = %s", got)
	}
	cfg := filepath.Join(s.StateDir(home), "claude")
	if fi, _ := os.Stat(cfg); testpath.UnixModes && fi.Mode().Perm() != 0o700 {
		t.Errorf("config dir mode %v", fi.Mode())
	}
	for _, name := range []string{claude.SettingsFile, claude.ClaudeJSON, claude.InstructionsFile, claude.CredentialsFile} {
		fi, err := os.Stat(filepath.Join(cfg, name))
		if err != nil || (testpath.UnixModes && fi.Mode().Perm() != 0o600) {
			t.Errorf("%s: %v %v", name, fi, err)
		}
	}

	st := readJSON(t, filepath.Join(cfg, claude.SettingsFile))
	hooks := st["hooks"].(map[string]any)
	cmd := hooks["Stop"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"]
	if cmd != "/opt/agentyard/agentyard guest hook Stop" {
		t.Errorf("Stop hook = %v", cmd)
	}
	if st["disableAutoMode"] != "disable" || st["permissions"].(map[string]any)["defaultMode"] != "bypassPermissions" {
		t.Errorf("permissions: %v / %v", st["disableAutoMode"], st["permissions"])
	}
	if env := st["env"].(map[string]any); env["DISABLE_AUTOUPDATER"] != "1" || env["ENABLE_CLAUDEAI_MCP_SERVERS"] != "false" {
		t.Errorf("env = %v", env)
	}

	cj := readJSON(t, filepath.Join(cfg, claude.ClaudeJSON))
	if cj["hasCompletedOnboarding"] != true || cj["projects"].(map[string]any)["/workspace"].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Errorf(".claude.json = %v", cj)
	}
	mcp := cj["mcpServers"].(map[string]any)["agentyard"].(map[string]any)
	if mcp["command"] != "/opt/agentyard/agentyard" || mcp["args"].([]any)[1] != "mcp" {
		t.Errorf("mcp = %v", mcp)
	}

	md, _ := os.ReadFile(filepath.Join(cfg, claude.InstructionsFile))
	if !strings.HasPrefix(string(md), claude.InstructionsHeader) || !strings.Contains(string(md), "Reply with diffs.") {
		t.Errorf("CLAUDE.md = %q", md)
	}

	oauth := readJSON(t, filepath.Join(cfg, claude.CredentialsFile))["claudeAiOauth"].(map[string]any)
	if oauth["accessToken"] != ph || oauth["subscriptionType"] != "max" || len(oauth["scopes"].([]any)) != 3 {
		t.Errorf("credentials = %v", oauth)
	}
	if _, ok := oauth["refreshToken"]; ok {
		t.Error("a refresh token in the VM's credentials")
	}
	if exp := int64(oauth["expiresAt"].(float64)); exp != now.Add(365*24*time.Hour).UnixMilli() {
		t.Errorf("expiresAt = %d", exp)
	}
	// No real token anywhere in the state dir.
	filepath.Walk(s.StateDir(home), func(path string, fi os.FileInfo, _ error) error {
		if fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "sk-ant-") {
				t.Errorf("%s holds a token", path)
			}
		}
		return nil
	})
}

func TestRenderMergesExisting(t *testing.T) {
	s, p, home := setup(t, "", "")
	cfg := filepath.Join(s.StateDir(home), "claude")
	os.MkdirAll(cfg, 0o700)
	os.WriteFile(filepath.Join(cfg, claude.SettingsFile), []byte(`{"model":"sonnet","hooks":{"Old":[]},"statusLine":{"type":"command"}}`), 0o600)
	os.WriteFile(filepath.Join(cfg, claude.ClaudeJSON), []byte(`{"theme":"light","numStartups":12,"firstStartTime":"2026-12-17T10:00:00Z","lastPlanModeUse":1797500000123,
"projects":{"/workspace":{"history":[{"display":"hi"}],"lastSessionId":"abc","hasTrustDialogAccepted":false},"/other":{"x":1}},
"mcpServers":{"stale":{"command":"x"}}}`), 0o600)
	os.WriteFile(filepath.Join(cfg, claude.InstructionsFile), []byte(claude.InstructionsHeader+"old instructions"), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: ph}, Home: home}
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	st := readJSON(t, filepath.Join(cfg, claude.SettingsFile))
	if st["model"] != "sonnet" || st["statusLine"] == nil {
		t.Errorf("lost user settings: %v", st)
	}
	if _, ok := st["hooks"].(map[string]any)["Old"]; ok {
		t.Error("hooks not replaced wholesale")
	}
	raw, _ := os.ReadFile(filepath.Join(cfg, claude.ClaudeJSON))
	if !strings.Contains(string(raw), "1797500000123") {
		t.Errorf("a millisecond timestamp lost precision:\n%s", raw)
	}
	cj := readJSON(t, filepath.Join(cfg, claude.ClaudeJSON))
	ws := cj["projects"].(map[string]any)["/workspace"].(map[string]any)
	if cj["theme"] != "light" || cj["numStartups"] != 12.0 || ws["lastSessionId"] != "abc" || ws["history"] == nil || ws["hasTrustDialogAccepted"] != true {
		t.Errorf("merge lost Claude's state or didn't trust: %v", cj)
	}
	if cj["projects"].(map[string]any)["/other"] == nil {
		t.Error("lost another project")
	}
	if _, ok := cj["mcpServers"].(map[string]any)["stale"]; ok {
		t.Error("MCP servers not owned by the spec")
	}
	if _, err := os.Stat(filepath.Join(cfg, claude.InstructionsFile)); !os.IsNotExist(err) {
		t.Error("our CLAUDE.md kept after the spec dropped its instructions")
	}
	// A CLAUDE.md that isn't ours stays.
	os.WriteFile(filepath.Join(cfg, claude.InstructionsFile), []byte("mine"), 0o600)
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg, claude.InstructionsFile)); string(b) != "mine" {
		t.Error("removed a CLAUDE.md agentyard didn't write")
	}
}

func TestRenderNeverFollowsGuestSymlinks(t *testing.T) {
	s, p, home := setup(t, "", "")
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.json")
	os.WriteFile(victim, []byte(`{"secret":"host-only"}`), 0o600)
	cfg := filepath.Join(s.StateDir(home), "claude")
	os.MkdirAll(cfg, 0o700)
	// The guest plants links to host paths (they resolve on the host).
	os.Symlink(victim, filepath.Join(cfg, claude.ClaudeJSON))
	os.Symlink(victim, filepath.Join(cfg, claude.SettingsFile))
	r := &render.Renderer{VM: &fakeVM{out: ph}, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != `{"secret":"host-only"}` {
		t.Errorf("wrote through a symlink: %s", b)
	}
	cj, _ := os.ReadFile(filepath.Join(cfg, claude.ClaudeJSON))
	if strings.Contains(string(cj), "host-only") {
		t.Error("read a host file through a symlink into the guest's config")
	}
	if fi, _ := os.Lstat(filepath.Join(cfg, claude.SettingsFile)); fi.Mode()&os.ModeSymlink != 0 {
		t.Error("settings.json is still a symlink")
	}

	// The whole config dir replaced by a link to a host dir.
	os.RemoveAll(cfg)
	os.Symlink(outside, cfg)
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(outside, claude.SettingsFile)); !os.IsNotExist(err) {
		t.Error("rendered into the symlinked host dir")
	}
	if fi, _ := os.Lstat(cfg); !fi.IsDir() {
		t.Error("config dir not a real dir again")
	}
}

func TestRenderRefusesNonPlaceholder(t *testing.T) {
	s, p, home := setup(t, "", "")
	for _, out := range []string{"", "sk-ant-oat01-REALLOOKINGTOKEN"} {
		r := &render.Renderer{VM: &fakeVM{out: out}, Home: home}
		err := r.Render(context.Background(), s, p, true)
		if err == nil || strings.Contains(err.Error(), "sk-ant") {
			t.Errorf("%q: err = %v", out, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.StateDir(home), "claude", claude.CredentialsFile)); !os.IsNotExist(err) {
		t.Error("wrote credentials without a placeholder")
	}
}

func TestRenderAPIKey(t *testing.T) {
	s, p, home := setup(t, ", auth: { claude: { api_key: env:K } }", "")
	cfg := filepath.Join(s.StateDir(home), "claude")
	os.MkdirAll(cfg, 0o700)
	os.WriteFile(filepath.Join(cfg, claude.CredentialsFile), []byte(`{}`), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: "SMOL_PLACEHOLDER_ANTHROPIC_ABCDEF0123456789ABCDEF0123456789"}, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg, claude.CredentialsFile)); !os.IsNotExist(err) {
		t.Error("kept a credentials file next to an API key")
	}
	cj := readJSON(t, filepath.Join(cfg, claude.ClaudeJSON))
	approved := cj["customApiKeyResponses"].(map[string]any)["approved"].([]any)
	if len(approved) != 1 || approved[0] != "ABCDEF0123456789ABCDEF0123456789"[12:] {
		t.Errorf("approved = %v", approved)
	}
	filepath.Walk(cfg, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "sk-ant") {
				t.Errorf("%s holds a key", p)
			}
		}
		return nil
	})
}

// Reuse of the host Claude's key or token: the sandbox gets the
// placeholder where Claude reads that kind (an apiKeyHelper that prints
// it, or ANTHROPIC_AUTH_TOKEN in settings' env), and no sign-in file; a
// sign-in again takes agentyard's helper out.
func TestRenderReusedKeyKinds(t *testing.T) {
	s, p, home := setup(t, "", "")
	cfg := filepath.Join(s.StateDir(home), "claude")
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	st := creds.StoreOf(home, claude.Adapter{})
	os.WriteFile(st.Token, []byte("sk-ant-api03-REAL-never-in-the-sandbox"), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: ph}, Home: home}
	for _, tc := range []struct{ kind, helper, token string }{
		{"api_key", "echo " + ph, ""},
		{"bearer", "", ph},
		{"", "", ""},
	} {
		os.WriteFile(st.Meta, []byte(`{"agentyard_kind":"`+tc.kind+`","agentyard_from":"somewhere"}`), 0o600)
		if err := r.Render(context.Background(), s, p, true); err != nil {
			t.Fatal(err)
		}
		set := readJSON(t, filepath.Join(cfg, claude.SettingsFile))
		h, _ := set["apiKeyHelper"].(string)
		if !strings.HasPrefix(h, tc.helper) || (tc.helper == "") != (h == "") {
			t.Errorf("%q: apiKeyHelper %q", tc.kind, h)
		}
		env, _ := set["env"].(map[string]any)
		if tok, _ := env["ANTHROPIC_AUTH_TOKEN"].(string); tok != tc.token {
			t.Errorf("%q: ANTHROPIC_AUTH_TOKEN %q", tc.kind, tok)
		}
		_, err := os.Stat(filepath.Join(cfg, claude.CredentialsFile))
		if (tc.kind == "") != (err == nil) {
			t.Errorf("%q: credentials file: %v", tc.kind, err)
		}
		filepath.Walk(s.StateDir(home), func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), "REAL") {
					t.Errorf("%s holds the host's key", p)
				}
			}
			return nil
		})
	}
}

// Unisolated with no login of its own, Claude holds the placeholder in
// the variable it reads the host's kind of login from.
func TestHostAuthByKind(t *testing.T) {
	for _, tc := range []struct {
		kind, env, prefix string
		unset             []string
	}{
		{"", "CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}},
		{"api_key", "AGENTYARD_CLAUDE_API_KEY", "sk-ant-api03-", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}},
		{"bearer", "ANTHROPIC_AUTH_TOKEN", "", []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}},
	} {
		in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), Isolation: harness.IsolationNone, Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}},
			Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) { return harness.LoginMeta{Kind: tc.kind}, true }}}
		c, err := claude.Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Credentials) != 1 || c.Credentials[0].Env != tc.env || c.Credentials[0].Prefix != tc.prefix || !c.Credentials[0].HostLogin ||
			strings.Join(c.Credentials[0].Hosts, ",") != claude.APIHost || strings.Join(c.HostUnset, ",") != strings.Join(tc.unset, ",") {
			t.Errorf("%q: %+v unset %v", tc.kind, c.Credentials, c.HostUnset)
		}
	}
}

// An unisolated Claude given a key (the host's, or mesh.yaml's) reads it
// from agentyard's apiKeyHelper, never ANTHROPIC_API_KEY, so it never
// stops to ask whether to use it (an answer it would keep in the
// account's own ~/.claude.json). The helper prints the placeholder's
// variable; no file holds a key.
func TestUnisolatedKeyNeedsNoApproval(t *testing.T) {
	for _, tc := range []struct {
		name, os, helper string
		auth             harness.AuthInput
	}{
		{"reused key", "linux", `printf '%s' "$AGENTYARD_CLAUDE_API_KEY"`, harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) { return harness.LoginMeta{Kind: harness.KindAPIKey}, true }}},
		{"mesh.yaml key", "darwin", `printf '%s' "$AGENTYARD_CLAUDE_API_KEY"`, harness.AuthInput{Mode: harness.AuthAPIKey, APIKey: "env:K"}},
		{"windows", "windows", "echo %AGENTYARD_CLAUDE_API_KEY%", harness.AuthInput{Mode: harness.AuthAPIKey, APIKey: "env:K"}},
	} {
		in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), Isolation: harness.IsolationNone, OS: tc.os, UserHome: t.TempDir(),
			Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}}, Auth: tc.auth}
		c, err := claude.Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Credentials) != 1 || c.Credentials[0].Env != "AGENTYARD_CLAUDE_API_KEY" || !slices.Contains(c.HostUnset, "ANTHROPIC_API_KEY") {
			t.Errorf("%s: %+v unset %v", tc.name, c.Credentials, c.HostUnset)
		}
		var set map[string]any
		for _, f := range c.Files {
			if f.Rel == "settings.json" {
				json.Unmarshal([]byte(f.Content), &set)
			}
			if strings.Contains(f.Content, "sk-ant") || strings.HasSuffix(f.Path, ".claude.json") {
				t.Errorf("%s: %s holds a key or is the account's own config", tc.name, f.Path)
			}
		}
		if set["apiKeyHelper"] != tc.helper {
			t.Errorf("%s: apiKeyHelper %v", tc.name, set["apiKeyHelper"])
		}
	}
	// A sign-in, or the account's own login: no helper.
	in := harness.Input{Name: "a", Home: t.TempDir(), StateDir: t.TempDir(), Isolation: harness.IsolationNone,
		Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}}, Auth: harness.AuthInput{Mode: harness.AuthReuse}}
	c, _ := claude.Adapter{}.Configure(in)
	for _, f := range c.Files {
		if strings.Contains(f.Content, "apiKeyHelper") {
			t.Errorf("a sign-in got a key helper: %s", f.Content)
		}
	}
}

// agentyard's a2a tools don't ask in any mode: an agent whose Claude asks
// before shell commands still replies to a task unattended. Its tools that
// run something (agentyard_open_tab) aren't among them, nor is the rest of
// the server.
func TestMessageToolsAllowed(t *testing.T) {
	want := []string{"a2a_list_peers", "a2a_send_task", "a2a_get_task", "a2a_check_inbox", "a2a_reply", "a2a_cancel_task"}
	for i := range want {
		want[i] = "mcp__agentyard__" + want[i]
	}
	for _, c := range []struct {
		mesh, repo, file string
		want             []string
	}{
		{mesh: ", harness: claude, isolation: none", file: "host/settings.json", want: want},
		{mesh: ", harness: claude, isolation: vm, permissions: default", file: "claude/settings.json", want: want},
		{mesh: ", harness: claude, isolation: vm, permissions: { allow: [\"Bash(go test:*)\"] }", file: "claude/settings.json", want: append(slices.Clone(want), "Bash(go test:*)")},
	} {
		s, home := resolve(t, c.mesh, c.repo)
		p, err := spec.PlanSpawn(s, spec.Env{Dir: home, HostExe: "/x/agentyard"})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(s.StateDir(home), filepath.FromSlash(c.file))
		i := slices.IndexFunc(p.Render, func(f spec.RenderedFile) bool { return f.Path == path })
		if i < 0 {
			t.Fatalf("%s: the plan renders no %s", c.mesh, path)
		}
		var st struct {
			Permissions struct {
				Mode  string   `json:"defaultMode"`
				Allow []string `json:"allow"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(p.Render[i].Content), &st); err != nil {
			t.Fatal(err)
		}
		if st.Permissions.Mode != "default" || !slices.Equal(st.Permissions.Allow, c.want) {
			t.Errorf("%s: %+v", c.mesh, st.Permissions)
		}
	}
}

// StopFailure's inputs as Claude Code 2.1.351 sent them.
func TestAFailedTurnSaysWhy(t *testing.T) {
	for in, want := range map[string]string{
		`{"hook_event_name":"StopFailure","error":"unknown","last_assistant_message":"API Error: 402 Payment required"}`:                 "API Error: 402 Payment required",
		`{"hook_event_name":"StopFailure","error":"authentication_failed","last_assistant_message":"Login expired · Please run /login"}`: "authentication_failed: Login expired · Please run /login",
		`{"hook_event_name":"StopFailure","error":"rate_limit"}`:                                                                         "rate_limit",
	} {
		_, _, evs := claude.Translate("", json.RawMessage(in))
		if len(evs) != 1 || evs[0].Error != want {
			t.Errorf("%s: %+v, want %q", in, evs, want)
		}
	}
}
