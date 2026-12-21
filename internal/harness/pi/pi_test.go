package pi_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/pi"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testpath"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// fakeAccess is a made-up Anthropic OAuth token: no real login is used.
const (
	fakeAccess  = "sk-ant-oat01-FAKE-access-token-not-real-0123456789"
	fakeRefresh = "sk-ant-ort01-FAKE-refresh-token-not-real-9876543210"
)

type fakeVM struct{ calls [][]string }

func (f *fakeVM) Output(_ context.Context, name string, _ smolvm.ExecOpts, argv []string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, argv...))
	return []byte("SMOL_PLACEHOLDER_PI_0123456789ABCDEF\n"), nil
}

type fakeCreds struct{ n int }

func (f *fakeCreds) Ensure(context.Context, *spec.Spec, *spec.Plan) error { f.n++; return nil }

type fixture struct {
	home, proj string
	env        spec.Env
}

func plan(t *testing.T, iso, entry string) (*spec.Spec, *spec.Plan, fixture) {
	t.Helper()
	f := fixture{home: t.TempDir(), proj: t.TempDir()}
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+f.proj+", harness: pi"+entry+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	f.env = spec.Env{Dir: f.home, TZ: "UTC", HostLogin: func(string) bool { return false }}
	switch iso {
	case harness.IsolationContainer:
		f.env.Container = &spec.ContainerEnv{Engine: "/usr/bin/docker", Linux: true, UID: 1000, GID: 1000}
	case harness.IsolationGVisor:
		f.env.GVisor = &spec.GVisorEnv{Runsc: "/h/runtime/gvisor/20261214/runsc", Root: "/h/runtime/gvisor/state", Arch: "amd64"}
	case harness.IsolationNone:
		f.env.Isolation, f.env.HostExe, f.env.UserHome = spec.IsolationNone, "/opt/agentyard/bin/agentyard", f.home
	}
	if iso != harness.IsolationVM && iso != harness.IsolationNone {
		s.Isolation = iso
	}
	p, err := spec.PlanSpawn(s, f.env)
	if err != nil {
		t.Fatal(err)
	}
	return s, p, f
}

// view is the part of a plan pi's adapter decides.
type view struct {
	AuthMode    string            `json:"auth_mode"`
	AuthNote    string            `json:"auth_note,omitempty"`
	Credentials []spec.Credential `json:"credentials"`
	Files       []file            `json:"files"`
	Launch      []string          `json:"launch"`
	Continue    []string          `json:"continue"`
	Keep        []string          `json:"keep,omitempty"`
	Create      []string          `json:"create,omitempty"` // a VM's env, egress and credential flags
}

type file struct {
	Rel, Merge, Purpose string
	Content             string `json:",omitempty"`
}

func viewOf(p *spec.Plan) view {
	v := view{AuthMode: p.AuthMode, AuthNote: p.AuthNote, Credentials: p.Credentials, Launch: p.Launch.Argv, Continue: p.Launch.Continue, Keep: p.Launch.Keep}
	for _, f := range p.Render {
		rel, _ := filepath.Rel(p.HarnessHome, f.Path)
		c := f.Content
		if strings.HasSuffix(rel, ".ts") {
			c = "" // the extension, checked on its own
		}
		v.Files = append(v.Files, file{Rel: filepath.ToSlash(rel), Merge: f.Merge, Purpose: f.Purpose, Content: c})
	}
	for _, r := range p.Instance.Recreate {
		for i := 0; i+1 < len(r.Argv); i++ {
			switch r.Argv[i] {
			case "-e", "--allow-host", "--secret-file", "--credential":
				if !strings.HasPrefix(r.Argv[i+1], "GIT_") && !strings.HasPrefix(r.Argv[i+1], "AGENTYARD_PATH") {
					v.Create = append(v.Create, r.Argv[i]+" "+r.Argv[i+1])
				}
			}
		}
	}
	return v
}

// TestPlanGolden is pi's plan in every isolation and auth mode.
func TestPlanGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the golden plans have Unix paths")
	}
	modes := []struct{ name, entry string }{
		{"reuse", ", auth: { pi: { mode: reuse } }"},
		{"api_key", ", model: anthropic/claude-sonnet-5-5, auth: { pi: { api_key: \"env:PI_IT_KEY\" } }"},
		{"api_key-openai", ", model: openai/gpt-5.5, auth: { pi: { api_key: \"env:PI_IT_KEY\" } }"},
		{"login", ", auth: { pi: { mode: login } }"},
		{"default", ", instructions: \"Answer tersely.\", permissions: { allow: [\"Bash(git *)\"] }"},
	}
	for _, iso := range []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone} {
		t.Run(iso, func(t *testing.T) {
			out := map[string]view{}
			var homes []fixture
			for _, m := range modes {
				_, p, f := plan(t, iso, m.entry)
				out[m.name] = viewOf(p)
				homes = append(homes, f)
			}
			b, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got := string(b) + "\n"
			for _, f := range homes {
				got = strings.ReplaceAll(got, f.proj, "$PROJECT")
				got = strings.ReplaceAll(got, f.home, "$HOME")
			}
			path := filepath.Join("testdata", "plan-"+iso+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("plan differs from %s (go test -update rewrites it):\n%s", path, got)
			}
		})
	}
}

func TestPins(t *testing.T) {
	in := pi.Adapter{}.Info()
	if in.Version != pi.Version || len(in.Artifacts[pi.Version]) != 6 {
		t.Fatalf("info %s %v", in.Version, in.Artifacts)
	}
	for pl, a := range in.Artifacts[pi.Version] {
		if !strings.HasPrefix(a.URL, "https://github.com/earendil-works/pi/releases/download/v1.10.0/pi-") || len(a.SHA256) != 64 || !strings.HasSuffix(a.URL, a.Name) {
			t.Errorf("%s: %+v", pl, a)
		}
	}
	ins, err := pi.Adapter{}.Install(harness.InstallInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sha256sum -c", "pi-linux-x64.tar.gz", "pi-linux-arm64.tar.gz", "PI_OFFLINE=1", "fd-find", "grep -Fx 1.10.0"} {
		if !strings.Contains(ins.Template, want) {
			t.Errorf("template lacks %q:\n%s", want, ins.Template)
		}
	}
	if ins.Host == nil || !strings.Contains(ins.Host.Script, "shasum -a 256") || !strings.Contains(ins.Host.WinScript, "Get-FileHash") {
		t.Errorf("host install %+v", ins.Host)
	}
	if _, err := (pi.Adapter{}).Install(harness.InstallInput{Version: "0.1.0"}); err == nil {
		t.Error("an unpinned version installed")
	}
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

// Render in a VM: agentyard's keys merged in, the user's kept, and no
// secret anywhere: auth.json's key is the placeholder's template.
func TestRenderReuse(t *testing.T) {
	s, p, f := plan(t, harness.IsolationVM, ", auth: { pi: { mode: reuse } }, instructions: \"Be brief.\"")
	cfg := pi.ConfigDir(s.StateDir(f.home))
	os.MkdirAll(filepath.Join(cfg, "extensions"), 0o700)
	os.WriteFile(filepath.Join(cfg, pi.Settings), []byte(`{"defaultModel":"mine","quietStartup":false}`), 0o600)
	os.WriteFile(filepath.Join(cfg, pi.MCPFile), []byte(`{"mcpServers":{"old":{"command":"x"}},"other":1}`), 0o600)
	// A login made in the pane: OpenAI's stays, Anthropic's is moved aside.
	os.WriteFile(filepath.Join(cfg, pi.AuthFile), []byte(`{"openai-codex":{"type":"oauth","access":"x","refresh":"y","expires":1},"anthropic":{"type":"oauth","access":"pane","refresh":"pane-r","expires":2}}`), 0o600)
	os.MkdirAll(filepath.Join(f.home, "secrets"), 0o700)
	os.WriteFile(creds.StoreOf(f.home, pi.Adapter{}).Token, []byte("REAL-token-never-in-the-vm"), 0o600)
	vm, fc := &fakeVM{}, &fakeCreds{}
	r := &render.Renderer{VM: vm, Creds: fc, Home: f.home, Now: func() time.Time { return time.Unix(1797595200, 0) }}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if fc.n != 1 || len(vm.calls) != 0 {
		t.Errorf("creds %d, vm calls %v (the placeholder is never read: pi reads it from the environment)", fc.n, vm.calls)
	}
	st := readJSON(t, filepath.Join(cfg, pi.Settings))
	if st["defaultModel"] != "mine" || st["quietStartup"] != true || st["defaultProjectTrust"] != "always" {
		t.Errorf("settings %v", st)
	}
	mcp := readJSON(t, filepath.Join(cfg, pi.MCPFile))
	srv := mcp["mcpServers"].(map[string]any)
	ay, _ := srv["agentyard"].(map[string]any)
	if _, old := srv["old"]; old || ay == nil || ay["exposure"] != "direct" || ay["timeout"] != 3600.0 || mcp["other"] != 1.0 {
		t.Errorf("mcp.json %v", mcp)
	}
	if env := ay["env"].(map[string]any); env["AGENTYARD_HARNESS"] != "pi" {
		t.Errorf("mcp env %v", env)
	}
	auth := readJSON(t, filepath.Join(cfg, pi.AuthFile))
	an := auth["anthropic"].(map[string]any)
	if an["type"] != "api_key" || an["key"] != "sk-ant-oat01-${AGENTYARD_PI_TOKEN}" || auth["openai-codex"] == nil {
		t.Errorf("auth.json %v", auth)
	}
	if bk := readJSON(t, filepath.Join(cfg, pi.LoginBackup)); bk["anthropic"].(map[string]any)["access"] != "pane" {
		t.Errorf("the pane's login wasn't moved aside: %v", bk)
	}
	ext, err := os.ReadFile(filepath.Join(cfg, pi.Extension))
	if err != nil || !strings.Contains(string(ext), `const AGENTYARD: string = "/opt/agentyard/agentyard"`) || strings.Contains(string(ext), "__ASK__") {
		t.Errorf("extension: %v\n%.400s", err, ext)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg, pi.Instructions)); !strings.HasPrefix(string(b), pi.InstructionsHeader) || !strings.Contains(string(b), "Be brief.") {
		t.Errorf("AGENTS.md %q", b)
	}
	filepath.Walk(s.StateDir(f.home), func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "REAL-token") {
				t.Errorf("%s holds the token", path)
			}
			if testpath.UnixModes && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode %v", path, fi.Mode())
			}
		}
		return nil
	})

	// Then login: agentyard's entry goes, the pane's logins stay, and the
	// default sticks to what the state dir holds.
	s2, p2, _ := planAt(t, f, ", auth: { pi: { mode: login } }")
	if err := r.Render(context.Background(), s2, p2, false); err != nil {
		t.Fatal(err)
	}
	auth = readJSON(t, filepath.Join(cfg, pi.AuthFile))
	if _, ok := auth["anthropic"]; ok || auth["openai-codex"] == nil {
		t.Errorf("auth.json after login: %v", auth)
	}
	if _, err := os.Stat(filepath.Join(cfg, pi.Instructions)); err == nil {
		t.Error("AGENTS.md kept after the spec dropped its instructions")
	}
	if mode, _ := pi.AuthMode(harness.AuthInput{Mode: harness.AuthReuse, Default: true}, s.StateDir(f.home)); mode != harness.AuthLogin {
		t.Errorf("a pane login in the state dir: default %s", mode)
	}
}

func planAt(t *testing.T, f fixture, entry string) (*spec.Spec, *spec.Plan, fixture) {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+f.proj+", harness: pi"+entry+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, "a")
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, f.env)
	if err != nil {
		t.Fatal(err)
	}
	return s, p, f
}

func TestAuthModeDefault(t *testing.T) {
	dir := t.TempDir()
	fresh := true
	in := harness.AuthInput{Mode: harness.AuthReuse, Default: true, HostLogin: func() bool { return fresh }}
	if m, note := pi.AuthMode(in, dir); m != harness.AuthReuse || note == "" {
		t.Errorf("fresh host login: %s %q", m, note)
	}
	fresh = false
	if m, _ := pi.AuthMode(in, dir); m != harness.AuthLogin {
		t.Errorf("no host login: %s", m)
	}
	os.MkdirAll(pi.ConfigDir(dir), 0o700)
	os.WriteFile(filepath.Join(pi.ConfigDir(dir), pi.AuthFile), []byte(`{"anthropic":{"type":"api_key","key":"sk-ant-oat01-${AGENTYARD_PI_TOKEN}"}}`), 0o600)
	if m, _ := pi.AuthMode(in, dir); m != harness.AuthReuse {
		t.Errorf("agentyard's entry in the state dir: %s", m)
	}
	if m, _ := pi.AuthMode(harness.AuthInput{Mode: harness.AuthAPIKey}, dir); m != harness.AuthAPIKey {
		t.Errorf("explicit: %s", m)
	}
}

func TestParseLogin(t *testing.T) {
	l, err := pi.ParseLogin([]byte(`{"anthropic":{"type":"oauth","access":"` + fakeAccess + `","refresh":"` + fakeRefresh + `","expires":1797595200000},"openai":{"type":"api_key","key":"sk-x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if l.AccessToken != strings.TrimPrefix(fakeAccess, pi.TokenPrefix) || l.ExpiresAt != 1797595200000 {
		t.Errorf("login %+v / %d", l, l.ExpiresAt)
	}
	if strings.Contains(l.String()+l.GoString(), "FAKE") {
		t.Error("the login prints its token")
	}
	for _, bad := range []string{`{}`, `{"anthropic":{"type":"api_key","key":"sk-ant-api03-x"}}`, `{"anthropic":{"type":"oauth","access":""}}`, `{"anthropic":{"type":"oauth","access":"sk-ant-oat01-"}}`, `{"anthropic":{"type":"oauth","access":"other-shape"}}`, `nope`} {
		if _, err := pi.ParseLogin([]byte(bad)); err == nil {
			t.Errorf("%s: no error", bad)
		} else if strings.Contains(err.Error(), "other-shape") || strings.Contains(err.Error(), "sk-ant-api03-x") {
			t.Errorf("%s: the error quotes the secret: %v", bad, err)
		}
	}
	if _, err := pi.ParseLogin([]byte(`{}`)); !strings.Contains(err.Error(), harness.ErrNoLogin.Error()) {
		t.Errorf("no anthropic login: %v", err)
	}
}

func TestTranslate(t *testing.T) {
	for _, tc := range []struct {
		event, input string
		want         harness.Event
	}{
		{"session_start", `{"reason":"startup"}`, harness.Event{Kind: harness.SessionStart, Source: "startup", Reason: "startup"}},
		{"session_start", `{"reason":"new"}`, harness.Event{Kind: harness.SessionStart, Source: "clear", Reason: "new"}},
		{"input", `{"text":"[a2a · from x · task t-1] hi","source":"interactive"}`, harness.Event{Kind: harness.PromptSubmitted, Prompt: "[a2a · from x · task t-1] hi"}},
		{"agent_start", `{}`, harness.Event{Kind: harness.Busy}},
		{"tool_execution_start", `{"toolName":"bash"}`, harness.Event{Kind: harness.ToolStart, Tool: "bash"}},
		{"tool_execution_start", `{"toolName":"read","nested":true}`, harness.Event{Kind: harness.ToolStart, Tool: "read", Subagent: true}},
		{"tool_execution_end", `{"toolName":"bash","isError":true}`, harness.Event{Kind: harness.ToolEnd, Tool: "bash", Error: "the tool failed"}},
		{"ui_prompt_start", `{"kind":"confirm","title":"Allow bash?"}`, harness.Event{Kind: harness.PermissionAsked}},
		{"ui_prompt_start", `{"kind":"select"}`, harness.Event{Kind: harness.Question}},
		{"ui_prompt_end", `{}`, harness.Event{Kind: harness.PermissionAnswered}},
		{"agent_settled", `{"aborted":false,"outcome":"completed"}`, harness.Event{Kind: harness.TurnEnd}},
		{"agent_settled", `{"aborted":true,"outcome":"aborted"}`, harness.Event{Kind: harness.Interrupted}},
		{"agent_settled", `{"outcome":"error","error":"401 invalid x-api-key"}`, harness.Event{Kind: harness.Error, Error: "401 invalid x-api-key"}},
		{"session_compact", `{"reason":"manual"}`, harness.Event{Kind: harness.Compact, Manual: true, Done: true, Reason: "manual"}},
		{"session_shutdown", `{"reason":"quit"}`, harness.Event{Kind: harness.SessionEnd, UserExit: true, Reason: "quit"}},
		{"session_shutdown", `{"reason":"new"}`, harness.Event{Kind: harness.SessionEnd, Continues: true, Reason: "new"}},
		{"", `{"hook_event_name":"agent_start"}`, harness.Event{Kind: harness.Busy, Name: "agent_start"}},
	} {
		name, _, evs := pi.Translate(tc.event, json.RawMessage(tc.input))
		want := tc.want
		if want.Name == "" {
			want.Name = tc.event
		}
		if len(evs) != 1 || evs[0] != want || name != want.Name {
			t.Errorf("%s %s: %s %+v, want %+v", tc.event, tc.input, name, evs, want)
		}
	}
	if name, _, evs := pi.Translate("", json.RawMessage(`[]`)); name != "" || evs != nil {
		t.Errorf("no name: %s %v", name, evs)
	}
	if pi.Reply("session_start", "brief", "") != "brief" || pi.Reply("input", "", "") != "" || pi.Reply("agent_start", "brief", "") != "" {
		t.Error("Reply")
	}
}

func TestSessionsAndContinue(t *testing.T) {
	if got := pi.SessionDir("/workspace"); got != "--workspace--" {
		t.Errorf("SessionDir = %s", got)
	}
	if got := pi.SessionDir(`C:\Users\me\code`); got != "--C--Users-me-code--" {
		t.Errorf("SessionDir(windows) = %s", got)
	}
	state := t.TempDir()
	if (pi.Adapter{}).HasConversation(state, "/workspace") {
		t.Error("a conversation in an empty state dir")
	}
	dir := filepath.Join(pi.ConfigDir(state), "sessions", "--workspace--")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "2026-12-21T10-00-00_x.jsonl"), []byte("{}\n"), 0o600)
	if !(pi.Adapter{}).HasConversation(state, "/workspace") {
		t.Error("no conversation found")
	}
	l := harness.Launch{Continue: pi.Continue, PromptFlag: pi.PromptFlag}
	argv := []string{"pi", "--model", "m", pi.PromptFlag, harness.Envelope}
	if got := strings.Join(l.Fill(argv, "", true), " "); got != "pi --model m --continue" {
		t.Errorf("no envelope: %s", got)
	}
	if got := l.Fill(argv, "[a2a] hi", false); !slices.Equal(got, []string{"pi", "--model", "m", "--", "[a2a] hi"}) {
		t.Errorf("envelope: %q", got)
	}
}

func TestExtensionSource(t *testing.T) {
	src := pi.ExtensionSource(`C:\agentyard "x"\agentyard.exe`, true, []string{"Bash(git *)"})
	for _, want := range []string{`const AGENTYARD: string = "C:\\agentyard \"x\"\\agentyard.exe";`, "const ASK: boolean = true;", `const ALLOW: string[] = ["Bash(git *)"];`, `"guest", "hook", "--harness", "pi"`} {
		if !strings.Contains(src, want) {
			t.Errorf("extension lacks %s", want)
		}
	}
	if strings.Contains(src, "__AGENTYARD__") || strings.Contains(src, "__ASK__") || strings.Contains(src, "__ALLOW__") {
		t.Error("a placeholder left in the extension")
	}
	for _, ev := range pi.HookEvents {
		if !strings.Contains(src, `hook("`+ev+`"`) {
			t.Errorf("the extension doesn't report %s", ev)
		}
	}
	if src := pi.ExtensionSource("/a", false, nil); !strings.Contains(src, "const ALLOW: string[] = [];") {
		t.Error("nil allow list")
	}
}

func TestToolDescriptions(t *testing.T) {
	d := "x\n\nwait=true (the default): the call waits. If the peer takes longer than about 2 minutes, Claude Code moves the call to the background and so on.\n\n" +
		"Ending a wait (Esc, stopping the background task, the timeout) never stops it."
	got, schema := pi.Tool("a2a_send_task", d, []byte(`{"d":"t-1. Never Claude Code's background task id."}`))
	if strings.Contains(got, "Claude Code") || strings.Contains(string(schema), "Claude Code") || !strings.Contains(got, "pi shows it as a running tool") {
		t.Errorf("send_task: %s / %s", got, schema)
	}
	got, _ = pi.Tool("a2a_get_task", "Status. Claude Code's own background task ids (random) are not ours. With no task_id, it lists.", nil)
	if got != "Status. With no task_id, it lists." {
		t.Errorf("get_task: %s", got)
	}
}

// pi 1.10's box as seen on wtt: no mark, the cursor at column 1, pi's own
// reverse-video cursor in an empty line.
func TestReadBox(t *testing.T) {
	r := "\x1b[38;5;6m" + strings.Repeat("─", 60)
	work := "\x1b[38;5;6m── ⠏ Working " + strings.Repeat("─", 50)
	foot := []string{"\x1b[2m\x1b[39m/workspace\x1b[0m", "\x1b[2m0.0%/1.0M (auto)          claude-sonnet-5-5 • medium"}
	for _, tc := range []struct {
		name     string
		lines    []string
		row, col int
		state    string
		text     string
	}{
		{"empty", []string{"", r, "\x1b[7m\x1b[39m \x1b[0m", r}, 3, 1, harness.BoxEmpty, ""},
		{"cursor unknown", []string{"", r, "\x1b[7m \x1b[0m", r}, 0, 0, harness.BoxEmpty, ""},
		{"typed", []string{"", r, "\x1b[39mhello world\x1b[7m \x1b[0m", r}, 3, 12, harness.BoxText, "hello world"},
		{"working", []string{"", work, "\x1b[7m\x1b[39m \x1b[0m", r}, 3, 1, harness.BoxEmpty, ""},
		{"cursor elsewhere", []string{"", r, "\x1b[7m\x1b[39m \x1b[0m", r}, 3, 9, harness.BoxNone, ""},
		{"a dialog", []string{"", r, " Allow bash?", " echo hi", " → Yes", "   No", r}, 0, 0, harness.BoxText, "Allow bash? / echo hi / → Yes / No"},
		{"no rules", []string{"", " Select a model", " → claude-sonnet-5-5"}, 0, 0, harness.BoxNone, ""},
	} {
		got := pi.ReadBox(strings.Join(append(tc.lines, foot...), "\n"), 0, tc.row, tc.col)
		if got.State != tc.state || got.Text != tc.text {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
	if st := (pi.Adapter{}).Status(); st.Screen == nil {
		t.Error("no Status.Screen")
	}
}
