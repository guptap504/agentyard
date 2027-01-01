package spec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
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

func TestAgyHarnessFromRepoSpec(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n  b: { path: $ROOT/b, harness: agy }\n", map[string]string{"a": "agent: { harness: agy }\n", "b": ""})
	for _, n := range []string{"a", "b"} {
		s := mustResolve(t, m, n)
		if s.Harness != "agy" || s.Toolchain.HarnessVersion != version("agy") {
			t.Errorf("%s: harness %s %s", n, s.Harness, s.Toolchain.HarnessVersion)
		}
	}
	if s := mustResolve(t, m, "a"); s.Sources["harness"] != FromRepo {
		t.Errorf("a's harness from %s", s.Sources["harness"])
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
	tok := filepath.Join(s.StateDir(dir), "gemini", "antigravity-cli", "antigravity-oauth-token")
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

// version is the version of the harness name that's in use by itself.
func version(name string) string {
	a, _ := harness.Get(name)
	return a.Info().Version
}

// The harness's plan warnings reach the plan: an OpenCode agent whose
// model's provider has no usable login in the host's OpenCode (the host's
// list, Env.HostLogins) is told what the host has and what to do before
// its start fails.
func TestPlanWarningsFromTheHarness(t *testing.T) {
	logins := func(ms ...harness.LoginMeta) func(string) ([]harness.LoginMeta, error) {
		return func(h string) ([]harness.LoginMeta, error) {
			if h != "opencode" {
				return nil, nil
			}
			return ms, nil
		}
	}
	mesh := "projects:\n  a: { path: $ROOT/a, harness: opencode, model: openai/gpt-5.5 }\n"
	_, p := agyPlan(t, mesh, "", Env{HostLogins: logins(harness.LoginMeta{AuthMethod: "anthropic", TokenType: "key"})})
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "no OpenAI login") || !strings.Contains(p.Warnings[0], "Anthropic API key") || !strings.Contains(p.Warnings[0], "api_key") {
		t.Errorf("warnings %q", p.Warnings)
	}
	if _, p = agyPlan(t, mesh, "", Env{HostLogins: logins(harness.LoginMeta{AuthMethod: "openai", TokenType: "key"})}); len(p.Warnings) != 0 {
		t.Errorf("the provider's login: warnings %q", p.Warnings)
	}
	if _, p = agyPlan(t, mesh, "", Env{}); len(p.Warnings) != 0 {
		t.Errorf("no list: warnings %q", p.Warnings)
	}
}

// An agent without isolation runs the program that setup linked, or the one
// whose path it wrote down (Windows), whatever the harness; else the bare name.
func TestHostRunsWhatSetupLinked(t *testing.T) {
	for _, a := range harness.All() {
		if !harness.Runs(a, harness.IsolationNone) {
			continue
		}
		in, dir := a.Info(), t.TempDir()
		linked := filepath.Join(dir, "runtime", "bin", in.Binary)
		elsewhere := filepath.Join(dir, "elsewhere")
		os.MkdirAll(filepath.Dir(linked), 0o755)
		for _, c := range []struct{ write, text, want string }{
			{elsewhere, "", in.Binary},
			{linked + ".path", elsewhere + "\n", elsewhere},
			{linked, "", linked},
		} {
			os.WriteFile(c.write, []byte(c.text), 0o755)
			_, p, err := hostPlan(t, "projects:\n  a: { path: $ROOT/a, harness: "+in.Name+" }\n", Env{Dir: dir})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(p.Rex.NewSession.Argv, c.want) {
				t.Errorf("%s with %s: %v", in.Name, c.write, p.Rex.NewSession.Argv)
			}
		}
	}
}
