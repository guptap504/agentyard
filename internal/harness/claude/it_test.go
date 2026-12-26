package claude_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/testkit"
)

// TestITSmoke is one real agent: the template (built if missing), the
// plan's own create argv (hybrid credential, egress api.anthropic.com only,
// the four env vars, -u agent, the guest dir mounted), a render, then
// `claude auth status` and one haiku prompt. The token must appear
// nowhere in the guest. It needs AGENTYARD_CLAUDE_TOKEN_FILE (never the
// Keychain).
func TestITSmoke(t *testing.T) {
	testkit.RequireIT(t)
	tokFile := os.Getenv(claude.EnvTokenFile)
	if tokFile == "" {
		t.Skip("set " + claude.EnvTokenFile + " to a host access-token file (the Keychain is never read in tests)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	home := testkit.ITHome(t)
	const name = "smtest-a-smoke"

	// The workspace: a temp copy of the backend fixture.
	_, file, _, _ := runtime.Caller(0)
	ws := filepath.Join(t.TempDir(), "backend")
	if err := os.CopyFS(ws, os.DirFS(filepath.Join(filepath.Dir(file), "../../testkit/testdata/fixtures/backend"))); err != nil {
		t.Fatal(err)
	}
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  "+name+": { path: "+ws+", model: haiku }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := spec.Resolve(m, name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(s, spec.Env{Dir: home, TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	state := s.StateDir(home)
	os.RemoveAll(state)
	t.Cleanup(func() {
		os.RemoveAll(state)
		os.RemoveAll(filepath.Join(home, "secrets")) // the projected token
	})

	vm := smolvm.New(home)
	b := &template.Builder{VM: vm}
	if ok, _ := b.Have(ctx, p.Template); !ok {
		t.Logf("building template %s (about a minute)", p.Template.Hash)
		if err := b.Build(ctx, p.Template); err != nil {
			t.Fatal(err)
		}
	}

	// Spawn steps 3 and 4, as the broker runs them.
	vmName := p.Instance.Name
	if err := vm.Delete(ctx, vmName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vm.Delete(context.Background(), vmName) })
	var create []string
	for _, c := range p.Instance.Recreate {
		if len(c.Argv) > 2 && c.Argv[2] == "create" {
			create = c.Argv
		}
	}
	for _, want := range []string{"-u agent", "--allow-host api.anthropic.com", "--credential claude=AGENTYARD_CLAUDE_TOKEN@api.anthropic.com", "-e DISABLE_AUTOUPDATER=1", ":/opt/agentyard:ro"} {
		if !strings.Contains(strings.Join(create, " "), want) {
			t.Fatalf("create argv lacks %q: %s", want, spec.ShellJoin(create))
		}
	}
	if n := strings.Count(strings.Join(create, " "), "--allow-host "); n != 1 {
		t.Errorf("%d egress hosts, want api.anthropic.com only", n)
	}
	if err := vm.Create(ctx, create); err != nil {
		t.Fatal(err)
	}
	if err := vm.Start(ctx, vmName); err != nil {
		t.Fatal(err)
	}
	r := &render.Renderer{VM: vm, Home: home, Creds: &creds.Projector{Home: home, Sources: map[string]creds.Source{claude.Name: creds.File{Path: tokFile, Host: claude.Adapter{}.Auth().Host}}}}
	if err := r.Render(ctx, s, p, true); err != nil {
		t.Fatal(err)
	}
	mach, err := vm.Machine(ctx, vmName)
	if err != nil || !mach.Running || mach.Labels[spec.LabelTemplate] != p.Template.Hash || mach.Labels[spec.LabelCreate] != p.Instance.Labels[spec.LabelCreate] {
		t.Errorf("machine = %+v %v", mach, err)
	}

	out, err := vm.Output(ctx, vmName, smolvm.ExecOpts{}, []string{"claude", "auth", "status"})
	if err != nil {
		t.Fatalf("auth status: %v", err)
	}
	var status struct {
		LoggedIn   bool   `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
		Sub        string `json:"subscriptionType"`
	}
	if err := json.Unmarshal(out, &status); err != nil || !status.LoggedIn {
		t.Fatalf("auth status = %s (%v)", out, err)
	}
	t.Logf("auth status: loggedIn=%v authMethod=%s subscription=%s", status.LoggedIn, status.AuthMethod, status.Sub)

	pctx, pcancel := context.WithTimeout(ctx, 3*time.Minute)
	defer pcancel()
	out, err = vm.Output(pctx, vmName, smolvm.ExecOpts{}, []string{"claude", "-p", "--model", "haiku", "reply ok"})
	if err != nil {
		t.Fatalf("claude -p: %v", err)
	}
	t.Logf("claude -p: %q", strings.TrimSpace(string(out)))
	if !strings.Contains(strings.ToLower(string(out)), "ok") {
		t.Errorf("claude -p = %q", out)
	}

	// As root: no token-shaped string in any file the guest can see
	// outside the harness binary, nor in any process env. (The Claude
	// binary holds the bare "sk-ant-oat01-" prefix, so match a whole
	// token's length.)
	// A fake token-shaped canary in /tmp proves the scan can find one.
	scan := `pat='sk-ant-oat01-[A-Za-z0-9_-]{60,}'
printf 'sk-ant-oat01-%s' "$(printf 'CANARY%.0s' $(seq 12))" > /tmp/agentyard-canary
files=$(grep -rElas "$pat" /state /run /etc /tmp /home /root /workspace /opt 2>/dev/null | wc -l)
envs=$(for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f"; echo; done 2>/dev/null | grep -Ec "$pat")
ph=$(for f in /proc/[0-9]*/environ; do tr '\0' '\n' < "$f"; echo; done 2>/dev/null | grep -c '^AGENTYARD_CLAUDE_TOKEN=SMOL_PLACEHOLDER_')
rm -f /tmp/agentyard-canary
echo "$files $envs $ph"`
	out, err = vm.Output(ctx, vmName, smolvm.ExecOpts{User: "root"}, []string{"sh", "-c", scan})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	t.Logf("guest scan (token files incl. 1 canary, token envs, placeholder envs): %s", strings.TrimSpace(string(out)))
	if f := strings.Fields(string(out)); len(f) != 3 || f[0] != "1" || f[1] != "0" {
		t.Errorf("token found in the guest: %s", out)
	}
	// And on the host side of the mounts: the state dir never holds it.
	tok, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	needle := strings.TrimSpace(string(tok))
	filepath.Walk(state, func(path string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), needle) {
				t.Errorf("%s holds the token", path)
			}
		}
		return nil
	})
	clear(tok)

	out, err = vm.Command(ctx, []string{"smolvm", "machine", "egress-events", "--name", vmName, "--json"})
	if err != nil {
		t.Logf("egress-events: %v", err)
	} else {
		var evs []map[string]any
		json.Unmarshal(out, &evs)
		t.Logf("egress denials: %d", len(evs))
		for _, e := range evs {
			t.Logf("  denied: %v", e["dest"])
		}
	}
}
