package spec

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
)

// The default home's VMs keep their names; another home's start with ay
// and six characters of its HomeID, its build and fill VMs too, so no two
// homes share a VM.
func TestVMPrefix(t *testing.T) {
	user := t.TempDir()
	if p := VMPrefix(filepath.Join(user, ".agentyard"), user); p != "" {
		t.Errorf("default home: %q", p)
	}
	a, b := filepath.Join(user, "a"), filepath.Join(user, "b")
	pa, pb := VMPrefix(a, user), VMPrefix(b, user)
	if pa == pb || !strings.HasPrefix(pa, "ay") || len(pa) != len("ay")+6+1 || pa != "ay"+HomeID(a)[:6]+"-" {
		t.Errorf("prefixes %q %q", pa, pb)
	}
	if VMPrefix("", user) != "" || VMPrefix(a, "") != "" {
		t.Error("an unknown home has no prefix")
	}
	m, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  api: { path: ~/api }\n"), user)
	if err != nil {
		t.Fatal(err)
	}
	m.Dir = a
	s, err := Resolve(m, "api")
	if err != nil {
		t.Fatal(err)
	}
	if s.VMName() != pa+"api-agent" {
		t.Errorf("agent VM %q", s.VMName())
	}
	s.Task = "t-4"
	if s.VMName() != pa+"api-t-4" {
		t.Errorf("worker VM %q", s.VMName())
	}

	// A plan's every VM: the agent's, its template build's.
	pm, _ := setup(t, "projects:\n  web: { path: $ROOT/web }\n", map[string]string{"web": ""})
	pm.Dir = a
	plan, err := PlanSpawn(mustResolve(t, pm, "web"), Env{Dir: a, TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range append(append([]Cmd{}, plan.Template.Build...), plan.Instance.Recreate...) {
		for i, arg := range c.Argv {
			if arg == "--name" && i+1 < len(c.Argv) && !strings.HasPrefix(c.Argv[i+1], pa) {
				t.Errorf("a VM without the home's prefix: %s", c.String())
			}
		}
	}
}
