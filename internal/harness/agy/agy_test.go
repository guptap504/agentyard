package agy_test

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
	"github.com/guptap504/agentyard/internal/harness/agy"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
)

const ph = "SMOL_PLACEHOLDER_AGY_0123456789ABCDEF0123456789ABCDEF"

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

func setup(t *testing.T, entry string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	home, proj := t.TempDir(), t.TempDir()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: agy"+entry+" }\n"), "/home/me")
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

func gemini(s *spec.Spec, home, name string) string {
	return filepath.Join(agy.ConfigDir(s.StateDir(home)), name)
}

func TestRenderReuse(t *testing.T) {
	s, p, home := setup(t, ", auth: { agy: { mode: reuse } }")
	// What creds would have projected: non-secret meta only matters here.
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(creds.StoreOf(home, agy.Adapter{}).Token, []byte("ya29.real-token-never-in-the-vm"), 0o600)
	os.WriteFile(filepath.Join(home, "secrets", "agy-access-token.meta.json"), []byte(`{"expiresAt":1797595200000,"auth_method":"consumer","token_type":"Bearer","id_token_email":"me@example.com"}`), 0o600)
	vm := &fakeVM{out: ph + "\n"}
	fc := &fakeCreds{}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	r := &render.Renderer{VM: vm, Creds: fc, Home: home, Now: func() time.Time { return now }}
	if err := r.Render(context.Background(), s, p, true); err != nil {
		t.Fatal(err)
	}
	if fc.n != 1 || len(vm.calls) != 1 || !strings.Contains(strings.Join(vm.calls[0], " "), "$AGENTYARD_AGY_TOKEN") {
		t.Errorf("creds %d, vm calls %v", fc.n, vm.calls)
	}
	if fi, err := os.Stat(agy.ConfigDir(s.StateDir(home))); err != nil || (testpath.UnixModes && fi.Mode().Perm() != 0o700) {
		t.Errorf("agy home: %v %v", fi, err)
	}
	tok := readJSON(t, gemini(s, home, agy.Token))
	inner := tok["token"].(map[string]any)
	if inner["access_token"] != ph || inner["token_type"] != "Bearer" || tok["auth_method"] != "consumer" || tok["id_token_email"] != "me@example.com" {
		t.Errorf("token file %v", tok)
	}
	if _, ok := inner["refresh_token"]; ok {
		t.Error("the VM's login has a refresh token")
	}
	if exp, _ := time.Parse(time.RFC3339, inner["expiry"].(string)); exp.Sub(now) < 300*24*time.Hour {
		t.Errorf("expiry %v: should be far out (the host keeps the real token fresh)", inner["expiry"])
	}
	// No real token anywhere in the state dir.
	filepath.Walk(s.StateDir(home), func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), "ya29.real") {
				t.Errorf("%s holds the token", path)
			}
			if testpath.UnixModes && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode %v", path, fi.Mode())
			}
		}
		return nil
	})
	settings := readJSON(t, gemini(s, home, agy.Settings))
	if _, ok := settings["modelProvider"]; ok {
		t.Errorf("reuse sets modelProvider: %v", settings)
	}
	onb := readJSON(t, gemini(s, home, agy.Onboarding))
	if onb["onboardingComplete"] != true {
		t.Errorf("onboarding %v", onb)
	}
}

// A host login whose metadata names no auth_method gets "consumer": agy
// reads no token file without one. A dev container's placeholder (the
// swap proxy's, shaped like a Google token) counts as agentyard's own.
func TestRenderReuseDefaultsAuthMethod(t *testing.T) {
	s, p, home := setup(t, ", auth: { agy: { mode: reuse } }")
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(filepath.Join(home, "secrets", "agy-access-token.meta.json"), []byte(`{"expiresAt":1797595200000,"token_type":"Bearer"}`), 0o600)
	const proxyPH = "ya29.smph0123456789abcdef"
	if err := (&render.Renderer{VM: &fakeVM{}, Creds: &fakeCreds{}, Home: home}).RenderWith(context.Background(), s, p, proxyPH); err != nil {
		t.Fatal(err)
	}
	tok := readJSON(t, gemini(s, home, agy.Token))
	if tok["auth_method"] != "consumer" || tok["token"].(map[string]any)["access_token"] != proxyPH {
		t.Errorf("token file %v", tok)
	}
	// Login mode afterwards: agentyard's placeholder goes, as a smolvm one would.
	s.Auth.Mode = spec.AuthLogin
	p2, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&render.Renderer{VM: &fakeVM{}, Home: home}).Render(context.Background(), s, p2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gemini(s, home, agy.Token)); !os.IsNotExist(err) {
		t.Errorf("the proxy placeholder survived a switch to login: %v", err)
	}
}

// The session settings (--settings) are written whole each start.
func TestRenderSessionSettings(t *testing.T) {
	s, p, home := setup(t, ", auth: { agy: { mode: login } }")
	if err := (&render.Renderer{VM: &fakeVM{}, Home: home}).Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	st := readJSON(t, gemini(s, home, agy.SessionSettings))
	if allow := st["permissions"].(map[string]any)["allow"].([]any); len(allow) != 1 || allow[0] != "mcp(agentyard/*)" {
		t.Errorf("session settings %v", st)
	}
	if _, ok := st["modelProvider"]; ok {
		t.Errorf("login mode sets modelProvider: %v", st)
	}
}

func TestPins(t *testing.T) {
	for _, pl := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64", "windows/amd64", "windows/arm64"} {
		a, ok := agy.Build(agy.Version, pl)
		if !ok || len(a.SHA256) != 64 || !strings.HasPrefix(a.URL, "https://storage.googleapis.com/antigravity-public/antigravity-cli/"+agy.Version+"/") {
			t.Errorf("%s: %+v %v", pl, a, ok)
		}
	}
	if _, ok := agy.Build(agy.Version, "freebsd/amd64"); ok {
		t.Error("a build for a platform agy has none for")
	}
	in := agy.Adapter{}.Info()
	if in.MinVersion != "1.5.30" || !strings.HasPrefix(in.Version, "1.6.1-") || len(in.Artifacts[agy.Version]) != 6 {
		t.Errorf("info %s %s %v", in.Version, in.MinVersion, in.Artifacts[agy.Version])
	}
}

func TestRenderMerges(t *testing.T) {
	s, p, home := setup(t, ", auth: { agy: { api_key: env:K } }, mcp: { linear: { url: \"https://mcp.linear.app/mcp\" }, fs: { command: [mcp-fs, /workspace], env: { A: b } } }")
	dir := agy.ConfigDir(s.StateDir(home))
	os.MkdirAll(filepath.Join(dir, "antigravity-cli"), 0o700)
	os.MkdirAll(filepath.Join(dir, "config"), 0o700)
	// What agy and the user left there.
	os.WriteFile(filepath.Join(dir, agy.Settings), []byte(`{"trustedWorkspaces":["/peers/x"],"permissions":{"allow":["mcp(agentyard/*)"],"deny":["x"]},"colorScheme":"dark","modelProvider":"vertex"}`), 0o600)
	os.WriteFile(filepath.Join(dir, agy.HooksFile), []byte(`{"mine":{"Stop":[{"type":"command","command":"say done"}]},"agentyard":{"Stop":[]}}`), 0o600)
	os.WriteFile(filepath.Join(dir, agy.MCPFile), []byte(`{"mcpServers":{"added-in-vm":{"command":"x"}},"other":1}`), 0o600)
	os.WriteFile(filepath.Join(dir, agy.Token), []byte(`{"token":{"access_token":"SMOL_PLACEHOLDER_OLD"}}`), 0o600)
	r := &render.Renderer{VM: &fakeVM{}, Home: home}
	if err := r.Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	st := readJSON(t, filepath.Join(dir, agy.Settings))
	if st["modelProvider"] != "gemini" || st["colorScheme"] != "dark" {
		t.Errorf("settings %v", st)
	}
	if tw := st["trustedWorkspaces"].([]any); !slices.Contains(tw, any("/peers/x")) || !slices.Contains(tw, any("/workspace")) {
		t.Errorf("trusted %v", tw)
	}
	if perms := st["permissions"].(map[string]any); perms["deny"] == nil || len(perms["allow"].([]any)) != 1 {
		t.Errorf("permissions %v (skip mode leaves agy's own rules)", perms)
	}
	hooks := readJSON(t, filepath.Join(dir, agy.HooksFile))
	if hooks["mine"] == nil || len(hooks["agentyard"].(map[string]any)) != len(agy.HookEvents) {
		t.Errorf("hooks %v", hooks)
	}
	mcp := readJSON(t, filepath.Join(dir, agy.MCPFile))
	servers := mcp["mcpServers"].(map[string]any)
	if servers["added-in-vm"] != nil || servers["agentyard"] == nil || mcp["other"] == nil {
		t.Errorf("mcp %v", mcp)
	}
	if l := servers["linear"].(map[string]any); l["serverUrl"] != "https://mcp.linear.app/mcp" {
		t.Errorf("linear %v", l)
	}
	if fs := servers["fs"].(map[string]any); fs["command"] != "mcp-fs" || fs["env"].(map[string]any)["A"] != "b" {
		t.Errorf("fs %v", fs)
	}
	if _, err := os.Stat(filepath.Join(dir, agy.Token)); !os.IsNotExist(err) {
		t.Error("api_key mode left the placeholder login")
	}
}

func TestRenderKeepsVMLogin(t *testing.T) {
	// login mode: the login made in the pane is never touched.
	s, p, home := setup(t, ", auth: { agy: { mode: login } }")
	dir := agy.ConfigDir(s.StateDir(home))
	os.MkdirAll(filepath.Join(dir, "antigravity-cli"), 0o700)
	login := `{"token":{"access_token":"ya29.vm","refresh_token":"1//vm"},"auth_method":"consumer"}`
	os.WriteFile(filepath.Join(dir, agy.Token), []byte(login), 0o600)
	if err := (&render.Renderer{VM: &fakeVM{}, Home: home}).Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, agy.Token)); string(b) != login {
		t.Errorf("login mode changed the VM's login: %s", b)
	}
	// Explicit reuse moves it aside instead of overwriting it.
	s, p, _ = setupAt(t, home, s.Path, ", auth: { agy: { mode: reuse } }")
	if err := (&render.Renderer{VM: &fakeVM{out: ph}, Home: home}).Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, agy.LoginBackup)); string(b) != login {
		t.Errorf("backup %q", b)
	}
	if tok := readJSON(t, filepath.Join(dir, agy.Token)); tok["token"].(map[string]any)["access_token"] != ph {
		t.Errorf("token %v", tok)
	}
}

func setupAt(t *testing.T, home, proj, entry string) (*spec.Spec, *spec.Plan, string) {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: "+proj+", harness: agy"+entry+" }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := spec.Resolve(m, "a")
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home})
	if err != nil {
		t.Fatal(err)
	}
	return s, p, home
}

func TestRenderRefusesNonPlaceholder(t *testing.T) {
	s, p, home := setup(t, ", auth: { agy: { mode: reuse } }")
	err := (&render.Renderer{VM: &fakeVM{out: "ya29.a-real-token-if-unbound"}, Home: home}).Render(context.Background(), s, p, true)
	if err == nil || strings.Contains(err.Error(), "ya29") || !strings.Contains(err.Error(), "isn't a smolvm placeholder") {
		t.Errorf("err = %v", err)
	}
}

func TestRenderSymlinks(t *testing.T) {
	// The guest can plant symlinks in its state dir; host writes never follow them.
	s, p, home := setup(t, ", auth: { agy: { mode: login } }")
	outside := t.TempDir()
	dir := agy.ConfigDir(s.StateDir(home))
	os.MkdirAll(dir, 0o700)
	os.Symlink(outside, filepath.Join(dir, "config"))
	os.MkdirAll(filepath.Join(dir, "antigravity-cli", "cache"), 0o700)
	os.Symlink(filepath.Join(outside, "victim.json"), filepath.Join(dir, agy.Settings))
	if err := (&render.Renderer{VM: &fakeVM{}, Home: home}).Render(context.Background(), s, p, false); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("wrote through a symlink: %v", ents)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "config")); err != nil || !fi.IsDir() {
		t.Errorf("config: %v %v", fi, err)
	}
}

func TestValidateMCP(t *testing.T) {
	for in, want := range map[string]string{
		`{"mcpServers":{"a":{"command":"x","tools":{"eager":true}}}}`: "tools.eager must be an object",
		`{"mcpServers":{"a":{}}}`:                                     "neither command nor serverUrl",
		`{"mcpServers":{"a":{"command":"x","timeoutSeconds":0}}}`:     "timeoutSeconds",
		`{"mcpServers":{"a":{"command":"x","timeoutSeconds":-2}}}`:    "timeoutSeconds",
		`{"mcpServers":[]}`: "isn't an object",
	} {
		var v map[string]any
		json.Unmarshal([]byte(in), &v)
		if err := agy.ValidateMCP(v); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
	_, p, _ := setup(t, "")
	for _, f := range p.Render {
		if strings.HasSuffix(f.Path, agy.MCPFile) {
			var v map[string]any
			json.Unmarshal([]byte(f.Content), &v)
			if err := agy.ValidateMCP(v); err != nil {
				t.Errorf("the planned config fails: %v", err)
			}
		}
	}
}

// TestMux: the one writer dispatches by the spec's harness (it replaced
// harness.Mux): an agy spec renders agy's files, and a harness with no
// adapter is an error.
func TestMux(t *testing.T) {
	s, p, home := setup(t, "")
	m := &render.Renderer{VM: &fakeVM{out: ph}, Home: home}
	if err := m.Render(context.Background(), s, p, false); err != nil {
		t.Errorf("agy: %v", err)
	} else if _, err := os.Stat(gemini(s, home, agy.Settings)); err != nil {
		t.Errorf("agy → %v", err)
	}
	s.Harness = "no-such-harness"
	if err := m.Render(context.Background(), s, p, false); err == nil || !strings.Contains(err.Error(), "no harness adapter") {
		t.Errorf("no-such-harness: %v", err)
	}
}
