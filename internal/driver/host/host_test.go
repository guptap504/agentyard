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
	"github.com/guptap504/agentyard/internal/spec"
)

type fakeCreds struct{ err error }

func (f fakeCreds) Ensure(context.Context, *spec.Spec, *spec.Plan) error { return f.err }

type fakeSwap struct{ bound []string }

func (f *fakeSwap) Bind(id, prefix, file string, hosts []string) (string, error) {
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
	for _, want := range []string{"HTTPS_PROXY='http://127.0.0.1:4711'", "NODE_EXTRA_CA_CERTS='/s/ca.pem'", "unset ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-smph-claude-access-token'", "unset NO_PROXY"} {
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
