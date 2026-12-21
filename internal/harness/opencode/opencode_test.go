package opencode

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "modernc.org/sqlite"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func input(t *testing.T, iso string) harness.Input {
	return harness.Input{
		Name: "web", Home: "/ay", StateDir: t.TempDir(), GuestState: "/state", Workdir: "/workspace",
		Isolation: iso, Sandbox: "a sandbox", OS: "linux", Version: Version, Session: "resume",
		Permissions: harness.Permissions{Mode: harness.PermSkip}, Instructions: "Be brief.",
		Agentyard: harness.MCPServer{Name: "agentyard", Command: []string{"agentyard", "guest", "mcp"}}, HookExe: "agentyard",
		MCP:  []harness.MCPServer{{Name: "pg", Command: []string{"npx", "-y", "pg-mcp"}, Env: map[string]string{"A": "1"}}, {Name: "linear", URL: "https://mcp.linear.app/mcp"}},
		Auth: harness.AuthInput{Mode: harness.AuthReuse, Default: true},
	}
}

// The plan in every isolation, as a golden file each: the launch, env,
// credentials, egress and rendered files.
func TestConfigureGolden(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the golden plans have Unix paths")
	}
	for _, iso := range []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone} {
		for _, mode := range []string{harness.AuthReuse, harness.AuthAPIKey, harness.AuthLogin} {
			t.Run(iso+"-"+mode, func(t *testing.T) {
				in := input(t, iso)
				in.StateDir = "/ay/state/web"
				in.Auth.Mode = mode
				if mode == harness.AuthAPIKey {
					in.Auth.APIKey = "keychain:anthropic"
				}
				if iso == harness.IsolationNone {
					in.Workdir, in.GuestState, in.HostBinary = "/code/web", "/ay/state/web", "/ay/runtime/bin/opencode"
					in.HookExe = "'/opt/agent yard/agentyard'"
					in.Agentyard.Command = []string{"/opt/agent yard/agentyard", "guest", "mcp"}
					in.Permissions.Mode = harness.PermDefault
				}
				c, err := Adapter{}.Configure(in)
				if err != nil {
					t.Fatal(err)
				}
				var b strings.Builder
				fmt.Fprintf(&b, "home: %+v\nauth: %s (%s)\ncontinues: %v\nargv: %q\ncontinue: %q\nkeep: %q\nenv: %q\negress: %q\n", c.Home, c.AuthMode, c.AuthNote, c.Continues, c.Launch.Argv, c.Launch.Continue, c.Launch.Keep, c.Env, c.Egress)
				for _, cr := range c.Credentials {
					// (Without the header and path fields OpenCode leaves empty.)
					fmt.Fprintf(&b, "credential: %s\n", strings.Replace(fmt.Sprintf("%+v", cr), " Header: HeaderFormat: Paths:map[]}", "}", 1))
				}
				for _, f := range c.Files {
					if f.Rel == PluginFile {
						f.Content = f.Content[strings.Index(f.Content, "const HOOK"):strings.Index(f.Content, "const KEY")]
					}
					fmt.Fprintf(&b, "--- %s (%s; %s)\n%s\n", f.Path, f.Merge, f.Purpose, f.Content)
				}
				golden(t, "testdata/plan-"+iso+"-"+mode+".golden", b.String())
			})
		}
	}
}

func golden(t *testing.T, file, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (go test -update writes it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs (go test -update rewrites it):\n%s", file, got)
	}
}

func TestLaunch(t *testing.T) {
	in := input(t, harness.IsolationVM)
	c, _ := Adapter{}.Configure(in)
	if want := []string{"opencode", "--standalone", "--auto", "--session", SessionID, "--prompt", harness.Envelope}; !slices.Equal(c.Launch.Argv, want) {
		t.Errorf("argv %q", c.Launch.Argv)
	}
	if got := c.Launch.Fill(c.Launch.Argv, "", true); !slices.Equal(got, []string{"opencode", "--standalone", "--auto", "--session", SessionID}) {
		t.Errorf("no envelope: %q", got)
	}
	if got := c.Launch.Fresh(c.Launch.Argv); slices.Contains(got, SessionID) {
		t.Errorf("fresh: %q", got)
	}
	in.Session, in.Permissions.Mode = "fresh", harness.PermDefault
	c, _ = Adapter{}.Configure(in)
	if want := []string{"opencode", "--standalone", "--prompt", harness.Envelope}; !slices.Equal(c.Launch.Argv, want) {
		t.Errorf("fresh argv %q", c.Launch.Argv)
	}
}

// A provider agentyard can't hand a key to logs in inside the agent, with
// its sign-in hosts; a model without a provider is the default one's.
func TestProviders(t *testing.T) {
	in := input(t, harness.IsolationVM)
	in.Model = "github-copilot/gpt-5"
	c, _ := Adapter{}.Configure(in)
	if c.AuthMode != harness.AuthLogin || len(c.Credentials) != 0 || !slices.Contains(c.Egress, "api.githubcopilot.com") || !strings.Contains(c.AuthNote, "logs in inside the agent") {
		t.Errorf("copilot: %s %q %+v %v", c.AuthMode, c.AuthNote, c.Credentials, c.Egress)
	}
	in.Model = "openai/gpt-5.5"
	c, _ = Adapter{}.Configure(in)
	if c.AuthMode != harness.AuthReuse || c.Credentials[0].Env != "OPENAI_API_KEY" || !slices.Equal(c.Egress, []string{"api.openai.com"}) {
		t.Errorf("openai: %s %+v %v", c.AuthMode, c.Credentials, c.Egress)
	}
	if ModelID("claude-opus-5-5") != "anthropic/claude-opus-5-5" || ModelID("") != "" || ModelID("openai/x") != "openai/x" {
		t.Error("ModelID")
	}
}

func TestReadBox(t *testing.T) {
	for _, c := range []struct {
		screen, state, text string
	}{
		{"fresh", harness.BoxEmpty, ""},
		{"typed", harness.BoxText, "hello there"},
		{"idle", harness.BoxEmpty, ""},
		{"permission", harness.BoxNone, ""},
	} {
		vt, err := os.ReadFile("testdata/screens/" + c.screen + ".vt")
		if err != nil {
			t.Fatal(err)
		}
		cur, _ := os.ReadFile("testdata/screens/" + c.screen + ".cur")
		f := strings.Fields(string(cur))
		y, _ := strconv.Atoi(f[0])
		x, _ := strconv.Atoi(f[1])
		b := ReadBox(string(vt), 40, y+1, x+1)
		if b.State != c.state || b.Text != c.text {
			t.Errorf("%s: %+v", c.screen, b)
		}
		if c.screen == "fresh" && !strings.HasPrefix(b.Hint, "Ask anything") {
			t.Errorf("fresh hint %q", b.Hint)
		}
		if c.state == harness.BoxEmpty {
			if b := ReadBox(string(vt), 40, y+1, x+3); b.State != harness.BoxNone {
				t.Errorf("%s with the cursor elsewhere: %+v", c.screen, b)
			}
			if b := ReadBox(string(vt), 40, 0, 0); b.State != harness.BoxEmpty {
				t.Errorf("%s with no cursor: %+v", c.screen, b)
			}
		}
	}
	if b := ReadBox("nothing here\n", 0, 0, 0); b.State != harness.BoxNone {
		t.Errorf("no box: %+v", b)
	}
}

func TestTranslate(t *testing.T) {
	for _, c := range []struct {
		event, input string
		kind         harness.EventKind
		check        func(harness.Event) bool
	}{
		{"start", `{"sessionID":"ses_agentyard"}`, harness.SessionStart, func(e harness.Event) bool { return e.Source == "startup" }},
		{"prompt", `{"sessionID":"ses_agentyard","text":"[a2a · from a · task t-1]\nhi "}`, harness.PromptSubmitted, func(e harness.Event) bool { return strings.Contains(e.Prompt, "task t-1]") }},
		{"session.execution.started", `{}`, harness.Busy, nil},
		{"tool.before", `{"tool":"shell"}`, harness.ToolStart, func(e harness.Event) bool { return e.Tool == "shell" }},
		{"tool.after", `{"tool":"shell","status":"error"}`, harness.ToolEnd, func(e harness.Event) bool { return e.Error == "error" }},
		{"permission.asked", `{"action":"shell"}`, harness.PermissionAsked, nil},
		{"permission.replied", `{}`, harness.PermissionAnswered, nil},
		{"form.created", `{}`, harness.Question, nil},
		{"form.cancelled", `{}`, harness.PermissionAnswered, nil},
		{"session.execution.succeeded", `{}`, harness.TurnEnd, nil},
		{"session.execution.interrupted", `{}`, harness.Interrupted, nil},
		{"session.execution.failed", `{"error":"ProviderAuthError"}`, harness.Error, func(e harness.Event) bool { return e.Error == "ProviderAuthError" }},
		{"session.execution.succeeded", `{"sub":true}`, harness.TurnEnd, func(e harness.Event) bool { return e.Subagent }},
		{"", `{"event":"prompt","text":"x"}`, harness.PromptSubmitted, nil},
		{"something.new", `not json`, harness.Other, nil},
	} {
		name, _, evs := Translate(c.event, json.RawMessage(c.input))
		if len(evs) != 1 || evs[0].Kind != c.kind || evs[0].Name != name || (c.check != nil && !c.check(evs[0])) {
			t.Errorf("%s %s: %s %+v", c.event, c.input, name, evs)
		}
	}
	if _, _, evs := Translate("", nil); evs != nil {
		t.Errorf("no name: %+v", evs)
	}
	if Reply("start", " brief ", "instr") != "brief" || Reply("prompt", "b", "") != "b" || Reply("tool.before", "b", "") != "" {
		t.Error("Reply")
	}
}

// The plugin runs agentyard with the hook command's words, whatever
// quoting the plan gave the executable.
func TestPlugin(t *testing.T) {
	for exe, want := range map[string]string{
		"agentyard":                   `["agentyard","guest","hook","--harness","opencode"]`,
		"'/opt/agent yard/agentyard'": `["/opt/agent yard/agentyard","guest","hook","--harness","opencode"]`,
		`'/o/it'\''s/agentyard'`:      `["/o/it's/agentyard","guest","hook","--harness","opencode"]`,
		"C:/Users/me/agentyard.exe":   `["C:/Users/me/agentyard.exe","guest","hook","--harness","opencode"]`,
	} {
		js, err := Plugin(exe)
		if err != nil || !strings.Contains(js, "const HOOK = "+want+"\n") || !strings.Contains(js, `const SESSION = "`+SessionID+`"`) {
			t.Errorf("%s: %v\n%.400s", exe, err, js)
		}
	}
	js, _ := Plugin("agentyard")
	for _, ev := range PluginEvents {
		if !strings.Contains(js, `"`+ev+`"`) {
			t.Errorf("the plugin never reports %s", ev)
		}
	}
}

// dir is a harness.Dir on a plain folder (render's own can't be imported
// here: it imports every adapter).
type dir string

func (d dir) p(rel string) string { return filepath.Join(string(d), filepath.FromSlash(rel)) }
func (d dir) Read(rel string) ([]byte, bool, error) {
	b, err := os.ReadFile(d.p(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return b, err == nil, err
}
func (d dir) Write(rel string, b []byte) error {
	os.MkdirAll(filepath.Dir(d.p(rel)), 0o700)
	return os.WriteFile(d.p(rel), b, 0o600)
}
func (d dir) Remove(rel string) error {
	if err := os.Remove(d.p(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
func (d dir) Rename(from, to string) error { return os.Rename(d.p(from), d.p(to)) }
func (d dir) MkdirAll(rel string) error    { return os.MkdirAll(d.p(rel), 0o700) }

func openDir(t *testing.T, p string) harness.Dir {
	os.MkdirAll(p, 0o700)
	return dir(p)
}

// Render keeps the keys it doesn't own (OpenCode's and the user's), and
// removes its instructions and model once the spec drops them.
func TestRender(t *testing.T) {
	in := input(t, harness.IsolationVM)
	in.Model = "anthropic/claude-opus-5-5"
	c, _ := Adapter{}.Configure(in)
	d := openDir(t, c.Home.Host)
	d.MkdirAll("config")
	d.Write(ConfigFile, []byte(`{"theme": "x", "update": "auto", "model": "openai/old", "providers": {"anthropic": {"settings": {"baseURL": "http://127.0.0.1:9/v1"}}}}`))
	ri := harness.RenderInput{AuthMode: c.AuthMode, Credentials: len(c.Credentials), Login: func() (harness.LoginMeta, error) { return harness.LoginMeta{AuthMethod: "anthropic"}, nil }}
	if err := (Adapter{}).Render(d, c.Files, ri); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	b, _, _ := d.Read(ConfigFile)
	json.Unmarshal(b, &got)
	if got["theme"] != "x" || got["update"] != "disable" || got["model"] != "anthropic/claude-opus-5-5" || got["providers"] == nil || got["share"] != "disabled" {
		t.Errorf("merged %s", b)
	}
	srv := got["mcp"].(map[string]any)["servers"].(map[string]any)
	if ay := srv["agentyard"].(map[string]any); ay["codemode"] != false || ay["type"] != "local" || srv["pg"] == nil || srv["linear"] == nil {
		t.Errorf("servers %v", srv)
	}
	for _, f := range []string{PluginFile, InstructionsFile} {
		if _, ok, _ := d.Read(f); !ok {
			t.Errorf("no %s", f)
		}
	}
	for _, p := range []string{"data/opencode", "state/opencode"} {
		if fi, err := os.Stat(filepath.Join(c.Home.Host, p)); err != nil || !fi.IsDir() {
			t.Errorf("no %s dir: %v", p, err)
		}
	}

	// The model and instructions dropped: gone from the home too.
	in.Model, in.Instructions = "", ""
	c, _ = Adapter{}.Configure(in)
	if err := (Adapter{}).Render(d, c.Files, ri); err != nil {
		t.Fatal(err)
	}
	b, _, _ = d.Read(ConfigFile)
	if strings.Contains(string(b), `"model"`) || !strings.Contains(string(b), `"theme"`) {
		t.Errorf("model kept: %s", b)
	}
	if _, ok, _ := d.Read(InstructionsFile); ok {
		t.Error("instructions kept")
	}

	// The reused key must be the planned provider's.
	in.Model = "openai/gpt-5.5"
	c, _ = Adapter{}.Configure(in)
	if err := (Adapter{}).Render(d, c.Files, ri); err == nil || !strings.Contains(err.Error(), "is Anthropic's") ||
		!strings.Contains(err.Error(), "own OpenAI API key with auth: { opencode: { api_key:") || !strings.Contains(err.Error(), "mode: login") {
		t.Errorf("provider mismatch: %v", err)
	}
}

// Permissions: default and allow ask before shell commands, edits and
// writes, code and web fetches (OpenCode's own build agent allows all),
// never for every action (provider.use would block the first model call),
// and allow's list comes after, so it wins; skip renders none (--auto).
func TestPermissions(t *testing.T) {
	rules := func(mode string, allow ...string) []map[string]any {
		in := input(t, harness.IsolationNone)
		in.Permissions = harness.Permissions{Mode: mode, Allow: allow}
		c, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Permissions []map[string]any `json:"permissions"`
		}
		for _, f := range c.Files {
			if f.Rel == ConfigFile {
				if err := json.Unmarshal([]byte(f.Content), &cfg); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := slices.Contains(c.Launch.Argv, "--auto"); got != (mode == harness.PermSkip) {
			t.Errorf("%s: --auto %v", mode, got)
		}
		return cfg.Permissions
	}
	effect := func(rs []map[string]any, action, resource string) string {
		out := "allow" // OpenCode's build agent
		for _, r := range rs {
			if (r["action"] == action || r["action"] == "*") && (r["resource"] == "*" || r["resource"] == resource) {
				out = r["effect"].(string)
			}
		}
		return out
	}
	for _, mode := range []string{harness.PermDefault, harness.PermAllow} {
		rs := rules(mode, "shell(git status)", "webfetch")
		for _, a := range []string{"shell", "edit", "write", "execute"} {
			if got := effect(rs, a, "x"); got != "ask" {
				t.Errorf("%s: %s is %s", mode, a, got)
			}
		}
		for _, a := range []string{"read", "glob", "grep", "provider.use", "agentyard_a2a_reply"} {
			if got := effect(rs, a, "x"); got != "allow" {
				t.Errorf("%s: %s is %s", mode, a, got)
			}
		}
		for _, r := range rs {
			if r["action"] == "*" {
				t.Errorf("%s: a rule for every action: %v", mode, r)
			}
		}
		want := map[string]string{harness.PermDefault: "ask", harness.PermAllow: "allow"}[mode]
		if got := effect(rs, "shell", "git status"); got != want {
			t.Errorf("%s: shell(git status) is %s", mode, got)
		}
		if got := effect(rs, "webfetch", "https://x"); got != want {
			t.Errorf("%s: webfetch is %s", mode, got)
		}
	}
	if rs := rules(harness.PermSkip, "shell"); len(rs) != 0 {
		t.Errorf("skip: %v", rs)
	}
}

// A reused key of another provider than the model's is a plan warning
// that says what to do; none when they match or nothing's projected.
func TestOtherProviderWarning(t *testing.T) {
	in := input(t, harness.IsolationVM)
	in.Model = "openai/gpt-5.5"
	for _, c := range []struct {
		meta harness.LoginMeta
		ok   bool
		warn bool
	}{
		{harness.LoginMeta{AuthMethod: "anthropic"}, true, true},
		{harness.LoginMeta{AuthMethod: "openai"}, true, false},
		{harness.LoginMeta{}, false, false},
	} {
		in.Auth.HostMeta = func() (harness.LoginMeta, bool) { return c.meta, c.ok }
		cfg, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(cfg.Warnings) > 0; got != c.warn {
			t.Errorf("%+v: warnings %q", c.meta, cfg.Warnings)
		}
		if c.warn && !strings.Contains(cfg.Warnings[0], "api_key: keychain:<service>") {
			t.Errorf("warning doesn't say what to do: %q", cfg.Warnings[0])
		}
	}
	in.Auth.Mode, in.Auth.APIKey = harness.AuthAPIKey, "keychain:openai"
	in.Auth.HostMeta = func() (harness.LoginMeta, bool) { return harness.LoginMeta{AuthMethod: "anthropic"}, true }
	if cfg, _ := (Adapter{}).Configure(in); len(cfg.Warnings) != 0 {
		t.Errorf("api_key: %q", cfg.Warnings)
	}
}

func credDB(t *testing.T, rows ...[3]any) string {
	p := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE credential (id text PRIMARY KEY, integration_id text, label text NOT NULL, value text NOT NULL, connector_id text, method_id text, active integer, time_created integer NOT NULL, time_updated integer NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if _, err := db.Exec("INSERT INTO credential VALUES (?, ?, 'x', ?, NULL, NULL, ?, 1, ?)", fmt.Sprint(i), r[0], r[1], r[2], i); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// Only API keys are reused, Providers' order first; a sign-in never is.
func TestReadLogin(t *testing.T) {
	p := credDB(t,
		[3]any{"openai", `{"type":"key","key":"sk-openai-real"}`, 1},
		[3]any{"github-copilot", `{"type":"oauth","refresh":"gho_secret","access":"gho_secret","expires":0}`, 1},
		[3]any{"anthropic", `{"type":"key","key":"sk-ant-old"}`, 0},
		[3]any{"anthropic", `{"type":"key","key":"sk-ant-active"}`, 1},
	)
	l, err := ReadLogin(p)
	if err != nil || l.AccessToken != "sk-ant-active" || l.AuthMethod != "anthropic" || l.ExpiresAt != 0 {
		t.Fatalf("%v %v %q", l, err, l.AuthMethod)
	}
	l, err = ReadLogin(credDB(t, [3]any{"github-copilot", `{"type":"oauth","refresh":"gho_secret","access":"gho_secret","expires":0}`, 1}))
	if !errors.Is(err, harness.ErrNoLogin) || l.AccessToken != "" || strings.Contains(fmt.Sprint(err), "gho_") {
		t.Errorf("sign-in only: %v %v", l, err)
	}
	if _, err := ReadLogin(filepath.Join(t.TempDir(), "none.db")); !errors.Is(err, harness.ErrNoLogin) {
		t.Errorf("no db: %v", err)
	}
}

func TestHasConversation(t *testing.T) {
	st := t.TempDir()
	if (Adapter{}).HasConversation(st, "") {
		t.Error("an empty state dir")
	}
	p := DB(st)
	os.MkdirAll(filepath.Dir(p), 0o700)
	db, _ := sql.Open("sqlite", "file:"+p)
	db.Exec("CREATE TABLE session_v2 (id text PRIMARY KEY)")
	db.Close()
	if (Adapter{}).HasConversation(st, "") {
		t.Error("no session yet")
	}
	db, _ = sql.Open("sqlite", "file:"+p)
	db.Exec("INSERT INTO session_v2 VALUES (?)", SessionID)
	db.Close()
	if !(Adapter{}).HasConversation(st, "") {
		t.Error("the agent's session")
	}
}

func TestInstallScripts(t *testing.T) {
	ins, err := Adapter{}.Install(harness.InstallInput{Version: Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		art, _ := Build(Version, "linux/"+arch)
		if !strings.Contains(ins.Template, art.SHA256) || !strings.Contains(ins.Template, art.URL) {
			t.Errorf("template lacks linux/%s", arch)
		}
	}
	if !strings.Contains(ins.Template, "ln -s /state/opencode/data/opencode /home/agent/.local/share/opencode") || !strings.Contains(ins.Template, "grep -F v"+Version) {
		t.Errorf("template:\n%s", ins.Template)
	}
	if _, err := (Adapter{}).Install(harness.InstallInput{Version: "0.0.1"}); err == nil {
		t.Error("an unpinned version installs")
	}
	h := ins.Host
	for _, pl := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64"} {
		art, _ := Build(Version, pl)
		if !strings.Contains(h.Script, art.SHA256) {
			t.Errorf("host script lacks %s", pl)
		}
	}
	for _, pl := range []string{"windows/amd64", "windows/arm64"} {
		art, _ := Build(Version, pl)
		if !strings.Contains(h.WinScript, art.SHA256) || !strings.Contains(h.WinScript, art.URL) {
			t.Errorf("windows script lacks %s", pl)
		}
	}
	if len(Adapter{}.Info().Artifacts[Version]) != 6 {
		t.Errorf("artifacts %v", Adapter{}.Info().Artifacts)
	}
}

func TestContext(t *testing.T) {
	if got := Brief("call a2a_send_task, then a2a_reply"); got != "call agentyard_a2a_send_task, then agentyard_a2a_reply" {
		t.Errorf("brief %q", got)
	}
	d, s := Tool("a2a_send_task", "Delegate.\n\nwait=true (the default): Claude Code moves it.\n\nwait=false: x. Ending a wait (Esc, stopping the background task, the timeout) never stops it.", []byte(`{"d":"x. Never Claude Code's background task id."}`))
	if strings.Contains(d, "Claude") || strings.Contains(string(s), "Claude") || !strings.Contains(d, "however long the peer takes") {
		t.Errorf("tool %q %s", d, s)
	}
	m, _ := parseProjectMCP([]byte(`{"mcp":{"servers":{"b":{"type":"remote","url":"https://x"},"a":{"type":"local","command":["npx","-y","x"]}}}}`))
	if len(m) != 2 || m[0].Name != "a" || m[0].Command[0] != "npx" || m[1].URL != "https://x" {
		t.Errorf("project mcp %+v", m)
	}
}
