package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const subMesh = `version: 1
hosts:
  orb: { url: "ssh://me@orb" }
projects:
  web:
    path: ~/web # the site
    harness: claude
    subagents:
      review: { harness: codex, description: Reviews changes }
      docs:
  api: { path: ~/api }
  far: { host: orb }
orchestrator:
  lead:
    coordinates: [web]
    subagents:
      planner: { model: opus }
peers:
  web: [api, far@orb]
  api: [web]
`

func TestSubagents(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte(subMesh), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.SubagentsOf("web"); len(got) != 2 || got[0].Name != "review" || got[0].Overrides.Harness.V != "codex" || got[1].Name != "docs" {
		t.Fatalf("web's subagents: %+v", got)
	}
	if m.Subagent(Address{Name: "lead", Sub: "planner"}) == nil || m.Subagent(Address{Name: "api", Sub: "planner"}) != nil || m.Subagent(Address{Name: "web"}) != nil {
		t.Error("Subagent finds the wrong ones")
	}
	for _, c := range []struct {
		at    string
		peers []string
	}{
		{"web", []string{"web/review", "web/docs", "api", "far@orb"}},
		{"web/review", []string{"web", "web/docs", "api", "far@orb"}},
		{"api", []string{"web", "web/review", "web/docs"}},
		{"lead", []string{"lead/planner", "web", "web/review", "web/docs"}},
		{"lead/planner", []string{"lead", "web", "web/review", "web/docs"}},
		{"far@orb", nil},
	} {
		if got := m.PeersOf(c.at); !slices.Equal(got, c.peers) {
			t.Errorf("PeersOf(%s) = %v, want %v", c.at, got, c.peers)
		}
	}
	for _, c := range []struct {
		from, to string
		ok       bool
	}{
		{"web", "web/review", true}, {"web/review", "web", true}, {"web/review", "web/docs", true},
		{"web/review", "web/review", false}, {"web/review", "api", true}, {"api", "web/review", true},
		{"web/review", "far/deep@orb", true}, {"web", "far/deep@orb", true}, {"api", "far@orb", false},
		{"web", "lead", false}, {"lead", "web/review", true}, {"lead/planner", "api", false},
	} {
		if got := m.MayMessage(c.from, c.to); got != c.ok {
			t.Errorf("MayMessage(%s, %s) = %v", c.from, c.to, got)
		}
	}
	if err := m.NoAgent("web/reviewer"); !strings.Contains(err.Error(), "did you mean web/review?") {
		t.Error(err)
	}
}

// A subagent with instances is one for links and peers, and each of them has an
// address of its own.
func TestInstances(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte("version: 1\nprojects:\n  web:\n    path: ~/web\n    subagents:\n      report: { instances: 3 }\n      one: { instances: 1 }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	s := m.SubagentsOf("web")
	if !slices.Equal(s[0].Names(), []string{"report", "report#2", "report#3"}) || !slices.Equal(s[1].Names(), []string{"one"}) || s[0].Fields().Instances != 3 {
		t.Errorf("%q %q", s[0].Names(), s[1].Names())
	}
	for addr, ok := range map[string]bool{"web/report": true, "web/report#3": true, "web/report#4": false, "web/one#2": false} {
		if got := m.CheckAgent(addr) == nil; got != ok {
			t.Errorf("%s: %v", addr, got)
		}
	}
	for _, at := range []string{"web/report", "web/report#2"} {
		if got := m.PeersOf(at); !slices.Equal(got, []string{"web", "web/one"}) {
			t.Errorf("PeersOf(%s) = %v", at, got)
		}
	}
	if m.MayMessage("web/report#2", "web/report") || !m.MayMessage("web/report#2", "web") {
		t.Error("MayMessage")
	}
	for addr, want := range map[string]struct {
		first string
		n     int
	}{"web/report#2": {"web/report", 2}, "web/report#16@orb": {"web/report@orb", 16}, "web/report@orb": {"web/report@orb", 1}, "web": {"web", 1}, "web#t-3": {"web#t-3", 1}} {
		if FirstOf(addr) != want.first || Instance(addr) != want.n {
			t.Errorf("%s: %s %d", addr, FirstOf(addr), Instance(addr))
		}
	}
	if MainOf("web/report#2@orb") != "web@orb" {
		t.Error("MainOf")
	}
	for _, bad := range []string{"web/report#1", "web/report#0", "web/report#02", "web/report#17", "web/report#", "web/report#x", "web/report#2#3", "web#2/report", "web/#2"} {
		if a, err := ParseAddress(bad); err == nil {
			t.Errorf("%s parsed as %+v", bad, a)
		}
	}

	path := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nprojects:\n  web: { path: ~/web }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set := func(addr string, n int) error {
		return SetSubagent(path, "/home/me", addr, SubagentUpdate{Instances: &n})
	}
	for _, c := range []struct{ n, want int }{{4, 4}, {1, 0}, {16, 16}, {0, 0}} {
		if err := set("web/report", c.n); err != nil {
			t.Fatal(err)
		}
		m, err := LoadMesh(path, "/home/me")
		if err != nil || m.SubagentsOf("web")[0].Instances != c.want {
			t.Errorf("%d: %+v %v", c.n, m.SubagentsOf("web")[0], err)
		}
	}
	for addr, n := range map[string]int{"web/report": 17, "web/other": -1, "web/report#2": 2} {
		if err := set(addr, n); err == nil {
			t.Errorf("%s: %d was saved", addr, n)
		}
	}
}

func TestSubagentAddress(t *testing.T) {
	for _, s := range []string{"web/review", "web/review@orb", "web@orb", "web"} {
		a, err := ParseAddress(s)
		if err != nil || a.String() != s {
			t.Errorf("%s: %v, %v", s, a, err)
		}
	}
	for _, s := range []string{"web/", "/review", "web/a/b", "web/../x", "web/Re", "web@orb/review", "web//x"} {
		if a, err := ParseAddress(s); err == nil {
			t.Errorf("%s parsed as %+v", s, a)
		}
	}
	if MainOf("web/review@orb") != "web@orb" || MainOf("web") != "web" || MainOf("web#t-1") != "web#t-1" || SubOf("web/review") != "review" || SubOf("web") != "" {
		t.Error("MainOf or SubOf")
	}
	if got := AddressThere("mac", "orb", "web/review"); got != "web/review@mac" {
		t.Error(got)
	}
	if got := AddressThere("mac", "orb", "web/review@orb"); got != "web/review" {
		t.Error(got)
	}
}

func TestSubagentsRefused(t *testing.T) {
	for _, c := range []struct{ with, want string }{
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { egress: [a.com] }\n", "a subagent shares its agent's egress"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { permissions: skip }\n", "a subagent shares its agent's permissions"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { instances: 17 }\n", "more than the 16"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { instances: 0 }\n", "instances"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { harnes: codex }\n", `did you mean "harness"`},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      Review: {}\n", "not a valid name"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: { harness: nope }\n", "not a harness"},
		{"hosts:\n  orb: {}\nprojects:\n  web:\n    host: orb\n    subagents:\n      review: {}\n", "are in the mesh.yaml there"},
		{"projects:\n  web:\n    path: ~/web\n    subagents:\n      review: {}\n  api: { path: ~/api }\npeers:\n  api: [web/review]\n", "write web"},
	} {
		if _, err := ParseMesh("mesh.yaml", []byte("version: 1\n"+c.with), "/home/me"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n%v, want %q", c.with, err, c.want)
		}
	}
	if _, err := ParseRepoSpec("x", []byte("subagents: {}\n")); err == nil {
		t.Error("a repo's own file gave it subagents")
	}
}

func TestEditSubagents(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mesh.yaml")
	const start = `version: 1 # keep
projects:
  # the site
  web: { path: ~/web, harness: claude } # mine
  api:   { path: ~/api }
scratch:
  notes: {}
`
	if err := os.WriteFile(f, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	p := func(s string) *string { return &s }
	do := func(err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(f)
		return string(b)
	}
	got := do(SetSubagent(f, "/home/me", "web/review", SubagentUpdate{New: true, Harness: p("codex"), Description: p("Reviews: changes")}))
	want := strings.Replace(start, "  web: { path: ~/web, harness: claude } # mine\n", `  web: # mine
    path: ~/web
    harness: claude
    subagents:
      review: {harness: codex, description: 'Reviews: changes'}
`, 1)
	if got != want {
		t.Errorf("added:\n%s\nwant:\n%s", got, want)
	}
	got = do(SetSubagent(f, "/home/me", "web/review", SubagentUpdate{Harness: p(""), Instructions: p("Read it.\nSay what's wrong.")}))
	if !strings.Contains(got, "instructions: |-\n") || strings.Contains(got, "codex") {
		t.Errorf("updated:\n%s", got)
	}
	if err := SetSubagent(f, "/home/me", "web/review", SubagentUpdate{New: true}); err == nil {
		t.Error("a second of the same name was added")
	}
	for _, bad := range []string{"web", "nope/x", "web/x--y", "web/x@orb"} {
		if err := SetSubagent(f, "/home/me", bad, SubagentUpdate{New: true}); err == nil {
			t.Errorf("%s was added", bad)
		}
	}
	do(SetSubagent(f, "/home/me", "notes/tidy", SubagentUpdate{New: true, Model: p("opus")}))
	if _, err := ProjectEntry(f, "/home/me", "web/review"); err == nil {
		t.Error("a subagent's address read its agent's entry")
	}
	if err := UpdateProject(f, "/home/me", "web/review", ProjectUpdate{Model: p("x")}); err == nil {
		t.Error("a subagent's address changed its agent's entry")
	}
	if _, err := RemoveProject(f, "/home/me", "web/review"); err == nil {
		t.Error("a subagent's address removed its agent")
	}
	if e, err := ProjectEntry(f, "/home/me", "web"); err != nil || len(e.Other) != 0 {
		t.Errorf("%+v %v", e, err)
	}
	do(RemoveSubagent(f, "/home/me", "web/review"))
	got = do(RemoveSubagent(f, "/home/me", "notes/tidy"))
	if strings.Contains(got, "subagents") || !strings.Contains(got, "  # the site\n") || !strings.Contains(got, "  api:   { path: ~/api }\n") {
		t.Errorf("removed:\n%s", got)
	}
}
