package codex_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/codex"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
)

const ph = "SMOL_PLACEHOLDER_CODEX_0123456789ABCDEF0123456789ABCDEF"

type fakeVM struct{ out string }

func (f *fakeVM) Output(context.Context, string, smolvm.ExecOpts, []string) ([]byte, error) {
	return []byte(f.out), nil
}

func plan(t *testing.T, entry string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	home, proj := t.TempDir(), t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: codex"+entry+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	return s, p, home
}

func codexHome(s *spec.Spec, home string) string { return codex.ConfigDir(s.StateDir(home)) }

func readTOML(t *testing.T, path string) map[string]any {
	t.Helper()
	var v map[string]any
	if _, err := toml.DecodeFile(path, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func jwt(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	return "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

// The trust hash is Codex's own: it matches the one Codex 0.179 wrote
// for a hook the spike trusted in its pane.
func TestTrustHash(t *testing.T) {
	h := map[string]any{"type": "command", "command": "python3 /tmp/ay-hs-codex/hook.py SessionStart", "timeout": 30}
	if got := codex.TrustHash("SessionStart", h); got != "sha256:5f8c26247f93a6aee71197b7f5a4a83a5eaed12a47f398045cee2594e984230a" {
		t.Errorf("SessionStart %s", got)
	}
	h = map[string]any{"type": "command", "command": "python3 /tmp/ay-hs-codex/hook.py Interrupt", "timeout": 2}
	if got := codex.TrustHash("Interrupt", h); got != "sha256:405f5ae23c7543cd739dcf90e7feea03ee02f183df2eea2fb518d5392de6f687" {
		t.Errorf("Interrupt %s", got)
	}
}

// Reuse: Codex sees a ChatGPT login whose access token is the
// placeholder, with no refresh token and the login's non-secret claims;
// config.toml keeps what Codex wrote and gets agentyard's keys.
func TestRenderReuse(t *testing.T) {
	s, p, home := plan(t, ", auth: { codex: { mode: reuse } }")
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(creds.StoreOf(home, codex.Adapter{}).Token, []byte("real-token-never-in-the-sandbox"), 0o600)
	os.WriteFile(creds.StoreOf(home, codex.Adapter{}).Meta, []byte(`{"expiresAt":1797595200000,"subscriptionType":"plus","id_token_email":"me@example.com","account_id":"acct-1","user_id":"user-1"}`), 0o600)
	dir := codexHome(s, home)
	os.MkdirAll(dir, 0o700)
	// What Codex wrote back last time, and a server added in the sandbox.
	os.WriteFile(filepath.Join(dir, codex.ConfigFile), []byte(`openai_base_url = "http://127.0.0.1:1/v1"
approval_policy = "on-request"

[tui]
screen_reader_detection_done = true

[projects."/elsewhere"]
trust_level = "untrusted"

[notice.model_migrations]
"gpt-5.5" = "gpt-7"
"gpt-6-sol" = "gpt-7"

[mcp_servers.mine]
command = "x"
`), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: ph + "\n"}, Home: home, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	c := readTOML(t, filepath.Join(dir, codex.ConfigFile))
	if c["openai_base_url"] != "http://127.0.0.1:1/v1" || c["approval_policy"] != "never" {
		t.Errorf("root keys %v", c)
	}
	tui := c["tui"].(map[string]any)
	if tui["screen_reader_detection_done"] != true || tui["disable_paste_burst"] != true {
		t.Errorf("tui %v", tui)
	}
	pr := c["projects"].(map[string]any)
	if pr["/elsewhere"] == nil || pr["/workspace"].(map[string]any)["trust_level"] != "trusted" {
		t.Errorf("projects %v", pr)
	}
	// Its offers of a newer model, before a first task: known to have been
	// made, and one it made since and was answered stays so.
	if seen := c["notice"].(map[string]any)["model_migrations"].(map[string]any); seen["gpt-5.6-sol"] != "gpt-6-sol" || seen["gpt-5.5"] != "gpt-7" || seen["gpt-6-sol"] != "gpt-7" {
		t.Errorf("model offers %v", seen)
	}
	srv := c["mcp_servers"].(map[string]any)
	if srv["mine"] != nil || srv["agentyard"] == nil {
		t.Errorf("the spec owns mcp_servers: %v", srv)
	}

	a := testkit.ReadJSON(t, filepath.Join(dir, codex.AuthFile))
	tok := a["tokens"].(map[string]any)
	if a["auth_mode"] != "chatgpt" || tok["access_token"] != ph || tok["refresh_token"] != "" || tok["account_id"] != "acct-1" {
		t.Errorf("auth.json %v", a)
	}
	b, _ := os.ReadFile(filepath.Join(dir, codex.AuthFile))
	if strings.Contains(string(b), "real-token") {
		t.Fatal("the real token is in the sandbox's auth.json")
	}
	parts := strings.Split(tok["id_token"].(string), ".")
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var id map[string]any
	json.Unmarshal(claims, &id)
	auth := id["https://api.openai.com/auth"].(map[string]any)
	if id["email"] != "me@example.com" || auth["chatgpt_plan_type"] != "plus" || auth["chatgpt_account_id"] != "acct-1" || auth["chatgpt_user_id"] != "user-1" {
		t.Errorf("id_token claims %v", id)
	}
	if lr, _ := time.Parse(time.RFC3339, a["last_refresh"].(string)); !lr.After(time.Unix(1_800_000_000, 0).Add(365 * 24 * time.Hour)) {
		t.Errorf("last_refresh %v: Codex would refresh", a["last_refresh"])
	}
	if mode, _ := codex.AuthMode(harness.AuthInput{Default: true, Mode: "reuse"}, s.StateDir(home)); mode != harness.AuthReuse {
		t.Errorf("a placeholder login keeps reuse: %s", mode)
	}
	hk := testkit.ReadJSON(t, filepath.Join(dir, codex.HooksFile))["hooks"].(map[string]any)
	if len(hk) != len(codex.HookEvents) {
		t.Errorf("hooks %v", hk)
	}
}

// A login made in the sandbox is moved aside for reuse, never
// overwritten, and kept as it is in login mode (agentyard's placeholder
// login is removed there).
func TestRenderKeepsTheSandboxLogin(t *testing.T) {
	s, p, home := plan(t, ", auth: { codex: { mode: login } }")
	dir := codexHome(s, home)
	os.MkdirAll(dir, 0o700)
	own := `{"auth_mode":"chatgpt","tokens":{"id_token":"x.y.z","access_token":"eyJ.real.sig","refresh_token":"rt-real","account_id":"a"}}`
	os.WriteFile(filepath.Join(dir, codex.AuthFile), []byte(own), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: ph}, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, codex.AuthFile)); string(b) != own {
		t.Errorf("login mode changed the sandbox's login: %s", b)
	}
	if mode, _ := codex.AuthMode(harness.AuthInput{Default: true, Mode: "reuse"}, s.StateDir(home)); mode != harness.AuthLogin {
		t.Errorf("a sandbox login keeps login: %s", mode)
	}

	s2, p2, _ := plan(t, ", auth: { codex: { api_key: env:OPENAI_KEY } }")
	p2.HarnessHome = p.HarnessHome // the same home
	for i := range p2.Render {
		p2.Render[i].Path = filepath.Join(dir, filepath.Base(p2.Render[i].Path))
	}
	_ = s2
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	if err := (&render.Renderer{VM: &fakeVM{out: ph}, Home: home}).Render(context.Background(), s, p2, true); err != nil {
		t.Fatal(err)
	}
	a := testkit.ReadJSON(t, filepath.Join(dir, codex.AuthFile))
	if a["auth_mode"] != "apikey" || a["OPENAI_API_KEY"] != ph {
		t.Errorf("api key auth.json %v", a)
	}
	if mode, _ := codex.AuthMode(harness.AuthInput{Default: true, Mode: "reuse", HostLogin: func() bool { return false }}, s.StateDir(home)); mode != harness.AuthLogin {
		t.Errorf("an API key's placeholder made the default sticky: %s", mode)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, codex.LoginBackup)); string(b) != own {
		t.Errorf("the sandbox's own login wasn't kept aside: %q", b)
	}

	// Back to login mode: agentyard's placeholder login goes.
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, codex.AuthFile)); !os.IsNotExist(err) {
		t.Errorf("the placeholder login stayed in login mode: %v", err)
	}
}

func TestParseLogin(t *testing.T) {
	exp := time.Now().Add(9 * 24 * time.Hour).Unix()
	at := jwt(map[string]any{"exp": exp, "sub": "x"})
	id := jwt(map[string]any{"email": "me@example.com", "https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "pro", "chatgpt_account_id": "acct-9", "chatgpt_user_id": "user-9"}})
	raw := fmt.Sprintf(`{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":%q,"access_token":%q,"refresh_token":"rt-SECRET-REFRESH","account_id":"acct-9"},"last_refresh":"2026-12-01T00:00:00Z"}`, id, at)
	l, err := codex.ParseLogin([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if l.AccessToken != at || l.ExpiresAt != exp*1000 || l.Email != "me@example.com" || l.SubscriptionType != "pro" || l.AccountID != "acct-9" || l.UserID != "user-9" {
		t.Errorf("login %+v %+v", l.LoginMeta, l.ExpiresAt)
	}
	if strings.Contains(fmt.Sprintf("%#v %v %+v", l, l, l.LoginMeta), "rt-SECRET") {
		t.Error("the refresh token was kept")
	}
	if l, err := codex.ParseLogin([]byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-fake-key"}`)); err != nil || l.AccessToken != "sk-fake-key" || l.Kind != harness.KindAPIKey {
		t.Errorf("api key login: %+v, %v", l.LoginMeta, err)
	}
	for _, mode := range []string{"personalAccessToken", "agentIdentity", "bedrockApiKey", "bedrockAccessKeys"} {
		if _, err := codex.ParseLogin([]byte(`{"auth_mode":"` + mode + `"}`)); err == nil || !strings.Contains(err.Error(), mode) || !strings.Contains(err.Error(), "api_key") {
			t.Errorf("%s: %v", mode, err)
		}
	}
	if _, err := codex.ParseLogin([]byte(`{}`)); err == nil {
		t.Error("an empty login parsed")
	}
}

func TestTranslateModelRequest(t *testing.T) {
	for in, want := range map[string]harness.Event{
		`{"session_id":"s","thread_id":"s","status":"failed","error":"unexpected status 402"}`:                               {Kind: harness.RequestFailed, Error: "unexpected status 402", SessionID: "s"},
		`{"session_id":"s","thread_id":"s","status":"failed"}`:                                                               {Kind: harness.RequestFailed, Error: "a model request failed", SessionID: "s"},
		`{"session_id":"s","status":"failed","error":"error sending request for url (https://auth.openai.com/oauth/token)"}`: {Kind: harness.RequestFailed, Error: "error sending request for url (https://auth.openai.com/oauth/token): " + codex.Refused, SessionID: "s"},
		`{"session_id":"s","thread_id":"s","status":"completed"}`:                                                            {Kind: harness.Other, SessionID: "s"},
		`{"session_id":"s","thread_id":"t2","status":"failed","error":"x"}`:                                                  {Kind: harness.RequestFailed, Error: "x", SessionID: "s", Subagent: true},
	} {
		want.Name = "PostModelRequest"
		if _, _, evs := codex.Translate("PostModelRequest", []byte(in)); len(evs) != 1 || evs[0] != want {
			t.Errorf("%s = %+v, want %+v", in, evs, want)
		}
	}
}

func TestTranslateAndReply(t *testing.T) {
	for _, c := range []struct {
		event, input string
		kind         harness.EventKind
		check        func(harness.Event) bool
	}{
		{"SessionStart", `{"hook_event_name":"SessionStart","session_id":"s1","source":"resume"}`, harness.SessionStart, func(e harness.Event) bool { return e.Source == "resume" && e.SessionID == "s1" }},
		{"UserPromptSubmit", `{"prompt":"[a2a · from x · task t-1] hi"}`, harness.PromptSubmitted, func(e harness.Event) bool { return strings.HasPrefix(e.Prompt, "[a2a") }},
		{"PreToolUse", `{"tool_name":"mcp__agentyard__a2a_list_peers"}`, harness.ToolStart, func(e harness.Event) bool { return e.Tool == "mcp__agentyard__a2a_list_peers" }},
		{"PostToolUse", `{}`, harness.ToolEnd, nil},
		{"PermissionRequest", `{"tool_name":"Bash"}`, harness.PermissionAsked, nil},
		{"Stop", `{}`, harness.TurnEnd, nil},
		{"Interrupt", `{}`, harness.Interrupted, nil},
		{"SessionEnd", `{"reason":"exit"}`, harness.SessionEnd, func(e harness.Event) bool { return e.UserExit }},
		{"", `{"hook_event_name":"Stop"}`, harness.TurnEnd, nil},
	} {
		name, _, evs := codex.Translate(c.event, json.RawMessage(c.input))
		if len(evs) != 1 || evs[0].Kind != c.kind || (c.check != nil && !c.check(evs[0])) {
			t.Errorf("%s %s: %s %+v", c.event, c.input, name, evs)
		}
	}
	if _, _, evs := codex.Translate("", json.RawMessage(`not json`)); evs != nil {
		t.Errorf("no name: %v", evs)
	}
	out := codex.Reply("SessionStart", "the brief", "ignored")
	var v struct {
		H struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(out), &v) != nil || v.H.Event != "SessionStart" || v.H.Context != "the brief" {
		t.Errorf("SessionStart reply %s", out)
	}
	if out := codex.Reply("UserPromptSubmit", "changed", ""); !strings.Contains(out, `"UserPromptSubmit"`) {
		t.Errorf("prompt reply %s", out)
	}
	if out := codex.Reply("Stop", "x", ""); out != "" {
		t.Errorf("Stop reply %q", out)
	}
	if out := codex.Reply("SessionStart", "  ", ""); out != "" {
		t.Errorf("empty brief reply %q", out)
	}
}

// The title says Codex's state (as seen on Codex 0.179 in tmux).
func TestTitle(t *testing.T) {
	for title, want := range map[string]string{
		"work":                  "idle",
		"first prompt | work":   "idle",
		"⠙ first prompt | work": "working",
		"⣾ thread | work":       "working", "⠙ work": "",
		"[ ! ] Action Required | first prompt | work": "blocked/permission",
		"": "",
	} {
		st, ok := codex.Title(title)
		if st != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", title, st, ok, want)
		}
	}
}

func TestToolDescriptions(t *testing.T) {
	d, schema := codex.Tool("a2a_send_task", "Intro.\n\nwait=true (the default): Claude Code moves the call to the background.\n\nwait=false: later.", []byte(`{"x":"id. Never Claude Code's background task id."}`))
	if strings.Contains(d, "Claude") || !strings.Contains(d, "up to its timeout") || !strings.Contains(d, "wait=false") || strings.Contains(string(schema), "Claude") {
		t.Errorf("send_task: %s %s", d, schema)
	}
}

func TestProjectMCP(t *testing.T) {
	srv, err := codex.ProjectMCP[0].Parse([]byte(`model = "x"
[mcp_servers.db]
command = "npx"
args = ["-y", "@x/db"]
[mcp_servers.web]
url = "https://example.com/mcp"
`))
	if err != nil || len(srv) != 2 || srv[0].Name != "db" || strings.Join(srv[0].Command, " ") != "npx -y @x/db" || srv[1].URL != "https://example.com/mcp" {
		t.Errorf("%+v %v", srv, err)
	}
}

func TestInstallScripts(t *testing.T) {
	ins, err := codex.Adapter{}.Install(harness.InstallInput{Version: codex.Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		art, _ := codex.Package(codex.Version, "linux/"+arch)
		for _, s := range []string{ins.Layer.Fill(codex.Version, arch), ins.Host.Script} {
			if !strings.Contains(s, art.Sum) || !strings.Contains(s, art.URL) {
				t.Errorf("no pin for %s in\n%s", arch, s)
			}
		}
	}
	art, _ := codex.Package(codex.Version, "windows/amd64")
	if !strings.Contains(ins.Host.WinScript, art.Sum) || !strings.Contains(ins.Host.WinScript, art.URL) {
		t.Errorf("windows script %s", ins.Host.WinScript)
	}
	if ins.Layer.Known("0.1.0") {
		t.Error("a version whose checksum isn't known installs")
	}
	if in := (codex.Adapter{}).Info(); len(in.Artifacts[codex.Version]) != 6 {
		t.Errorf("artifacts %v", in.Artifacts)
	}
}

// Codex has no allow list agentyard renders: a spec's is a plan warning
// (it asks as under default), never silently dropped.
func TestAllowListWarns(t *testing.T) {
	_, p, _ := plan(t, ", permissions: { allow: [\"Bash(git status)\"] }")
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "Bash(git status) isn't applied") {
		t.Errorf("warnings %q", p.Warnings)
	}
	if _, p, _ = plan(t, ", permissions: default"); len(p.Warnings) != 0 {
		t.Errorf("default: warnings %q", p.Warnings)
	}
}

// Reuse of the host Codex's API key: the agent's auth.json is an API key
// login with the placeholder, bound for the API host only (unisolated, in
// a dev container and in a VM alike), and the key itself goes nowhere.
func TestReuseHostAPIKey(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: codex, auth: { codex: { mode: reuse } } }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := spec.Resolve(m, "a")
	meta := func(string) (harness.LoginMeta, bool) {
		return harness.LoginMeta{Kind: harness.KindAPIKey, From: "/home/me/.codex/auth.json"}, true
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home, HostMeta: meta})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Hosts[0] != codex.APIHost || !p.Credentials[0].HostLogin || len(p.Credentials[0].Hosts) != 1 {
		t.Fatalf("credentials %+v", p.Credentials)
	}
	vm, _ := codex.Adapter{}.Configure(harness.Input{Name: "a", Home: home, StateDir: s.StateDir(home), Isolation: harness.IsolationVM, GuestState: "/state", Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}},
		Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) { return meta("") }}})
	if !slices.Equal(vm.Egress, []string{codex.APIHost}) {
		t.Errorf("egress %v", vm.Egress)
	}
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(creds.StoreOf(home, codex.Adapter{}).Token, []byte("sk-proj-REAL-never-in-the-sandbox"), 0o600)
	os.WriteFile(creds.StoreOf(home, codex.Adapter{}).Meta, []byte(`{"agentyard_kind":"api_key","agentyard_from":"/home/me/.codex/auth.json"}`), 0o600)
	r := &render.Renderer{VM: &fakeVM{out: ph + "\n"}, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	a := testkit.ReadJSON(t, filepath.Join(codexHome(s, home), codex.AuthFile))
	if a["auth_mode"] != "apikey" || a["OPENAI_API_KEY"] != ph || a["tokens"] != nil {
		t.Errorf("auth.json %v", a)
	}
	filepath.Walk(s.StateDir(home), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "REAL") {
				t.Errorf("%s holds the host's key", p)
			}
		}
		return nil
	})
	// Unisolated, the same key through the swap proxy.
	in := harness.Input{Name: "a", Home: home, StateDir: s.StateDir(home), Isolation: harness.IsolationNone, Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard"}},
		Auth: harness.AuthInput{Mode: harness.AuthReuse, HostMeta: func() (harness.LoginMeta, bool) { return meta("") }}}
	c, err := codex.Adapter{}.Configure(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Credentials) != 1 || c.Credentials[0].Hosts[0] != codex.APIHost || c.Credentials[0].Prefix != "sk-" || len(c.Credentials[0].Paths) != 0 {
		t.Errorf("unisolated credentials %+v", c.Credentials)
	}
}

// Codex names its files with links followed, and trusts agentyard's hooks by
// that name: with an agentyard home behind a link it asked about them.
func TestHooksTrustedBehindALink(t *testing.T) {
	testkit.NeedSymlinks(t)
	real, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state", "a") // not made yet
	c, err := codex.Adapter{}.Configure(harness.Input{Isolation: harness.IsolationNone, StateDir: state, HookExe: "/x", Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"/x"}}, Auth: harness.AuthInput{Mode: harness.AuthAPIKey, APIKey: "env:X"}})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(real, "state", "a", "codex", codex.HooksFile) + ":stop:0:0"
	want = strings.ReplaceAll(want, `\`, `\\`) // as TOML has them
	for _, f := range c.Files {
		if f.Rel == codex.ConfigFile && !strings.Contains(f.Content, want) {
			t.Errorf("no trust for %s in\n%s", want, f.Content)
		}
	}
}
