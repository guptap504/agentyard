package host

import (
	"context"
	"fmt"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/swapproxy"
)

type fakeCreds struct{ err error }

func (f fakeCreds) Ensure(context.Context, *spec.Spec, *spec.Plan) error { return f.err }

type fakeSwap struct{ bound []string }

func (f *fakeSwap) BindRoutes(id, prefix, file string, routes []swapproxy.Route) (string, error) {
	var hosts []string
	for _, r := range routes {
		h := r.Host
		if len(r.Paths) > 0 {
			h += strings.Join(r.Paths, "+")
		}
		hosts = append(hosts, h)
	}
	f.bound = append(f.bound, id+" "+file+" "+strings.Join(hosts, ","))
	return prefix + "smph-" + id, nil
}
func (*fakeSwap) URL() string                 { return "http://127.0.0.1:4711" }
func (*fakeSwap) CAFile() string              { return "/s/ca.pem" }
func (*fakeSwap) BundleFile() (string, error) { return "", fmt.Errorf("none") }

func plan(dir string) *spec.Plan {
	return &spec.Plan{HostEnv: filepath.Join(dir, "env"), HostUnset: []string{"ANTHROPIC_API_KEY"},
		Credentials: []spec.Credential{{Env: "CLAUDE_CODE_OAUTH_TOKEN", Prefix: "sk-ant-oat01-", File: "/h/secrets/claude-access-token", Hosts: []string{"api.anthropic.com"}}}}
}

func TestEnvFileHoldsPlaceholdersOnly(t *testing.T) {
	dir := t.TempDir()
	sw := &fakeSwap{}
	used := false
	h := Harness{Creds: fakeCreds{}, Swap: func(context.Context) (Swapper, error) { return sw, nil }, LoginUsed: func(string) { used = true }}
	s := &spec.Spec{Auth: spec.Auth{Mode: spec.AuthReuse}}
	if err := h.Render(context.Background(), s, plan(dir), true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "env"))
	got := string(b)
	for _, want := range []string{"HTTPS_PROXY='http://127.0.0.1:4711'", "NODE_EXTRA_CA_CERTS='/s/ca.pem'", "unset ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-smph-claude-access-token'", "NO_PROXY='localhost,127.0.0.1,::1'", "no_proxy='localhost,127.0.0.1,::1'", "unset HTTP_PROXY"} {
		if !strings.Contains(got, want) {
			t.Errorf("env file lacks %q:\n%s", want, got)
		}
	}
	if fi, _ := os.Stat(filepath.Join(dir, "env")); testpath.UnixModes && fi.Mode().Perm() != 0o600 {
		t.Errorf("env file mode %v", fi.Mode())
	}
	if !used || len(sw.bound) != 1 || sw.bound[0] != "claude-access-token /h/secrets/claude-access-token api.anthropic.com" {
		t.Errorf("used %v, bound %v", used, sw.bound)
	}
}

// A credential limited to some paths on a host is bound with them.
func TestBindsCredentialPaths(t *testing.T) {
	dir := t.TempDir()
	sw := &fakeSwap{}
	p := plan(dir)
	p.Credentials[0].Hosts = []string{"a.example", "b.example"}
	p.Credentials[0].Paths = map[string][]string{"a.example": {"/v1", "/v2"}}
	h := Harness{Creds: fakeCreds{}, Swap: func(context.Context) (Swapper, error) { return sw, nil }}
	if err := h.Render(context.Background(), &spec.Spec{Auth: spec.Auth{Mode: spec.AuthAPIKey}}, p, true); err != nil {
		t.Fatal(err)
	}
	if len(sw.bound) != 1 || sw.bound[0] != "claude-access-token /h/secrets/claude-access-token a.example/v1+/v2,b.example" {
		t.Errorf("bound %v", sw.bound)
	}
}

// No login here and none forwarded: Claude logs in itself, unless the spec
// asked for a forwarded login by name.
func TestNoLoginAnywhereFallsBackToClaudesOwn(t *testing.T) {
	dir := t.TempDir()
	h := Harness{Creds: fakeCreds{err: fmt.Errorf("%w: none forwarded", creds.ErrNoLogin)}, Swap: func(context.Context) (Swapper, error) { return &fakeSwap{}, nil }}
	if err := h.Render(context.Background(), &spec.Spec{Harness: "claude", Auth: spec.Auth{Mode: spec.AuthReuse}}, plan(dir), true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "env")); strings.Contains(string(b), "OAUTH") || strings.Contains(string(b), "PROXY=") {
		t.Errorf("env file without a login: %s", b)
	}
	if err := h.Render(context.Background(), &spec.Spec{Auth: spec.Auth{Mode: spec.AuthReuse, Forward: true}}, plan(dir), true); err == nil {
		t.Error("forward with nothing forwarded started anyway")
	}
}

type fakeRenderer struct{ ph []string }

func (f *fakeRenderer) RenderWith(_ context.Context, _ *spec.Spec, _ *spec.Plan, ph string) error {
	f.ph = append(f.ph, ph)
	return nil
}

// A harness that reads its login from a file in its home gets its files
// rendered by its adapter, with the swap proxy's placeholder; none are
// written raw.
func TestLoginFileRenderedByTheAdapter(t *testing.T) {
	dir := t.TempDir()
	p := plan(dir)
	p.Render = []spec.RenderedFile{{Path: filepath.Join(dir, "home", "auth.json"), Merge: harness.MergeLogin}, {Path: filepath.Join(dir, "home", "config"), Content: "x"}}
	r := &fakeRenderer{}
	h := Harness{Creds: fakeCreds{}, Config: r, Swap: func(context.Context) (Swapper, error) { return &fakeSwap{}, nil }}
	if err := h.Render(context.Background(), &spec.Spec{Auth: spec.Auth{Mode: spec.AuthReuse}}, p, true); err != nil {
		t.Fatal(err)
	}
	if len(r.ph) != 1 || r.ph[0] != "sk-ant-oat01-smph-claude-access-token" {
		t.Errorf("rendered with %q", r.ph)
	}
	if _, err := os.Stat(filepath.Join(dir, "home", "config")); err == nil {
		t.Error("a file was written raw")
	}
	// No login bound: rendered with no placeholder.
	p.HostEnv = ""
	if err := h.Render(context.Background(), &spec.Spec{}, p, true); err != nil || len(r.ph) != 2 || r.ph[1] != "" {
		t.Errorf("no login: %v %q", err, r.ph)
	}
	if err := (Harness{}).Render(context.Background(), &spec.Spec{}, p, true); err == nil {
		t.Error("rendered a login file with no renderer")
	}
}

// A MergeTop file joins what the harness keeps there by its top-level
// keys: agentyard's replace the file's, the rest (the harness's own
// state, a comment header and all) stays.
func TestMergeTopKeepsTheHarnessState(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "cfg", "config.json")
	os.MkdirAll(filepath.Dir(f), 0o700)
	os.WriteFile(f, []byte("// User settings belong in settings.json.\n{\"trustedFolders\":[\"/old\"],\"firstLaunchAt\":\"2026-12-01\"}\n"), 0o600)
	p := &spec.Plan{Render: []spec.RenderedFile{
		{Path: f, Content: `{"trustedFolders":["/p"]}`, Merge: "top"},
		{Path: filepath.Join(dir, "cfg", "plain.json"), Content: `{"a":1}`},
	}}
	if err := (Harness{}).Render(context.Background(), &spec.Spec{}, p, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f)
	if s := string(b); !strings.Contains(s, `"firstLaunchAt": "2026-12-01"`) || !strings.Contains(s, `"/p"`) || strings.Contains(s, `"/old"`) {
		t.Errorf("merged: %s", s)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cfg", "plain.json")); string(b) != `{"a":1}` {
		t.Errorf("a plain file: %s", b)
	}
}
