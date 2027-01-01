package spec

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/testkit"
)

func crewMesh(subs string) string {
	return "projects:\n  web:\n    path: $ROOT/web\n    model: opus\n    instructions: Be brief.\n    ports: [\"8080:80\"]\n" + subs
}

func vmPlan(t *testing.T, s *Spec) *Plan {
	t.Helper()
	p, err := PlanSpawn(s, Env{Dir: testkit.Abs("/sm"), TZ: "UTC", Isolation: IsolationVM})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Subagents of the same harness change nothing about the sandbox, so adding
// one never has it made again; and whichever of them starts first makes it
// the same.
func TestSubagentsOfTheSameHarness(t *testing.T) {
	m, _ := setup(t, crewMesh(""), map[string]string{"web": ""})
	alone := vmPlan(t, mustResolve(t, m, "web"))
	with, root := setup(t, crewMesh("    subagents:\n      review: { description: Reviews., model: haiku }\n      tests: { instructions: Test it. }\n"), map[string]string{"web": ""})
	whole := mustResolve(t, with, "web")
	main, sub := vmPlan(t, whole), vmPlan(t, mustResolve(t, with, "web/review"))
	labels := func(p *Plan) string { return p.Instance.Labels[LabelCreate] }
	same := func(p *Plan) string {
		return strings.ReplaceAll(strings.Join(p.Instance.Recreate[1].Argv, " "), root, "ROOT")
	}
	if a, b := same(main), same(sub); a != b || labels(main) != labels(sub) {
		t.Errorf("it's another sandbox:\n%s\n%s", a, b)
	}
	if main.Template.Hash != alone.Template.Hash || len(main.Instance.Recreate[1].Argv) != len(alone.Instance.Recreate[1].Argv) {
		t.Errorf("a subagent of the same harness changes the sandbox:\n%s\n%s", alone.Instance.Recreate[1], main.Instance.Recreate[1])
	}

	s := mustResolve(t, with, "web/review")
	if s.Model != "haiku" || s.Instructions != "Be brief." || s.Description != "Reviews." || s.IdleTimeout != Duration(SubIdle) || len(s.Ports) != 0 {
		t.Errorf("review: %+v", s)
	}
	if x := mustResolve(t, with, "web/tests"); x.Model != "opus" || x.Instructions != "Test it." || x.Description != "" {
		t.Errorf("tests: %+v", x)
	}
	if got, want := s.StateDir("/sm"), filepath.Join("/sm", "state", "web", "subs", "review"); got != want {
		t.Errorf("state dir %s, want %s", got, want)
	}
	launch := strings.Join(sub.Rex.NewWindow.Argv, " ")
	for _, want := range []string{"rex window new -s web web/review ", "AGENTYARD_AGENT=web/review", "/state/subs/review", "GIT_AUTHOR_NAME=web/review (agentyard)", "--model haiku"} {
		if !strings.Contains(launch, want) {
			t.Errorf("launch lacks %q: %s", want, launch)
		}
	}
	for _, f := range sub.Render {
		if !strings.Contains(filepath.ToSlash(f.Path), "/state/web/subs/review/") {
			t.Errorf("it writes in another's state: %s", f.Path)
		}
	}
}

// One of another harness brings its hosts, login and program to the sandbox
// they share, and none of the main agent's model.
func TestSubagentOfAnotherHarness(t *testing.T) {
	m, _ := setup(t, crewMesh("    auth: { codex: { mode: reuse } }\n    subagents:\n      codex: { harness: codex }\n"), map[string]string{"web": ""})
	whole, s := mustResolve(t, m, "web"), mustResolve(t, m, "web/codex")
	if s.Harness != "codex" || s.Model != "" {
		t.Errorf("harness %s, model %q", s.Harness, s.Model)
	}
	main, sub := vmPlan(t, whole), vmPlan(t, s)
	if sub.Runs == nil || !strings.HasSuffix(filepath.ToSlash(sub.Runs.Path), "/state/web/bin/codex") {
		t.Errorf("the sandbox they share has no codex on its PATH: %+v", sub.Runs)
	}
	create := main.Instance.Recreate[1].String()
	if create != sub.Instance.Recreate[1].String() {
		t.Errorf("each makes a sandbox of its own:\n%s\n%s", create, sub.Instance.Recreate[1])
	}
	for _, c := range sub.Credentials {
		if !strings.Contains(create, c.Env) {
			t.Errorf("the sandbox can't sign in for it: no %s in %s", c.Env, create)
		}
	}
	if len(sub.Credentials) == 0 {
		t.Error("it has no login")
	}
	for _, h := range []string{"api.anthropic.com", "chatgpt.com"} {
		if !strings.Contains(create, "--allow-host "+h) {
			t.Errorf("%s isn't reachable: %s", h, create)
		}
	}
}

// Without a sandbox it runs in the folder, in a window of its own.
func TestSubagentOnTheHost(t *testing.T) {
	m, _ := setup(t, crewMesh("    subagents:\n      review: {}\n"), map[string]string{"web": ""})
	dir := t.TempDir()
	p, err := PlanSpawn(mustResolve(t, m, "web/review"), Env{Dir: dir, TZ: "UTC", OwnLogin: true, Isolation: IsolationNone, HostExe: "/opt/sm/agentyard"})
	if err != nil {
		t.Fatal(err)
	}
	launch := strings.Join(p.Rex.NewWindow.Argv, " ")
	for _, want := range []string{"-s web web/review ", "AGENTYARD_AGENT=web/review", "AGENTYARD_SOCK=" + filepath.Join(dir, "agents", "web.sock"), filepath.Join(dir, "state", "web", "subs", "review")} {
		if !strings.Contains(launch, want) {
			t.Errorf("launch lacks %q: %s", want, launch)
		}
	}
}

// Where there can't be any, it says why, and the main agent starts without.
func TestNoSubagents(t *testing.T) {
	for _, how := range []string{"lifecycle: ephemeral", "rex: vm"} {
		m, _ := setup(t, crewMesh("    "+how+"\n    subagents:\n      review: { harness: codex }\n"), map[string]string{"web": ""})
		whole := mustResolve(t, m, "web")
		if !slices.ContainsFunc(whole.Warnings, func(w string) bool { return strings.Contains(w, "subagent") }) {
			t.Errorf("%s: no warning: %q", how, whole.Warnings)
		}
		s, err := Resolve(m, "web/review")
		if err == nil {
			_, err = PlanSpawn(s, Env{Dir: testkit.Abs("/sm"), TZ: "UTC", Isolation: IsolationVM})
		}
		if err == nil {
			t.Errorf("%s: it starts", how)
		}
	}
}

// A name that would leave the main agent's state dir isn't one.
func TestSubagentNames(t *testing.T) {
	for _, n := range []string{"..", ".", "a/b", `a\b`, "A B", "", "-x"} {
		_, err := config.ParseMesh("mesh.yaml", []byte("projects:\n  web:\n    path: /w\n    subagents:\n      '"+n+"': {}\n"), testkit.Abs("/home/me"))
		if err == nil {
			t.Errorf("%q is taken as a name", n)
		}
	}
}

// Its main agent says how long a subagent stays, for its own idle_timeout is
// another thing; an entry goes before the defaults.
func TestSubagentLimits(t *testing.T) {
	for _, c := range []struct {
		defaults, entry string
		idle            time.Duration
		up              int
	}{
		{"", "", SubIdle, 0},
		{"", "    idle_timeout: 1h\n", SubIdle, 0},
		{"defaults: { subagent_idle_timeout: off, max_running_subagents: 8 }\n", "", 0, 8},
		{"defaults: { subagent_idle_timeout: off, max_running_subagents: 8 }\n", "    subagent_idle_timeout: 20m\n    max_running_subagents: 1\n", 20 * time.Minute, 1},
	} {
		m, _ := setup(t, c.defaults+crewMesh(c.entry+"    subagents: { review: {} }\n"), map[string]string{"web": ""})
		s, main := mustResolve(t, m, "web/review"), mustResolve(t, m, "web")
		if time.Duration(s.IdleTimeout) != c.idle || s.SubsUp != c.up {
			t.Errorf("%q %q: %v, %d", c.defaults, c.entry, s.IdleTimeout, s.SubsUp)
		}
		if strings.Contains(c.entry, "idle_timeout: 1h") != (time.Duration(main.IdleTimeout) == time.Hour) {
			t.Errorf("the main agent's is %v", main.IdleTimeout)
		}
	}
}

// Instances are a subagent's twins: the sandbox is as it is for one, each has
// a window and a state dir of its own, and a task of theirs begins anew.
func TestInstances(t *testing.T) {
	with := func(n int) string {
		return crewMesh(fmt.Sprintf("    subagents: { report: { description: Reports, session: resume, instances: %d }, other: {} }\n", n))
	}
	m, root := setup(t, with(3), map[string]string{"web": ""})
	single, err := config.ParseMesh("mesh.yaml", []byte(strings.ReplaceAll(with(1), "$ROOT", root)), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	main := mustResolve(t, m, "web")
	var got []string
	for _, s := range main.Subs {
		got = append(got, fmt.Sprintf("%s %s %d %s", s.Address(), s.Session, s.Instances, filepath.ToSlash(s.StateDir(""))))
	}
	want := []string{"web/report fresh 3 state/web/subs/report", "web/report#2 fresh 0 state/web/subs/report.2", "web/report#3 fresh 0 state/web/subs/report.3", "web/other resume 0 state/web/subs/other"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if dirs := SubDirs("", "web", "report"); len(dirs) != config.MaxInstances || filepath.ToSlash(dirs[2]) != "state/web/subs/report.3" {
		t.Errorf("%q", dirs)
	}
	s := mustResolve(t, m, "web/report#2")
	if s.RexWindow() != "web/report#2" || s.VMName() != main.VMName() || s.guestState() != "/state/subs/report.2" {
		t.Errorf("%s %s %s", s.RexWindow(), s.VMName(), s.guestState())
	}
	argv := func(m *config.Mesh) string {
		return strings.Join(vmPlan(t, mustResolve(t, m, "web")).Instance.Recreate[1].Argv, " ")
	}
	if a, b := argv(single), argv(m); a != b {
		t.Errorf("more instances take a new VM:\n%s\n%s", a, b)
	}
}
