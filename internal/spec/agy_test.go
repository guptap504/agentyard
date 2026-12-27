package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/agy"
)

func agyPlan(t *testing.T, mesh, repo string, env Env) (*Spec, *Plan) {
	t.Helper()
	m, _ := setup(t, mesh, map[string]string{"a": repo})
	s := mustResolve(t, m, "a")
	if env.Dir == "" {
		env.Dir = t.TempDir()
	}
	if env.TZ == "" {
		env.TZ = "UTC"
	}
	p, err := PlanSpawn(s, env)
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func createOf(p *Plan) []string {
	for _, c := range p.Instance.Recreate {
		if len(c.Argv) > 2 && c.Argv[2] == "create" {
			return c.Argv
		}
	}
	return nil
}

// flagValues lists the values of one flag in an argv.
func flagValues(argv []string, flag string) []string {
	var out []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag {
			out = append(out, argv[i+1])
		}
	}
	return out
}

func renderedFile(t *testing.T, p *Plan, name string) RenderedFile {
	t.Helper()
	for _, f := range p.Render {
		if strings.HasSuffix(filepath.ToSlash(f.Path), "/gemini/"+name) {
			return f
		}
	}
	t.Fatalf("no rendered %s in %v", name, p.Render)
	return RenderedFile{}
}

func TestAgyHarnessFromRepoSpec(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n  b: { path: $ROOT/b, harness: agy }\n", map[string]string{"a": "agent: { harness: agy }\n", "b": ""})
	for _, n := range []string{"a", "b"} {
		s := mustResolve(t, m, n)
		if s.Harness != "agy" || s.Toolchain.HarnessVersion != agy.Version {
			t.Errorf("%s: harness %s %s", n, s.Harness, s.Toolchain.HarnessVersion)
		}
	}
	if s := mustResolve(t, m, "a"); s.Sources["harness"] != FromRepo {
		t.Errorf("a's harness from %s", s.Sources["harness"])
	}
}

func TestAgyPlanAPIKey(t *testing.T) {
	dir := t.TempDir()
	s, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy, model: gemini-3.6-flash-low, egress: [github.com], auth: { agy: { api_key: keychain:gemini-key } } }\n", "", Env{Dir: dir})
	if p.AuthMode != AuthAPIKey || p.AuthNote != "" {
		t.Errorf("auth %s %q", p.AuthMode, p.AuthNote)
	}
	create := createOf(p)
	joined := strings.Join(create, " ")
	if hosts := flagValues(create, "--allow-host"); !slices.Equal(hosts, []string{"generativelanguage.googleapis.com", "github.com"}) {
		t.Errorf("egress %v", hosts)
	}
	for _, want := range []string{
		"--secret-file GEMINI_API_KEY=" + filepath.Join(dir, "secrets", "a.gemini-api-key"),
		"--credential gemini=GEMINI_API_KEY@generativelanguage.googleapis.com",
		"-e AGENTYARD_HARNESS=agy", "-e AGY_CLI_DISABLE_AUTO_UPDATE=true", "-u agent", "-e AGENTYARD_AGENT=a",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("create lacks %q: %s", want, joined)
		}
	}
	for _, bad := range []string{"CLAUDE_CONFIG_DIR", "api.anthropic.com", "oauth2.googleapis.com", "play.googleapis.com", "www.gstatic.com", "raw.githubusercontent.com", "DISABLE_AUTOUPDATER"} {
		if strings.Contains(joined, bad) {
			t.Errorf("create has %q", bad)
		}
	}
	if len(p.Credentials) != 1 || p.Credentials[0].Env != "GEMINI_API_KEY" {
		t.Errorf("credentials %+v", p.Credentials)
	}

	// Launch: interactive, the envelope through -i, never -p.
	argv := p.Rex.NewSession.Argv
	i := slices.Index(argv, "agy")
	if i < 0 || !slices.Equal(argv[i:], []string{"agy", "--gemini_dir=/state/gemini", "--no-server", "--settings=/state/gemini/agentyard-settings.json", "--model", "gemini-3.6-flash-low", "--dangerously-skip-permissions", "-i", EnvelopeArg}) {
		t.Errorf("launch %v", argv)
	}
	if !slices.Contains(argv, "smolvm") || slices.Contains(argv, "-p") {
		t.Errorf("launch %v", argv)
	}

	// Rendered files, in <state>/gemini.
	var settings map[string]any
	json.Unmarshal([]byte(renderedFile(t, p, agy.Settings).Content), &settings)
	if settings["modelProvider"] != "gemini" || !slices.Equal(anyStrings(settings["trustedWorkspaces"]), []string{"/workspace"}) {
		t.Errorf("settings %v", settings)
	}
	var onb map[string]any
	json.Unmarshal([]byte(renderedFile(t, p, agy.Onboarding).Content), &onb)
	if onb["onboardingComplete"] != true || onb["consumerOnboardingComplete"] != true || onb["enterpriseOnboardingComplete"] != false {
		t.Errorf("onboarding %v", onb)
	}
	var hooks map[string]map[string][]map[string]any
	if err := json.Unmarshal([]byte(renderedFile(t, p, agy.HooksFile).Content), &hooks); err != nil {
		t.Fatal(err)
	}
	ours := hooks["agentyard"]
	if len(ours) != len(agy.HookEvents) {
		t.Errorf("hooks %v", ours)
	}
	if c := ours["Stop"][0]["command"]; c != "/opt/agentyard/agentyard guest hook --harness agy Stop" {
		t.Errorf("Stop hook %v", c)
	}
	if m := ours["PreToolUse"][0]; m["matcher"] != "*" {
		t.Errorf("PreToolUse %v", m)
	}
	var sess map[string]any
	json.Unmarshal([]byte(renderedFile(t, p, agy.SessionSettings).Content), &sess)
	if sess["modelProvider"] != "gemini" || !slices.Equal(anyStrings(sess["trustedWorkspaces"]), []string{"/workspace"}) ||
		!slices.Equal(anyStrings(sess["permissions"].(map[string]any)["allow"]), []string{"mcp(agentyard/*)"}) {
		t.Errorf("session settings %v", sess)
	}
	var mcp struct {
		Servers map[string]struct {
			Command string                    `json:"command"`
			Args    []string                  `json:"args"`
			Env     map[string]string         `json:"env"`
			Timeout int                       `json:"timeoutSeconds"`
			Tools   map[string]map[string]any `json:"tools"`
		} `json:"mcpServers"`
	}
	json.Unmarshal([]byte(renderedFile(t, p, agy.MCPFile).Content), &mcp)
	sm := mcp.Servers["agentyard"]
	if sm.Command != "/opt/agentyard/agentyard" || !slices.Equal(sm.Args, []string{"guest", "mcp"}) || sm.Env["AGENTYARD_HARNESS"] != "agy" {
		t.Errorf("agentyard server %+v", sm)
	}
	if sm.Timeout != -1 {
		t.Errorf("timeoutSeconds %d: a background a2a_send_task must have no limit", sm.Timeout)
	}
	for _, tool := range agy.Tools {
		if sm.Tools[tool]["eager"] != true {
			t.Errorf("%s not eager", tool)
		}
		if bg := sm.Tools[tool]["background"]; (bg == "always") != (tool == "a2a_send_task") {
			t.Errorf("%s background %v", tool, bg)
		}
	}
	for _, f := range p.Render {
		if strings.HasSuffix(f.Path, agy.Token) || !strings.HasPrefix(f.Path, filepath.Join(s.StateDir(dir), "gemini")+string(filepath.Separator)) {
			t.Errorf("rendered %s", f.Path)
		}
	}
}

func anyStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestAgyPlanReuse(t *testing.T) {
	dir := t.TempDir()
	_, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy, permissions: default, auth: { agy: { mode: reuse } } }\n", "", Env{Dir: dir})
	create := createOf(p)
	joined := strings.Join(create, " ")
	if hosts := flagValues(create, "--allow-host"); !slices.Equal(hosts, []string{"daily-cloudcode-pa.googleapis.com", "aicode.googleapis.com", "www.googleapis.com"}) {
		t.Errorf("egress %v", hosts)
	}
	if !strings.Contains(joined, "--secret-file AGENTYARD_AGY_TOKEN="+filepath.Join(dir, "secrets", "agy-access-token")) ||
		!strings.Contains(joined, "--credential agy=AGENTYARD_AGY_TOKEN@daily-cloudcode-pa.googleapis.com,aicode.googleapis.com,www.googleapis.com") {
		t.Errorf("create %s", joined)
	}
	if strings.Contains(joined, "oauth2.googleapis.com") || strings.Contains(joined, "GEMINI_API_KEY") {
		t.Errorf("create %s", joined)
	}
	var settings map[string]any
	json.Unmarshal([]byte(renderedFile(t, p, agy.Settings).Content), &settings)
	if _, ok := settings["modelProvider"]; ok {
		t.Errorf("reuse settings set modelProvider: %v", settings)
	}
	if f := renderedFile(t, p, agy.Token); f.Content != "" {
		t.Errorf("the token file's content is filled at render, never planned: %q", f.Content)
	}
	if argv := p.Rex.NewSession.Argv; slices.Contains(argv, "--dangerously-skip-permissions") {
		t.Errorf("permissions default still skips: %v", argv)
	}
}

func TestAgyPlanLogin(t *testing.T) {
	_, p := agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy, auth: { agy: { mode: login } } }\n", "", Env{})
	create := createOf(p)
	if len(p.Credentials) != 0 || slices.Contains(create, "--secret-file") || slices.Contains(create, "--credential") {
		t.Errorf("login binds a credential: %v", create)
	}
	hosts := flagValues(create, "--allow-host")
	for _, h := range []string{"accounts.google.com", "oauth2.googleapis.com", "daily-cloudcode-pa.googleapis.com"} {
		if !slices.Contains(hosts, h) {
			t.Errorf("login egress lacks %s: %v", h, hosts)
		}
	}
}

func TestAgyDefaultAuth(t *testing.T) {
	t.Cleanup(func() { SetHostLogin(nil) })
	mesh := "projects:\n  a: { path: $ROOT/a, harness: agy }\n"
	fresh := false
	SetHostLogin(func(h string) bool { return h == "agy" && fresh })

	dir := t.TempDir()
	s, p := agyPlan(t, mesh, "", Env{Dir: dir})
	if p.AuthMode != AuthLogin || !strings.Contains(p.AuthNote, "api_key") || !s.Auth.Default {
		t.Errorf("no host login: %s %q", p.AuthMode, p.AuthNote)
	}
	fresh = true
	if _, p = agyPlan(t, mesh, "", Env{Dir: dir}); p.AuthMode != AuthReuse || !strings.Contains(p.AuthNote, "fresh") {
		t.Errorf("fresh host login: %s %q", p.AuthMode, p.AuthNote)
	}

	// Sticky: agentyard's placeholder keeps reuse though the host goes stale.
	tok := filepath.Join(s.StateDir(dir), "gemini", agy.Token)
	os.MkdirAll(filepath.Dir(tok), 0o700)
	os.WriteFile(tok, []byte(`{"token":{"access_token":"SMOL_PLACEHOLDER_AGY_X"}}`), 0o600)
	fresh = false
	if _, p = agyPlan(t, mesh, "", Env{Dir: dir}); p.AuthMode != AuthReuse {
		t.Errorf("placeholder in state: %s", p.AuthMode)
	}
	// A login made in the pane keeps login, fresh host or not.
	os.WriteFile(tok, []byte(`{"token":{"access_token":"ya29.real","refresh_token":"1//r"},"auth_method":"oauth"}`), 0o600)
	fresh = true
	if _, p = agyPlan(t, mesh, "", Env{Dir: dir}); p.AuthMode != AuthLogin || !strings.Contains(p.AuthNote, "kept") {
		t.Errorf("VM login in state: %s %q", p.AuthMode, p.AuthNote)
	}
	// An explicit mode wins over all that.
	if _, p = agyPlan(t, "projects:\n  a: { path: $ROOT/a, harness: agy, auth: { agy: { mode: reuse } } }\n", "", Env{Dir: dir}); p.AuthMode != AuthReuse || p.AuthNote != "" {
		t.Errorf("explicit reuse: %s %q", p.AuthMode, p.AuthNote)
	}
}

func TestAgyContinue(t *testing.T) {
	dir := t.TempDir()
	mesh := "projects:\n  a: { path: $ROOT/a, harness: agy }\n"
	_, p := agyPlan(t, mesh, "", Env{Dir: dir, HasConversation: true}) // a Claude transcript, say
	if slices.Contains(p.Rex.NewWindow.Argv, "--continue") {
		t.Errorf("--continue with no agy conversation: %v", p.Rex.NewWindow.Argv)
	}
	s, _ := agyPlan(t, mesh, "", Env{Dir: dir})
	brain := filepath.Join(s.StateDir(dir), "gemini", "antigravity-cli", "brain", "3793c02d")
	os.MkdirAll(brain, 0o700)
	if !HasConversation(s.StateDir(dir), "/workspace") {
		t.Error("HasConversation misses agy's")
	}
	_, p = agyPlan(t, mesh, "", Env{Dir: dir, HasConversation: true})
	argv := p.Rex.NewWindow.Argv
	if i := slices.Index(argv, "--continue"); i < 0 || argv[len(argv)-2] != "-i" || argv[len(argv)-1] != EnvelopeArg || i > len(argv)-3 {
		t.Errorf("continue: %v", argv)
	}
}

// A harness is a layer of its own, run through guestBin, so agents of every
// one share a template, and another version changes neither that nor their
// sandbox: only what the next start runs.
func TestHarnessIsALayer(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a, harness: agy }\n  c: { path: $ROOT/c }\n  o: { path: $ROOT/o, harness: opencode }\n", map[string]string{"a": "", "c": "", "o": ""})
	plain := mustResolve(t, m, "c").TemplateHash()
	for _, n := range []string{"a", "c", "o"} {
		dir := t.TempDir()
		s := mustResolve(t, m, n)
		a, _ := s.Adapter()
		in := a.Info()
		if s.TemplateHash() != plain {
			t.Errorf("%s has a template of its own", in.Name)
		}
		p, err := PlanSpawn(s, Env{Dir: dir})
		if err != nil {
			t.Fatal(err)
		}
		l := p.Template.Layers[0]
		if l.Layer.Name != in.Name || l.Layer.Version != in.Version {
			t.Errorf("%s's layers: %+v", in.Name, p.Template.Layers)
		}
		if p.Runs == nil || p.Runs.Path != filepath.Join(s.StateDir(dir), "bin", in.Binary) || !strings.Contains(p.Runs.Content, "exec "+l.Guest()+"/bin/"+in.Binary+" ") {
			t.Fatalf("%s runs %+v", in.Name, p.Runs)
		}
		if create := strings.Join(createOf(p), " "); !strings.Contains(create, "-e PATH="+guestBin+":") || strings.Contains(create, l.Key) {
			t.Errorf("%s's sandbox: %s", in.Name, create)
		}
		os.MkdirAll(filepath.Dir(p.Runs.Path), 0o700)
		os.WriteFile(p.Runs.Path, []byte(p.Runs.Content), 0o755)
		if got := RunsLayers(s.StateDir(dir)); !slices.Equal(got, []string{l.Key}) {
			t.Errorf("RunsLayers: %v, want %s", got, l.Key)
		}

		sums := map[string]string{}
		for _, pl := range []string{"linux/amd64", "linux/arm64"} {
			sums[pl] = strings.Repeat("a", 64)
		}
		harness.Know(in.Name, harness.Release{Version: "99.1.2", Sums: sums})
		harness.Use(in.Name, "99.1.2")
		s2 := mustResolve(t, m, n)
		p2, err := PlanSpawn(s2, Env{Dir: dir})
		harness.Use(in.Name, "")
		if err != nil {
			t.Fatal(err)
		}
		if s2.Toolchain.HarnessVersion != "99.1.2" || p2.Template.Hash != p.Template.Hash || p2.Instance.Labels[LabelCreate] != p.Instance.Labels[LabelCreate] ||
			p2.Template.Layers[0].Key == l.Key || p2.Runs.Content == p.Runs.Content {
			t.Errorf("%s's next version: %s, template %s (was %s), layer %s (was %s)", in.Name, s2.Toolchain.HarnessVersion, p2.Template.Hash, p.Template.Hash, p2.Template.Layers[0].Key, l.Key)
		}
		// One whose checksum isn't known can't be installed.
		s2.Toolchain.HarnessVersion = "9.9.9"
		if _, err := PlanSpawn(s2, Env{Dir: dir}); in.Name != "claude" && (err == nil || !strings.Contains(err.Error(), "9.9.9")) { // Anthropic's installer has any
			t.Errorf("%s 9.9.9: %v", in.Name, err)
		}
	}
}

// Claude's own login is for agents without isolation; in a VM the plan
// reuses the host login and says why.
func TestClaudeAuthLoginOnlyUnisolated(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a, auth: { claude: { mode: login } } }\n", map[string]string{"a": ""})
	s := mustResolve(t, m, "a")
	if s.Auth.Mode != AuthLogin || len(s.Warnings) != 0 {
		t.Errorf("claude login: %+v %v", s.Auth, s.Warnings)
	}
	p, err := PlanSpawn(s, Env{Dir: t.TempDir(), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMode != AuthReuse || !strings.Contains(p.AuthNote, "only for agents without isolation") || len(p.Credentials) != 1 {
		t.Errorf("in a VM: %s %q %+v", p.AuthMode, p.AuthNote, p.Credentials)
	}
}
