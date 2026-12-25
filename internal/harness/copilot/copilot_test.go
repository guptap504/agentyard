package copilot_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/copilot"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

type fakeCreds struct{ n int }

func (f *fakeCreds) Ensure(context.Context, *spec.Spec, *spec.Plan) error { f.n++; return nil }

func setup(t *testing.T, entry string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	home, proj := t.TempDir(), t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: copilot"+entry+" }\n"), "/home/me")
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

func TestPins(t *testing.T) {
	for _, pl := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64", "windows/amd64", "windows/arm64"} {
		a, ok := copilot.Build(copilot.Version, pl)
		if !ok || len(a.SHA256) != 64 || a.URL != "https://github.com/github/copilot-cli/releases/download/v"+copilot.Version+"/"+a.Name {
			t.Errorf("%s: %+v %v", pl, a, ok)
		}
	}
	if _, ok := copilot.Build(copilot.Version, "freebsd/amd64"); ok {
		t.Error("a build for a platform Copilot has none for")
	}
	in := copilot.Adapter{}.Info()
	if in.Version != "1.0.129" || len(in.Artifacts[copilot.Version]) != 6 || len(in.Isolations) != 4 || len(in.HostOS) != 3 {
		t.Errorf("info %+v", in)
	}
}

func TestLayerScript(t *testing.T) {
	s, err := copilot.LayerScript(copilot.Version)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"copilot-linux-x64.tar.gz sha=b505a3226876543e5f24a20fe00916b80ece8d349a78e7ab6d37dcb368bddf87",
		"copilot-linux-arm64.tar.gz sha=cf54443fc1a324fa72eb1a5a94f22f622252b54bf43af7c9d8e892f155ea6701",
		"sha256sum -c -", "COPILOT_AUTO_UPDATE=false", "COPILOT_CACHE_HOME=\"${COPILOT_CACHE_HOME:-/opt/copilot/cache}\"",
		"chown -R agent:agent /opt/copilot/cache", "copilot --version' | grep -F 1.0.129",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("layer script lacks %q:\n%s", want, s)
		}
	}
	if _, err := copilot.LayerScript("0.0.1"); err == nil {
		t.Error("a version with no pin")
	}
	ins, err := copilot.Adapter{}.Install(harness.InstallInput{Version: copilot.Version})
	if err != nil || ins.Host == nil || !strings.Contains(ins.Host.Script, "shasum -a 256") || !strings.Contains(ins.Host.WinScript, "Get-FileHash") || len(ins.Cleanup) != 0 {
		t.Errorf("install %+v %v", ins, err)
	}
}

func TestParseLogin(t *testing.T) {
	const tok = "gho_FAKEtestNOTREAL0123456789"
	for name, in := range map[string]string{
		"bare":   tok + "\n",
		"config": "// User settings belong in settings.json.\n" + `{"authTokens":{"https://github.com:me:github":{"token":"gho_other0123456789"},"https://github.com:me":{"token":"` + tok + `"}},"lastLoggedInUser":{"host":"https://github.com","login":"me"}}`,
	} {
		l, err := copilot.ParseLogin([]byte(in))
		if err != nil || l.AccessToken != tok {
			t.Errorf("%s: %v %v", name, l, err)
		}
	}
	for name, in := range map[string]string{
		"empty":       "",
		"classic":     "ghp_classic0123456789abcdef",
		"not a token": "hello world",
		"no github":   `{"authTokens":{"https://ghe.example:me":{"token":"gho_x0123456789abc"}}}`,
		"broken json": `{"authTokens":`,
	} {
		if l, err := copilot.ParseLogin([]byte(in)); err == nil {
			t.Errorf("%s: got %v", name, l)
		} else if strings.Contains(err.Error(), "ghp_classic0") {
			t.Errorf("%s: the error quotes the token: %v", name, err)
		}
	}
}

func TestAuthMode(t *testing.T) {
	dir := t.TempDir()
	fresh := false
	in := harness.AuthInput{Default: true, HostLogin: func() bool { return fresh }}
	if m, note := copilot.AuthMode(in, dir); m != harness.AuthLogin || note == "" {
		t.Errorf("no host login: %s %q", m, note)
	}
	fresh = true
	if m, _ := copilot.AuthMode(in, dir); m != harness.AuthReuse {
		t.Errorf("a host login: %s", m)
	}
	// A login made in the pane is kept.
	os.MkdirAll(copilot.ConfigDir(dir), 0o700)
	os.WriteFile(filepath.Join(copilot.ConfigDir(dir), copilot.ConfigJSON), []byte("// x\n{\"loggedInUsers\":[{\"login\":\"me\"}]}"), 0o600)
	if m, _ := copilot.AuthMode(in, dir); m != harness.AuthLogin {
		t.Errorf("own login: %s", m)
	}
	if m, _ := copilot.AuthMode(harness.AuthInput{Mode: harness.AuthAPIKey}, dir); m != harness.AuthAPIKey {
		t.Errorf("explicit: %s", m)
	}
}

func TestTranslate(t *testing.T) {
	for _, tc := range []struct {
		event, in string
		want      harness.Event
	}{
		{"sessionStart", `{"sessionId":"s1","source":"new","initialPrompt":"hi"}`, harness.Event{Kind: harness.SessionStart, Source: "startup", SessionID: "s1"}},
		{"sessionStart", `{"source":"resume"}`, harness.Event{Kind: harness.SessionStart, Source: "resume"}},
		{"userPromptSubmitted", `{"prompt":"[a2a · from x · task t-1] do it"}`, harness.Event{Kind: harness.PromptSubmitted, Prompt: "[a2a · from x · task t-1] do it"}},
		{"preToolUse", `{"toolName":"bash","toolArgs":{}}`, harness.Event{Kind: harness.ToolStart, Tool: "bash"}},
		{"preToolUse", `{"toolName":"bash","agentId":"a1"}`, harness.Event{Kind: harness.ToolStart, Tool: "bash", Subagent: true}},
		{"preMcpToolCall", `{"serverName":"agentyard","toolName":"a2a_send_task"}`, harness.Event{Kind: harness.Busy, Tool: "a2a_send_task"}},
		{"postToolUse", `{"toolName":"bash"}`, harness.Event{Kind: harness.ToolEnd, Tool: "bash"}},
		{"postToolUseFailure", `{"toolName":"slow-sleep","error":"MCP error -32001: Request timed out"}`, harness.Event{Kind: harness.ToolEnd, Tool: "slow-sleep", Error: "MCP error -32001: Request timed out"}},
		{"postToolUseFailure", `{"error":{"message":"boom"}}`, harness.Event{Kind: harness.ToolEnd, Error: "boom"}},
		{"errorOccurred", `{"error":{"message":"{\"code\":null,\"message\":\"You have no quota\",\"type\":\"server_error\"}"}}`, harness.Event{Kind: harness.Other, Error: "You have no quota"}},
		{"permissionRequest", `{"toolName":"bash"}`, harness.Event{Kind: harness.Other, Tool: "bash"}},
		{"notification", `{"notification_type":"permission_prompt","title":"Permission needed"}`, harness.Event{Kind: harness.PermissionAsked}},
		{"notification", `{"notification_type":"idle_prompt"}`, harness.Event{Kind: harness.IdleNote}},
		{"agentStop", `{"stopReason":"end_turn"}`, harness.Event{Kind: harness.TurnEnd}},
		{"agentStop", `{"stopReason":"cancelled"}`, harness.Event{Kind: harness.Interrupted}},
		{"preCompact", `{"trigger":"manual"}`, harness.Event{Kind: harness.Compact, Manual: true}},
		{"sessionEnd", `{"reason":"user_exit"}`, harness.Event{Kind: harness.SessionEnd, Reason: "user_exit", UserExit: true}},
		{"subagentStart", `{}`, harness.Event{Kind: harness.Other, Subagent: true}},
		{"errorOccurred", `{"error":{"message":"policy refresh failed"}}`, harness.Event{Kind: harness.Other, Error: "policy refresh failed"}},
	} {
		name, _, evs := copilot.Translate(tc.event, json.RawMessage(tc.in))
		tc.want.Name = tc.event
		if name != tc.event || len(evs) != 1 || evs[0] != tc.want {
			t.Errorf("%s %s: %s %+v, want %+v", tc.event, tc.in, name, evs, tc.want)
		}
	}
	if name, _, evs := copilot.Translate("", json.RawMessage(`{}`)); name != "" || evs != nil {
		t.Errorf("no name: %s %v", name, evs)
	}
}

func TestReply(t *testing.T) {
	if r := copilot.Reply("sessionStart", "the brief", "be terse"); r != `{"additionalContext":"the brief\n\nbe terse"}` {
		t.Errorf("sessionStart: %s", r)
	}
	if r := copilot.Reply("userPromptSubmitted", "", ""); r != "" {
		t.Errorf("an unchanged mesh: %q", r)
	}
	if r := copilot.Reply("preToolUse", "the brief", ""); r != "" {
		t.Errorf("preToolUse: %q", r)
	}
}

func TestBriefAndTools(t *testing.T) {
	if b := copilot.Brief("Use a2a_send_task, then a2a_reply; agentyard_open_tab and canvas_write too. AGENTYARD_SOCK stays."); b !=
		"Use agentyard-a2a_send_task, then agentyard-a2a_reply; agentyard-agentyard_open_tab and agentyard-canvas_write too. AGENTYARD_SOCK stays." {
		t.Errorf("brief %q", b)
	}
	d := "wait=true (the default): the call waits. If the peer takes longer than about 2 minutes, Claude Code moves the call to the background.\n\n" +
		"Ending a wait (Esc, stopping the background task, the timeout) never stops it. Only a2a_cancel_task stops it."
	got, schema := copilot.Tool("a2a_send_task", d, []byte(`{"task_id":"t. Never Claude Code's background task id."}`))
	if strings.Contains(got, "Claude") || !strings.Contains(got, "(Esc Esc, the timeout)") || !strings.Contains(got, "agentyard-a2a_cancel_task") || strings.Contains(string(schema), "Claude") {
		t.Errorf("tool %q %s", got, schema)
	}
	if got, _ := copilot.Tool("a2a_get_task", "Status. Claude Code's own background task ids (x) are not ids. With no task_id, it lists.", nil); got != "Status. With no task_id, it lists." {
		t.Errorf("get_task %q", got)
	}
}

// Render keeps what Copilot and the user left in its home: settings it
// doesn't own, its own state in config.json, other hook files; it owns
// mcpServers and its instructions file.
func TestRenderMerges(t *testing.T) {
	s, p, home := setup(t, ", auth: { copilot: { mode: login } }, instructions: \"Reply with diffs.\", mcp: { linear: { url: \"https://mcp.linear.app/mcp\" }, fs: { command: [mcp-fs, /workspace], env: { A: b } } }")
	dir := copilot.ConfigDir(s.StateDir(home))
	os.MkdirAll(filepath.Join(dir, "hooks"), 0o700)
	os.WriteFile(filepath.Join(dir, copilot.Settings), []byte(`{"theme":"dark","model":"old","copilotUrl":"https://x","ide":{"autoConnect":true,"openDiffOnEdit":false}}`), 0o600)
	os.WriteFile(filepath.Join(dir, copilot.ConfigJSON), []byte("// User settings belong in settings.json.\n"+`{"trustedFolders":["/peers/x"],"firstLaunchAt":"2026-12-01","loggedInUsers":[{"login":"me"}]}`), 0o600)
	os.WriteFile(filepath.Join(dir, "hooks", "mine.json"), []byte(`{"version":1,"hooks":{}}`), 0o600)
	os.WriteFile(filepath.Join(dir, copilot.MCPFile), []byte(`{"mcpServers":{"added":{"command":"x"}},"other":1}`), 0o600)
	r := &render.Renderer{Home: home}
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	st := readJSON(t, filepath.Join(dir, copilot.Settings))
	ide := st["ide"].(map[string]any)
	if st["theme"] != "dark" || st["autoUpdate"] != false || st["remoteExport"] != false || st["connectors"] != false || ide["autoConnect"] != false || ide["openDiffOnEdit"] != false {
		t.Errorf("settings %v", st)
	}
	if _, ok := st["model"]; ok {
		t.Errorf("a model the spec doesn't name: %v", st)
	}
	if _, ok := st["copilotUrl"]; ok {
		t.Errorf("login mode kept a copilotUrl: %v", st)
	}
	cfg := readJSON(t, filepath.Join(dir, copilot.ConfigJSON))
	if tf := cfg["trustedFolders"].([]any); !slices.Contains(tf, any("/peers/x")) || !slices.Contains(tf, any("/workspace")) || cfg["firstLaunchAt"] == nil || cfg["loggedInUsers"] == nil {
		t.Errorf("config %v", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks", "mine.json")); err != nil {
		t.Error("the user's hook file is gone")
	}
	hooks := readJSON(t, filepath.Join(dir, copilot.HooksFile))
	if hooks["version"] != float64(1) || len(hooks["hooks"].(map[string]any)) != len(copilot.HookEvents) {
		t.Errorf("hooks %v", hooks)
	}
	mcp := readJSON(t, filepath.Join(dir, copilot.MCPFile))
	servers := mcp["mcpServers"].(map[string]any)
	if servers["added"] != nil || mcp["other"] == nil || servers["agentyard"].(map[string]any)["timeout"] != float64(1800000) {
		t.Errorf("mcp %v", mcp)
	}
	if l := servers["linear"].(map[string]any); l["url"] != "https://mcp.linear.app/mcp" || l["type"] != "http" {
		t.Errorf("linear %v", l)
	}
	if fs := servers["fs"].(map[string]any); fs["command"] != "mcp-fs" || fs["env"].(map[string]any)["A"] != "b" {
		t.Errorf("fs %v", fs)
	}
	md, _ := os.ReadFile(filepath.Join(dir, copilot.InstructionsFile))
	if !strings.HasPrefix(string(md), copilot.InstructionsHeader) || !strings.Contains(string(md), "Reply with diffs.") {
		t.Errorf("instructions %q", md)
	}

	// The spec drops its instructions: ours go, a user's own stays.
	s, p, _ = setupAt(t, home, s.Path, ", auth: { copilot: { mode: login } }")
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, copilot.InstructionsFile)); !os.IsNotExist(err) {
		t.Error("the old instructions are still there")
	}
	os.WriteFile(filepath.Join(dir, copilot.InstructionsFile), []byte("mine"), 0o600)
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, copilot.InstructionsFile)); string(b) != "mine" {
		t.Errorf("the user's instructions: %q", b)
	}
}

func setupAt(t *testing.T, home, proj, entry string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: copilot"+entry+" }\n"), "/home/me")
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

// In a VM with a reused login, Copilot is told the account's own API
// endpoint (the host's lookup); one that isn't a Copilot API host is
// never used. The real token is nowhere in the state dir.
func TestRenderVMEndpoint(t *testing.T) {
	s, p, home := setup(t, ", auth: { copilot: { mode: reuse } }")
	st := creds.StoreOf(home, copilot.Adapter{})
	os.MkdirAll(filepath.Dir(st.Token), 0o700)
	os.WriteFile(st.Token, []byte("gho_REALtokenNEVERinTHEvm0123"), 0o600)
	os.WriteFile(st.Meta, []byte(`{"agentyard_api":"https://api.business.githubcopilot.com"}`), 0o600)
	fc := &fakeCreds{}
	r := &render.Renderer{Creds: fc, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	dir := copilot.ConfigDir(s.StateDir(home))
	if u := readJSON(t, filepath.Join(dir, copilot.Settings))["copilotUrl"]; u != "https://api.business.githubcopilot.com" {
		t.Errorf("copilotUrl %v", u)
	}
	os.WriteFile(st.Meta, []byte(`{"agentyard_api":"https://evil.example"}`), 0o600)
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if u := readJSON(t, filepath.Join(dir, copilot.Settings))["copilotUrl"]; u != "https://"+copilot.APIIndividual {
		t.Errorf("copilotUrl %v", u)
	}
	filepath.Walk(s.StateDir(home), func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "gho_REAL") {
				t.Errorf("%s holds the token", path)
			}
		}
		return nil
	})
}

// With an API key in a VM there's no login to look the endpoint up
// from: an individual plan's, unless mesh.yaml names a business or
// enterprise one (which a reused login's lookup doesn't replace either).
// Only a Copilot API endpoint may be named, and only for Copilot.
func TestConfiguredEndpoint(t *testing.T) {
	s, p, home := setup(t, ", auth: { copilot: { api_key: keychain:pat } }")
	r := &render.Renderer{Creds: &fakeCreds{}, Home: home}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	dir := copilot.ConfigDir(s.StateDir(home))
	if u := readJSON(t, filepath.Join(dir, copilot.Settings))["copilotUrl"]; u != copilot.DefaultEndpoint {
		t.Errorf("api key, no endpoint: copilotUrl %v", u)
	}
	for _, entry := range []string{
		", auth: { copilot: { api_key: keychain:pat, endpoint: https://api.business.githubcopilot.com } }",
		", auth: { copilot: { mode: reuse, endpoint: 'https://api.business.githubcopilot.com/' } }",
	} {
		s, p, home := setup(t, entry)
		if s.Auth.Endpoint == "" {
			t.Fatalf("%s: no endpoint in the spec", entry)
		}
		st := creds.StoreOf(home, copilot.Adapter{})
		os.MkdirAll(filepath.Dir(st.Token), 0o700)
		os.WriteFile(st.Meta, []byte(`{"agentyard_api":"https://api.enterprise.githubcopilot.com"}`), 0o600)
		r := &render.Renderer{Creds: &fakeCreds{}, Home: home}
		if err := r.Render(context.Background(), s, p, true); err != nil {
			t.Fatal(err)
		}
		if u := readJSON(t, filepath.Join(copilot.ConfigDir(s.StateDir(home)), copilot.Settings))["copilotUrl"]; u != "https://api.business.githubcopilot.com" {
			t.Errorf("%s: copilotUrl %v", entry, u)
		}
	}
	for _, entry := range []string{
		"projects:\n  a: { path: /p, harness: copilot, auth: { copilot: { api_key: keychain:pat, endpoint: https://evil.example } } }\n",
		"projects:\n  a: { path: /p, harness: copilot, auth: { copilot: { api_key: keychain:pat, endpoint: 'http://api.business.githubcopilot.com' } } }\n",
		"projects:\n  a: { path: /p, auth: { claude: { mode: reuse, endpoint: https://api.business.githubcopilot.com } } }\n",
	} {
		if _, err := config.ParseMesh("mesh.yaml", []byte(entry), "/home/me"); err == nil || !strings.Contains(err.Error(), "endpoint") {
			t.Errorf("%q: %v", entry, err)
		}
	}
}

// ServeGitHub passes the agent's request under Copilot's paths through
// to GitHub as it is, with the real token in place of the placeholder;
// only Copilot's paths are routed to it.
func TestServeGitHub(t *testing.T) {
	const real = "gho_REALtoken0123456789"
	var got *http.Request
	var gotBody string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, gotBody = r.Clone(context.Background()), string(b)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Github-Request-Id", "abc")
		io.WriteString(w, `{"endpoints":{"api":"https://api.individual.githubcopilot.com"},"copilot_plan":"individual"}`)
	}))
	defer gh.Close()
	old := copilot.GitHubURL
	copilot.GitHubURL = gh.URL
	defer func() { copilot.GitHubURL = old }()

	for _, method := range []string{"GET", "POST"} {
		req := httptest.NewRequest(method, "https://"+copilot.AnswerHost+"/copilot/mcp_registry?x=1", strings.NewReader("hi"))
		req.Header.Set("Authorization", "Bearer gho_smphplaceholder")
		req.Header.Set("Proxy-Authorization", "Basic c2Vzc2lvbg==")
		req.Header.Set("X-Custom", "kept")
		w := httptest.NewRecorder()
		copilot.ServeGitHub(w, req, []byte(real), gh.Client())
		if w.Code != 200 || got.Method != method || got.Header.Get("Authorization") != "Bearer "+real || got.URL.RequestURI() != "/copilot/mcp_registry?x=1" ||
			gotBody != "hi" || got.Header.Get("X-Custom") != "kept" || got.Header.Get("Proxy-Authorization") != "" {
			t.Errorf("%s: %d auth %q uri %q body %q headers %v", method, w.Code, got.Header.Get("Authorization"), got.URL.RequestURI(), gotBody, got.Header)
		}
		if w.Header().Get("X-Github-Request-Id") != "abc" || !strings.Contains(w.Body.String(), "individual") {
			t.Errorf("%s answer: %v %q", method, w.Header(), w.Body)
		}
	}
	// "token" stays the scheme Copilot used.
	req := httptest.NewRequest("GET", "https://"+copilot.AnswerHost+"/copilot_internal/user", nil)
	req.Header.Set("Authorization", "token gho_smphplaceholder")
	copilot.ServeGitHub(httptest.NewRecorder(), req, []byte(real), gh.Client())
	if got.Header.Get("Authorization") != "token "+real {
		t.Errorf("scheme: %q", got.Header.Get("Authorization"))
	}
	// Only Copilot's paths of api.github.com are routed here.
	var paths []string
	for _, a := range (copilot.Adapter{}).Auth().Answers {
		if a.Host != copilot.AnswerHost {
			t.Errorf("answer for %s", a.Host)
		}
		paths = append(paths, a.Path)
	}
	if !slices.Equal(paths, []string{"/copilot_internal", "/copilot"}) {
		t.Errorf("answered paths %q", paths)
	}

	// Lookup: the account's endpoint and plan.
	copilot.LookupClient = gh.Client()
	m, err := copilot.Lookup(context.Background(), real)
	if err != nil || m.API != "https://api.individual.githubcopilot.com" || m.SubscriptionType != "individual" || got.Header.Get("Authorization") != "Bearer "+real {
		t.Errorf("lookup %+v %v", m, err)
	}
}

func TestLaunch(t *testing.T) {
	_, p, _ := setup(t, ", permissions: { allow: [\"shell(git:*)\"] }")
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "copilot")
	want := []string{"copilot", "--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps", "--allow-tool", "agentyard", "--allow-tool", "shell(git:*)", "-i", spec.EnvelopeArg}
	if i < 0 || !slices.Equal(argv[i:], want) {
		t.Errorf("launch %v", argv)
	}
	if !p.Launch.Continues(append(p.Launch.Argv, "--continue")) || p.Launch.PromptFlag != "-i" {
		t.Errorf("launch %+v", p.Launch)
	}
}

func TestHasConversation(t *testing.T) {
	dir := t.TempDir()
	if (copilot.Adapter{}).HasConversation(dir, "") {
		t.Error("an empty state dir")
	}
	os.MkdirAll(filepath.Join(copilot.ConfigDir(dir), "session-state", "abc"), 0o700)
	os.WriteFile(filepath.Join(copilot.ConfigDir(dir), "session-state", "abc", "events.jsonl"), []byte("{}\n"), 0o600)
	if !(copilot.Adapter{}).HasConversation(dir, "") {
		t.Error("a session")
	}
}

// Rate limited, Copilot 1.0.129 asks "Switch to Copilot Fusion mode?" with
// a status that says blocked and no hook: the agent waits for the user.
func TestADialogWithNoHookBlocks(t *testing.T) {
	at := func(s int) time.Time { return time.Unix(int64(s), 0) }
	m := state.New()
	m.Apply(state.Event{Event: harness.Event{Kind: harness.PromptSubmitted}, At: at(1)})
	m.Apply(state.OSC{State: "blocked", Kind: "question", At: at(60), BlocksAlone: copilot.Adapter{}.Status().BlocksAlone})
	if got := m.State(at(90)); got != state.Blocked {
		t.Errorf("%s, want blocked", got)
	}
}
