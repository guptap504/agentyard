package opencode

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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
				if iso != harness.IsolationNone {
					in.UnopenedProxy = "http://unopened.for." + iso
				}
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

// saySomething gives an agent's OpenCode a conversation.
func saySomething(t *testing.T, stateDir string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(DB(stateDir)), 0o700)
	db, err := sql.Open("sqlite", "file:"+DB(stateDir))
	if err == nil {
		_, err = db.Exec("CREATE TABLE session_v2 (id text PRIMARY KEY); INSERT INTO session_v2 VALUES ('ses_x')")
		db.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestLaunch(t *testing.T) {
	in := input(t, harness.IsolationVM)
	c, _ := Adapter{}.Configure(in)
	// With none to continue, OpenCode would leave the prompt it's given.
	if want := []string{"opencode", "--standalone", "--auto", "--prompt", harness.Envelope}; !slices.Equal(c.Launch.Argv, want) || c.Continues {
		t.Errorf("a first start: argv %q", c.Launch.Argv)
	}
	saySomething(t, in.StateDir)
	c, _ = Adapter{}.Configure(in)
	if want := []string{"opencode", "--standalone", "--auto", "--continue", "--prompt", harness.Envelope}; !slices.Equal(c.Launch.Argv, want) {
		t.Errorf("argv %q", c.Launch.Argv)
	}
	if got := c.Launch.Fill(c.Launch.Argv, "", true); !slices.Equal(got, []string{"opencode", "--standalone", "--auto", "--continue"}) {
		t.Errorf("no envelope: %q", got)
	}
	if got := c.Launch.Fresh(c.Launch.Argv); slices.Contains(got, "--continue") {
		t.Errorf("fresh: %q", got)
	}
	in.Session, in.Permissions.Mode = "fresh", harness.PermDefault
	c, _ = Adapter{}.Configure(in)
	if want := []string{"opencode", "--standalone", "--prompt", harness.Envelope}; !slices.Equal(c.Launch.Argv, want) {
		t.Errorf("fresh argv %q", c.Launch.Argv)
	}
}

// need is the login in c the agent must have, extras the accounts of those
// it goes without when it can't have them.
func need(c harness.Config) (need harness.Credential, extras []string) {
	for _, cr := range c.Credentials {
		if cr.Extra {
			extras = append(extras, cr.Account)
		} else {
			need = cr
		}
	}
	return need, extras
}

// The model's provider picks the host login an agent must have: a sign-in's
// hosts and paths, or the key's; a provider agentyard doesn't know logs in
// inside the agent; a model naming none takes the host's first usable
// login. The host's others come along.
func TestProviders(t *testing.T) {
	in := input(t, harness.IsolationVM)
	in.Auth.HostLogins = func() ([]harness.LoginMeta, error) {
		return []harness.LoginMeta{
			{AuthMethod: "anthropic", TokenType: "oauth", Fields: map[string]any{"method": "oauth", "unusable": "no Pro/Max sign-in"}},
			{AuthMethod: "github-copilot", TokenType: "oauth", Fields: map[string]any{"method": "device"}},
			{AuthMethod: "groq", TokenType: "key"},
		}, nil
	}
	in.Model = "github-copilot/gpt-5"
	c, _ := Adapter{}.Configure(in)
	cr, extras := need(c)
	if c.AuthMode != harness.AuthReuse || !slices.Equal(extras, []string{"groq"}) || !slices.Contains(c.Egress, "api.githubcopilot.com") || !slices.Contains(c.Egress, "api.groq.com") || slices.Contains(c.Egress, "github.com") {
		t.Fatalf("copilot: %s %q %+v %v", c.AuthMode, c.AuthNote, c.Credentials, c.Egress)
	}
	if cr.Account != "github-copilot" || cr.Env != tokenEnv || !strings.HasSuffix(cr.File, TokenFile+".github-copilot") || !slices.Equal(cr.Paths["api.github.com"], []string{"/copilot_internal"}) || !cr.HostLogin {
		t.Errorf("copilot credential %+v", cr)
	}
	in.Model = "openai/gpt-5.5" // no host login of OpenAI's: its key, and the start says what the host has
	c, _ = Adapter{}.Configure(in)
	if cr, extras := need(c); c.AuthMode != harness.AuthReuse || cr.Account != "openai" || !slices.Equal(extras, []string{"github-copilot", "groq"}) || !slices.Contains(c.Egress, "api.openai.com") || len(c.Warnings) != 1 {
		t.Errorf("openai: %s %+v %v", c.AuthMode, c.Credentials, c.Egress)
	}
	in.Model = "" // the first usable: Anthropic's sign-in can't be used, Copilot's comes next
	c, _ = Adapter{}.Configure(in)
	if cr, _ := need(c); cr.Account != "github-copilot" {
		t.Errorf("default: %+v", c.Credentials)
	}
	// OpenCode Go's models use OpenCode Zen's login (OpenCode's opencode
	// integration), sent only to opencode.ai.
	logins := in.Auth.HostLogins
	in.Auth.HostLogins = func() ([]harness.LoginMeta, error) {
		return []harness.LoginMeta{{AuthMethod: "opencode", TokenType: "key"}}, nil
	}
	in.Model = "opencode-go/deepseek-v4-pro"
	c, _ = Adapter{}.Configure(in)
	if c.AuthMode != harness.AuthReuse || len(c.Credentials) != 1 || c.Credentials[0].Account != "opencode" || !slices.Equal(c.Egress, []string{"opencode.ai", "models.dev"}) || len(c.Warnings) != 0 {
		t.Errorf("opencode-go: %s %q %q %+v %v", c.AuthMode, c.AuthNote, c.Warnings, c.Credentials, c.Egress)
	}
	// No login at all: OpenCode's free models need none, so the agent
	// starts signed out, at any isolation, rather than being refused.
	in.Auth.HostLogins = func() ([]harness.LoginMeta, error) { return nil, harness.ErrNoLogin }
	for _, model := range []string{"", "opencode/any-model"} {
		in.Model = model
		c, _ = Adapter{}.Configure(in)
		if c.AuthMode != harness.AuthLogin || len(c.Credentials) != 0 || len(c.Warnings) != 0 || !strings.Contains(c.AuthNote, "free models work without one") || !slices.Contains(c.Egress, "opencode.ai") {
			t.Errorf("no login, model %q: %s %q %q %+v %v", model, c.AuthMode, c.AuthNote, c.Warnings, c.Credentials, c.Egress)
		}
	}
	in.Model = "groq/llama" // needs one
	if c, _ = (Adapter{}).Configure(in); c.AuthMode != harness.AuthReuse || len(c.Credentials) != 1 {
		t.Errorf("no login, groq: %s %+v", c.AuthMode, c.Credentials)
	}
	in.Auth.HostLogins = func() ([]harness.LoginMeta, error) { return nil, errors.New("locked") }
	in.Model = "opencode/any-model"
	if c, _ = (Adapter{}).Configure(in); c.AuthMode != harness.AuthReuse {
		t.Errorf("a store that couldn't be read passed for one with no login: %s", c.AuthMode)
	}
	in.Auth.HostLogins = logins
	in.Model = "someone/x"
	c, _ = Adapter{}.Configure(in)
	if cr, extras := need(c); c.AuthMode != harness.AuthLogin || cr.Account != "" || len(extras) != 2 || !strings.Contains(c.AuthNote, "logs in inside the agent") {
		t.Errorf("unknown: %s %q", c.AuthMode, c.AuthNote)
	}
	in.Model = "groq/llama"
	c, _ = Adapter{}.Configure(in)
	if cr, _ := need(c); cr.Account != "groq" || !slices.Contains(c.Egress, "api.groq.com") || cr.Prefix != "" {
		t.Errorf("groq in a VM (smolvm's placeholders have no prefix): %v %+v", c.Egress, c.Credentials)
	}
	in.Isolation = harness.IsolationNone
	c, _ = Adapter{}.Configure(in)
	if cr, _ := need(c); cr.Prefix != "gsk_" || !cr.InEnvFile {
		t.Errorf("groq unisolated: %+v", c.Credentials)
	}
	if ModelID("claude-opus-5-5") != "anthropic/claude-opus-5-5" || ModelID("") != "" || ModelID("openai/x") != "openai/x" {
		t.Error("ModelID")
	}
}

// Every login the host has goes along, each with a binding of its own that
// goes to its provider's hosts alone, whatever the model is and whichever
// isolation; with hundreds, several of a provider and odd names among them.
func TestEveryLogin(t *testing.T) {
	var logins []harness.LoginMeta
	add := func(id, kind, id2 string, unusable string) {
		m := harness.LoginMeta{AuthMethod: id, TokenType: kind, Fields: map[string]any{"id": id2}}
		if unusable != "" {
			m.SetUnusable(unusable)
		}
		logins = append(logins, m)
	}
	add("opencode", "key", "a", "")
	add("openrouter", "key", "b", "")
	add("openrouter", "key", "b2", "")
	for i := range 300 {
		add(fmt.Sprintf("custom-%d", i), "key", "", "agentyard doesn't know where it goes")
	}
	add("../../etc/passwd\n\x1b[31m", "key", "", "agentyard doesn't know where it goes")
	for _, iso := range []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone} {
		for model, wants := range map[string]string{"": "opencode", "openrouter/x/y": "openrouter", "opencode/free": "opencode"} {
			in := input(t, iso)
			in.Model = model
			in.Auth.HostLogins = func() ([]harness.LoginMeta, error) { return logins, nil }
			c, err := Adapter{}.Configure(in)
			if err != nil {
				t.Fatal(err)
			}
			cr, extras := need(c)
			if len(c.Credentials) != 2 || cr.Account != wants || len(extras) != 1 || extras[0] == wants || len(c.Warnings) != 0 {
				t.Fatalf("%s %q: %s and %v, %q", iso, model, cr.Account, extras, c.Warnings)
			}
			a, b := c.Credentials[0], c.Credentials[1]
			if a.Env == b.Env || a.Binding == b.Binding || a.File == b.File || slices.ContainsFunc(a.Hosts, func(h string) bool { return slices.Contains(b.Hosts, h) }) {
				t.Errorf("%s: not apart: %+v %+v", iso, a, b)
			}
			if a.Account != "opencode" || b.Login != "OpenRouter API key" {
				t.Errorf("%s: %+v", iso, c.Credentials) // whatever the model is: a sandbox is made for them all
			}
			if len(c.AuthNote) > 700 || !strings.Contains(c.AuthNote, "and 296 more") || strings.ContainsAny(c.AuthNote, "\n\x1b") {
				t.Errorf("%s: note %q", iso, c.AuthNote)
			}
		}
	}
	// The user's active one of a provider counts, not another of its.
	if a, _ := loginOf(logins, "openrouter"); a.Fields["id"] != "b" {
		t.Errorf("picked %+v", a)
	}
	// This machine's own before a forwarded one, per provider; one that has
	// ended is what an agent must have only when there's no other.
	past, later := time.Now().Add(-time.Hour).UnixMilli(), time.Now().Add(time.Hour).UnixMilli()
	mix := reusable([]harness.LoginMeta{
		{AuthMethod: "openrouter", TokenType: "key"},
		{AuthMethod: "xai", TokenType: "oauth", ExpiresAt: past},
		{AuthMethod: "openrouter", TokenType: "key", Via: "studio"},
		{AuthMethod: "opencode", TokenType: "oauth", ExpiresAt: later, Via: "studio"},
	})
	if len(mix) != 3 {
		t.Fatalf("%+v", mix)
	}
	for _, m := range mix {
		if (m.Via != "") != (m.AuthMethod == "opencode") {
			t.Errorf("%s via %q", m.AuthMethod, m.Via)
		}
	}
	if m, _ := first(mix, time.Now()); m.AuthMethod != "openrouter" {
		t.Errorf("first: %s", m.AuthMethod)
	}
	if m, _ := first(slices.DeleteFunc(mix, func(m harness.LoginMeta) bool { return m.AuthMethod == "openrouter" }), time.Now()); m.AuthMethod != "opencode" {
		t.Errorf("one that has ended was picked before one that lasts: %s", m.AuthMethod)
	}
}

func TestTranslate(t *testing.T) {
	for _, c := range []struct {
		event, input string
		kind         harness.EventKind
		check        func(harness.Event) bool
	}{
		{"start", `{"sessionID":"ses_x"}`, harness.SessionStart, func(e harness.Event) bool { return e.Source == "startup" }},
		{"prompt", `{"sessionID":"ses_x","text":"[a2a · from a · task t-1]\nhi "}`, harness.PromptSubmitted, func(e harness.Event) bool { return strings.Contains(e.Prompt, "task t-1]") }},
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
		{"session.execution.failed", `{"error":"ProviderAuthError","reused":true}`, harness.Error, func(e harness.Event) bool { return e.Error == "ProviderAuthError: "+Refused }},
		{"session.execution.failed", `{"error":"APIError: rate limited","reused":true}`, harness.Error, func(e harness.Event) bool { return e.Error == "APIError: rate limited" }},
		{"start", `{"login":"failed: OpenCode didn't take the login"}`, harness.SessionStart, func(e harness.Event) bool { return strings.Contains(e.Error, "couldn't sign OpenCode in") }},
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
		js, err := Plugin(PluginInput{Exe: exe, Logins: "/state/opencode/" + LoginsRel, DB: "/state/opencode/data/opencode/opencode.db", Model: "a/b"})
		if err != nil || !strings.Contains(js, "const HOOK = "+want+"\n") ||
			!strings.Contains(js, `const LOGINS = "/state/opencode/config/agentyard-logins.json"`) || !strings.Contains(js, `const LABEL = "agentyard"`) || strings.Contains(js, "__") {
			t.Errorf("%s: %v\n%.400s", exe, err, js)
		}
	}
	js, _ := Plugin(PluginInput{Exe: "agentyard", Logins: "l", DB: "d", Model: "a/b"})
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
	ri := harness.RenderInput{AuthMode: c.AuthMode, Credentials: len(c.Credentials)}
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
	db.Exec("INSERT INTO session_v2 VALUES ('ses_x')")
	db.Close()
	if !(Adapter{}).HasConversation(st, "") {
		t.Error("the agent's session")
	}

	// Killed, it leaves what it wrote in the log beside the database.
	for _, said := range []bool{false, true} {
		st := t.TempDir()
		os.MkdirAll(filepath.Dir(DB(st)), 0o700)
		live := filepath.Join(t.TempDir(), "opencode.db")
		db, _ := sql.Open("sqlite", "file:"+live+"?_pragma=journal_mode(wal)")
		db.SetMaxOpenConns(1)
		db.Exec("CREATE TABLE session_v2 (id text PRIMARY KEY)")
		if said {
			db.Exec("INSERT INTO session_v2 VALUES ('ses_x')")
		}
		for _, end := range []string{"", "-wal"} {
			b, err := os.ReadFile(live + end)
			if err != nil || len(b) == 0 {
				t.Fatalf("%s: %d bytes, %v", end, len(b), err)
			}
			os.WriteFile(DB(st)+end, b, 0o600)
		}
		db.Close()
		if got := (Adapter{}).HasConversation(st, ""); got != said {
			t.Errorf("in the log alone, a session %v: %v", said, got)
		}
	}
}

func TestInstallScripts(t *testing.T) {
	ins, err := Adapter{}.Install(harness.InstallInput{Version: Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		art, _ := Build(Version, "linux/"+arch)
		fill := ins.Layer.Fill(Version, arch)
		if !strings.Contains(fill, art.Sum) || !strings.Contains(fill, art.URL) || !strings.Contains(fill, "grep -F "+Version) {
			t.Errorf("linux/%s: %s", arch, fill)
		}
		if !strings.Contains(fill, "/state/opencode/data/opencode") {
			t.Errorf("a shell in the sandbox doesn't see the agent's sessions:\n%s", fill)
		}
	}
	if ins.Layer.Known("0.0.1") {
		t.Error("a version whose checksum isn't known installs")
	}
	h := ins.Host
	for _, pl := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64"} {
		art, _ := Build(Version, pl)
		if !strings.Contains(h.Script, art.Sum) {
			t.Errorf("host script lacks %s", pl)
		}
	}
	for _, pl := range []string{"windows/amd64", "windows/arm64"} {
		art, _ := Build(Version, pl)
		if !strings.Contains(h.WinScript, art.Sum) || !strings.Contains(h.WinScript, art.URL) {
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

// Unisolated, every dir OpenCode keeps things in is the agent's own,
// under its state dir: data (its database: sessions and logins), state,
// cache (OpenCode reads XDG_* on every OS, Windows too) and config
// (OPENCODE_CONFIG_DIR; XDG_CONFIG_HOME stays the user's, for git's own
// config). An agent whose dirs would be the user's doesn't start.
func TestUnisolatedDirs(t *testing.T) {
	in := input(t, harness.IsolationNone)
	in.UserHome = t.TempDir()
	in.HostBinary = filepath.Join(t.TempDir(), "opencode")
	c, err := Adapter{}.Configure(in)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, e := range c.Env {
		k, v, _ := strings.Cut(e, "=")
		vars[k] = v
	}
	for _, k := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", ConfigDirEnv} {
		v := vars[k]
		if v == "" || !strings.HasPrefix(v, in.StateDir+string(filepath.Separator)) {
			t.Errorf("%s = %q, not under %s", k, v, in.StateDir)
		}
		if !slices.Contains(c.Launch.Keep, k) {
			t.Errorf("%s isn't kept", k)
		}
	}
	if _, ok := vars["XDG_CONFIG_HOME"]; ok {
		t.Error("XDG_CONFIG_HOME set")
	}
	// An OpenCode home whose state dir is the user's ~/.local/state.
	in.UserHome = t.TempDir()
	if err := ownDirs(in, filepath.Join(in.UserHome, ".local")); err == nil || !strings.Contains(err.Error(), "user's own") {
		t.Errorf("the user's dirs: %v", err)
	}
}

// On an account that isn't the user's own, its owner's config (~/.config) isn't
// read either; on the user's own it is, as their OpenCode does.
func TestApartReadsNoConfigOfTheOwner(t *testing.T) {
	for _, apart := range []bool{true, false} {
		in := input(t, harness.IsolationNone)
		in.Apart = apart
		c, err := Adapter{}.Configure(in)
		if err != nil {
			t.Fatal(err)
		}
		own := slices.ContainsFunc(c.Env, func(e string) bool { return strings.HasPrefix(e, "XDG_CONFIG_HOME="+in.StateDir) })
		if own != apart || slices.Contains(c.Launch.Keep, "XDG_CONFIG_HOME") != apart {
			t.Errorf("apart %v: %q, keeps %q", apart, c.Env, c.Launch.Keep)
		}
	}
}

// Where a layer is filled there is no agent, whose data the wrapper links to:
// a link that leads nowhere keeps opencode from starting, so there is none.
func TestWrapperWithoutAnAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a wrapper of Linux sandboxes")
	}
	ins, err := Adapter{}.Install(harness.InstallInput{})
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(ins.Layer.Fill(Version, "arm64"), "<<'AGENTYARD_EOF'\n")
	wrapper, _, ok := strings.Cut(rest, "exec \"$L/app/")
	if !ok || !strings.Contains(wrapper, ".local/share/opencode") {
		t.Fatalf("the wrapper:\n%s", wrapper)
	}
	home := t.TempDir()
	run := func(script string) {
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	link := filepath.Join(home, ".local", "share", "opencode")
	run(strings.ReplaceAll(wrapper, GuestHome, filepath.Join(home, "none")) + "\ntrue")
	if _, err := os.Lstat(link); err == nil {
		t.Error("linked with no agent")
	}
	state := filepath.Join(home, "state")
	if err := os.Mkdir(state, 0o755); err != nil {
		t.Fatal(err)
	}
	run(strings.ReplaceAll(wrapper, GuestHome, state) + "\ntrue")
	if fi, err := os.Stat(link); err != nil || !fi.IsDir() {
		t.Errorf("an agent's data isn't linked: %v", err)
	}
}
