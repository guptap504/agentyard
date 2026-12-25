package spec

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// Taking out a host that a harness itself needs changes nothing, and the plan
// says so, for every harness.
func TestEgressRemoveOfAHostTheHarnessNeeds(t *testing.T) {
	plan := func(h, remove string) (*Spec, *Plan) {
		t.Helper()
		mesh := fmt.Sprintf("projects:\n  a: { path: $ROOT/a, harness: %s, egress: [registry.npmjs.org]%s }\n", h, remove)
		m, _ := setup(t, mesh, map[string]string{"a": ""})
		s := mustResolve(t, m, "a")
		p, err := PlanSpawn(s, Env{Dir: "/h", TZ: "UTC", HostLogin: func(string) bool { return true }})
		if err != nil {
			t.Fatalf("%s: %v", h, err)
		}
		return s, p
	}
	said := func(p *Plan) (out []string) {
		for _, w := range p.Warnings {
			if strings.HasPrefix(w, "egress_remove ") {
				out = append(out, w)
			}
		}
		return out
	}
	hosts := func(p *Plan) []string { return flagValues(createOf(p), "--allow-host") }
	checked := 0
	for _, a := range harness.Where(func(a harness.Adapter) bool { return harness.Runs(a, IsolationVM) }) {
		h := a.Info().Name
		_, p := plan(h, "")
		if w := said(p); len(w) > 0 {
			t.Errorf("%s: %q with nothing removed", h, w)
		}
		all := hosts(p)
		i := slices.IndexFunc(all, func(x string) bool { return x != "registry.npmjs.org" && !strings.HasPrefix(x, "*") })
		if i < 0 {
			continue // it needs none on this login
		}
		checked++
		_, p = plan(h, ", egress_remove: [registry.npmjs.org, "+all[i]+"]")
		w := said(p)
		if len(w) != 1 || !strings.Contains(w[0], all[i]+": "+a.Info().Label+" itself needs it") {
			t.Errorf("%s: removing %s: %q", h, all[i], w)
		}
		if got := hosts(p); !slices.Contains(got, all[i]) || slices.Contains(got, "registry.npmjs.org") {
			t.Errorf("%s may reach %q", h, got)
		}
	}
	if checked < 2 {
		t.Errorf("%d harnesses checked", checked)
	}
}

func TestNotRemoved(t *testing.T) {
	s := &Spec{EgressRemove: []string{"API.example.com", "a.wild.dev", "github.com", "x.y.z", "gone.dev", "wild.dev"}, Egress: []string{"*.y.z", "github.com"}}
	s.SSH.Keys, s.SSH.Hosts = []string{"SHA256:abc"}, []string{"github.com"}
	got := strings.Join(s.notRemoved("H", []string{"api.example.com", "*.wild.dev"}), "\n")
	const still = "egress_remove has no effect on "
	want := still + "API.example.com: H itself needs it, so the agent can still reach it\n" +
		still + "a.wild.dev (as *.wild.dev): H itself needs it, so the agent can still reach it\n" +
		still + "github.com: ssh gives the agent your keys for it, so it can still reach it\n" +
		still + "x.y.z (as *.y.z): egress still allows it"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// The other sandboxes' plans say it too; without one nothing is kept from an
// agent, and egress isn't its limit.
func TestEgressRemoveSaidInEverySandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("neither is offered on Windows")
	}
	mesh := "projects:\n  a: { path: $ROOT/a, isolation: %s, egress_remove: [api.anthropic.com] }\n  b: { path: $ROOT/b }\n"
	_, g, err := gvisorPlan(t, fmt.Sprintf(mesh, "gvisor"), gvEnv, "")
	if err != nil {
		t.Fatal(err)
	}
	_, c, err := containerPlan(t, fmt.Sprintf(mesh, "devcontainer"), docker)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*Plan{g, c} {
		if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "no effect on api.anthropic.com") {
			t.Errorf("%s: %q", p.Isolation, p.Warnings)
		}
	}
}
