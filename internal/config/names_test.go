package config

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/testkit"
)

// An agent's name is unique on its machine, and free on every other: this
// machine's web, orb's and wtt's are three agents, web, web@orb and web@wtt.

const threeWebs = `version: 1
hosts:
  orb: { url: ssh://orb }
  wtt: { url: ssh://wtt }
projects:
  web: { path: ~/web }
  web@orb: {}
  web@wtt: { host: wtt, auth: { claude: { api_key: env:WTT_KEY } } }
  api: { host: orb }
orchestrator:
  lead: { coordinates: [web, web@orb] }
peers:
  web: [web@orb, web@wtt]
  web@orb: [web]
`

func at(name, host string) Address { return Address{Name: name, Host: host} }

func TestSameNameOnTwoMachines(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte(threeWebs), testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Projects) != 4 || len(m.Warnings) != 0 {
		t.Fatalf("projects %d, warnings %q", len(m.Projects), m.Warnings)
	}
	for _, tc := range []struct {
		a    Address
		key  string
		path string
	}{
		{at("web", ""), "web", testkit.Abs("/home/me/web")},
		{at("web", "orb"), "web@orb", ""},
		{at("web", "wtt"), "web@wtt", ""},
		{at("api", "orb"), "api", ""},
	} {
		p := m.ProjectAt(tc.a)
		if p == nil || p.Key != tc.key || p.Path != tc.path || p.Address() != tc.a {
			t.Errorf("%s = %+v", tc.a, p)
		}
	}
	// A bare name is this machine's, and only this machine's.
	if p := m.Project("web"); p == nil || p.Host != "" {
		t.Errorf("Project(web) = %+v", p)
	}
	if p := m.Project("api"); p != nil {
		t.Errorf("Project(api) is orb's: %+v", p)
	}
	if !m.NameUsed("api") || !m.NameUsed("lead") || m.NameUsed("nope") {
		t.Error("NameUsed")
	}
	if got := m.ProjectAt(at("web", "wtt")).Overrides.Auth.V["claude"].APIKey.String(); got != "env:WTT_KEY" {
		t.Errorf("web@wtt's key = %q", got)
	}
	if !slices.Equal(m.Peers["web"], []string{"web@orb", "web@wtt"}) || !slices.Equal(m.Peers["web@orb"], []string{"web"}) || len(m.Peers["web@wtt"]) != 0 {
		t.Errorf("peers = %v", m.Peers)
	}
	if !slices.Equal(m.Orchestrator("lead").Coordinates, []string{"web", "web@orb"}) {
		t.Errorf("coordinates = %v", m.Orchestrator("lead").Coordinates)
	}
	if got := m.Addresses("web"); !slices.Equal(got, []Address{at("web", ""), at("web", "orb"), at("web", "wtt")}) {
		t.Errorf("Addresses = %v", got)
	}
}

func TestProjectKeys(t *testing.T) {
	const hosts = "hosts:\n  orb: ssh://orb\n  wtt: ssh://wtt\n"
	for _, tc := range []struct{ name, projects, want string }{
		{"the old form", "  web: { host: orb }\n", ""},
		{"the key says it", "  web@orb: {}\n", ""},
		{"both say the same", "  web@orb: { host: orb }\n", ""},
		{"null entry", "  web@orb:\n", ""},
		{"with a path there", "  web@orb: { path: ~/code/web }\n", ""},
		{"a windows path there", "  web@orb: { path: 'C:\\code\\web' }\n", ""},
		{"here and there", "  web: { path: /w }\n  web@orb: {}\n", ""},
		{"there and here", "  web@orb: {}\n  web: { path: /w }\n", ""},
		{"two machines, old and new", "  web: { host: orb }\n  web@wtt: {}\n", ""},
		{"three", "  web: { path: /w }\n  web@orb: {}\n  web@wtt: {}\n", ""},
		{"an orchestrator's name there", "  lead@orb: {}\n  a: { path: /a }\norchestrator:\n  lead: { coordinates: [a, lead@orb] }\n", ""},

		{"one address twice", "  web: { host: orb }\n  web@orb: {}\n", `mesh.yaml:7:3: projects.web@orb: web@orb is listed twice (projects.web too, line 6)`},
		{"the same key twice", "  web@orb: {}\n  web@orb: {}\n", `projects: duplicate key "web@orb"`},
		{"key and host disagree", "  web@orb: { host: wtt }\n", `projects.web@orb.host: the key says orb, and host: says wtt`},
		{"key says there, host says here", "  web@orb: { host: local }\n", `projects.web@orb.host: the key says orb, and host: says local`},
		{"@local", "  web@local: { path: /w }\n", `projects.web@local: this machine's project is written web`},
		{"no machine", "  web@: {}\n", `projects.web@: "" is not a machine's name`},
		{"no name", "  '@orb': {}\n", `projects.@orb: "" is not a valid name`},
		{"two @", "  web@orb@wtt: {}\n", `projects.web@orb@wtt: "orb@wtt" is not a machine's name`},
		{"an unknown machine", "  web@nowhere: {}\n", `mesh.yaml:6:3: projects.web@nowhere: unknown host "nowhere" (define it under hosts:)`},
		{"a bad name before @", "  We_b@orb: {}\n", `projects.We_b@orb: "We_b" is not a valid name`},
		{"a bad machine", "  web@Orb: {}\n", `projects.web@Orb: "Orb" is not a machine's name`},
		{"a local one without a path", "  web@orb: {}\n  web: {}\n", `projects.web: missing path`},
		{"reads across machines", "  web: { path: /w, reads: [web@orb] }\n  web@orb: {}\n", `projects.web.reads[0]: read-only mounts work only between projects on the same host`},
		{"reads itself, not its namesake", "  web: { path: /w, reads: [web] }\n  web@orb: {}\n", `projects.web.reads[0]: a project can't read itself`},
		{"a namesake isn't its own peer", "  web: { path: /w }\n  web@orb: {}\npeers:\n  web: [web]\n", `peers.web[0]: an agent can't be its own peer`},
		{"a machine's name", "  orb@wtt: {}\n", ""}, // loads, with a warning (below)
	} {
		m, err := ParseMesh("mesh.yaml", []byte("version: 1\n"+hosts+"projects:\n"+tc.projects), testkit.Abs("/home/me"))
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		case tc.name == "a machine's name" && (len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], "machine's name")):
			t.Errorf("%s: warnings %q", tc.name, m.Warnings)
		}
	}
	// A namesake on another machine is a peer like any other, and reads
	// name this machine's projects.
	m, err := ParseMesh("mesh.yaml", []byte("version: 1\n"+hosts+"projects:\n  web: { path: /w, reads: [api] }\n  api: { path: /a }\n  api@orb: {}\n  web@orb: {}\npeers:\n  web: [web@orb]\n"), testkit.Abs("/home/me"))
	if err != nil || !slices.Equal(m.Peers["web"], []string{"web@orb"}) {
		t.Errorf("peers of a namesake: %v %v", m, err)
	}
}

// What a name that isn't where it was looked for may have meant.
func TestWhichOne(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte(threeWebs+"  api@orb: [web]\n"), testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	only, err := ParseMesh("mesh.yaml", []byte("version: 1\nhosts: { orb: ssh://orb, wtt: ssh://wtt }\nprojects:\n  web@orb: {}\n  web@wtt: {}\n  api: { host: orb }\n  here: { path: /h }\n"), testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		m    *Mesh
		s    string
		want string // an address, or a part of the error
	}{
		{m, "web", "web"},
		{m, "web@orb", "web@orb"},
		{m, "web@local", "web"},
		{m, "lead", "lead"},
		{m, "api", `"api": api is on host orb: write api@orb`},
		{m, "api@wtt", `"api@wtt": api is on host orb: write api@orb`},
		{m, "lead@orb", `unknown agent "lead@orb"`},
		{m, "nope", `unknown agent "nope"`},
		{only, "web", `"web": web is on orb and wtt: write web@orb or web@wtt`},
		{only, "here@orb", `"here@orb" is a local project: write here`},
	} {
		a, err := tc.m.lookupAddress(tc.s)
		if err == nil && a.String() != tc.want || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("lookupAddress(%s) = %v, %v; want %q", tc.s, a, err, tc.want)
		}
	}
	// What someone typed: a bare name is this machine's, else the one
	// machine's that has it; never a guess between two.
	for _, tc := range []struct {
		m    *Mesh
		s    string
		want string
	}{
		{m, "web", "web"},
		{m, "web@wtt", "web@wtt"},
		{m, "api", "api@orb"},
		{m, "api@orb", "api@orb"},
		{m, "api@wtt", ""},
		{m, "lead", ""}, // the orchestrator here, not a project
		{m, "nope", ""},
		{only, "web", "web is on orb and wtt: write web@orb or web@wtt"},
		{only, "api", "api@orb"},
		{only, "Bad Name", ""},
	} {
		p, err := tc.m.FindProject(tc.s)
		got := ""
		if p != nil {
			got = p.Address().String()
		}
		if err == nil && got != tc.want || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("FindProject(%s) = %q, %v; want %q", tc.s, got, err, tc.want)
		}
	}
	if err := only.CheckAgent("web"); err == nil || !strings.Contains(err.Error(), "write web@orb or web@wtt") {
		t.Errorf("CheckAgent(web) = %v", err)
	}
	if err := m.NoAgent("wbe"); !strings.Contains(err.Error(), "agents: api@orb, lead, web, web@orb, web@wtt") {
		t.Errorf("NoAgent = %v", err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// loaded is the file, which must parse.
func loaded(t *testing.T, path string) *Mesh {
	t.Helper()
	m, err := LoadMesh(path, testkit.Abs("/home/me"))
	if err != nil {
		t.Fatalf("%v\n%s", err, readFile(t, path))
	}
	return m
}

// A file with no two agents of one name is written as agentyard 0.9.0 wrote
// it, which 0.9.0 can read; a name@host key appears with the pair.
func TestRemoteProjectIsWrittenAsBefore(t *testing.T) {
	home := testkit.Abs("/home/me")
	path := writeMesh(t, "version: 1\n# mine\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\nprojects:\n  a: { path: ~/a } # the first\n")
	for _, add := range [][2]string{{"trainer", "orb"}, {"web", "orb"}, {"docs", "wtt"}} {
		if err := AddRemoteProject(path, home, add[0], add[1]); err != nil {
			t.Fatal(err)
		}
	}
	want := "version: 1\n# mine\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\nprojects:\n  a: { path: ~/a } # the first\n  trainer: { host: orb }\n  web: { host: orb }\n  docs: { host: wtt }\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("no pair yet:\n%s", got)
	}
	// The same name on a second machine, and a name this machine has.
	if err := AddRemoteProject(path, home, "web", "wtt"); err != nil {
		t.Fatal(err)
	}
	if err := AddRemoteProject(path, home, "a", "orb"); err != nil {
		t.Fatal(err)
	}
	if err := AddRemoteProject(path, home, "a", "orb"); err != nil {
		t.Fatalf("again: %v", err)
	}
	if got := readFile(t, path); got != want+"  web@wtt: {}\n  a@orb: {}\n" {
		t.Fatalf("pairs:\n%s", got)
	}
	m := loaded(t, path)
	for _, a := range []Address{at("a", ""), at("a", "orb"), at("web", "orb"), at("web", "wtt"), at("trainer", "orb"), at("docs", "wtt")} {
		if m.ProjectAt(a) == nil {
			t.Errorf("%s isn't listed", a)
		}
	}
}

// This machine's own project gets the bare key, as it always did: another
// machine's that had it is renamed in place, and nothing else moves.
func TestAddHereWhatAnotherMachineHas(t *testing.T) {
	home := testkit.Abs("/home/me")
	dir := testkit.Abs("/home/me/code/web")
	for _, tc := range []struct{ name, before, after string }{
		{"one line", "version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  # orb's\n  web: { host: orb } # there\n  a: { path: ~/a }\npeers:\n  a: [web@orb]\n",
			"version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  # orb's\n  web@orb: { host: orb } # there\n  a: { path: ~/a }\n  web: { path: ~/code/web }\npeers:\n  a: [web@orb]\n"},
		{"a block entry", "version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web:\n    host: orb\n    auth: { claude: { api_key: env:K } }\n",
			"version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web@orb:\n    host: orb\n    auth: { claude: { api_key: env:K } }\n  web: { path: ~/code/web }\n"},
		{"CRLF", "version: 1\r\nhosts:\r\n  orb: { url: ssh://orb }\r\nprojects:\r\n  web: { host: orb }\r\n",
			"version: 1\r\nhosts:\r\n  orb: { url: ssh://orb }\r\nprojects:\r\n  web@orb: { host: orb }\r\n  web: { path: ~/code/web }\n"},
		{"an anchor", "version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web: &there { host: orb }\n  api: *there\n",
			"version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web@orb: &there { host: orb }\n  api: *there\n  web: { path: ~/code/web }\n"},
		{"deeper indentation", "version: 1\nhosts:\n    orb: { url: ssh://orb }\nprojects:\n    web: { host: orb }\n",
			"version: 1\nhosts:\n    orb: { url: ssh://orb }\nprojects:\n    web@orb: { host: orb }\n    web: { path: ~/code/web }\n"},
	} {
		path := writeMesh(t, tc.before)
		if err := AddProject(path, home, "web", dir); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := readFile(t, path); got != tc.after {
			t.Errorf("%s:\n%q\nwant\n%q", tc.name, got, tc.after)
		}
		m := loaded(t, path)
		if p := m.Project("web"); p == nil || p.Path != dir || m.ProjectAt(at("web", "orb")) == nil {
			t.Errorf("%s: %+v", tc.name, m.Projects)
		}
		// A second time it's this machine's name that's taken.
		if err := AddProject(path, home, "web", testkit.Abs("/elsewhere")); err == nil || !strings.Contains(err.Error(), "web is already an agent on this machine") {
			t.Errorf("%s: twice: %v", tc.name, err)
		}
	}
	// Where the key isn't written plainly, the file is written again from
	// its nodes: the same agents, and the comments.
	for _, before := range []string{
		"version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  \"web\": { host: orb } # there\n",
		"version: 1\nhosts: { orb: { url: ssh://orb } }\nprojects: { web: { host: orb } }\n",
		"version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  ? web\n  : { host: orb }\n",
	} {
		path := writeMesh(t, before)
		if err := AddProjectEntry(path, home, "web", dir, Entry{Egress: []string{"a.com"}}); err != nil {
			t.Errorf("%q: %v", before, err)
			continue
		}
		m := loaded(t, path)
		if p := m.Project("web"); p == nil || p.Path != dir || !slices.Equal(p.Overrides.Egress.V, []string{"a.com"}) || m.ProjectAt(at("web", "orb")) == nil || len(m.Projects) != 2 {
			t.Errorf("%q became\n%s", before, readFile(t, path))
		}
		if strings.Contains(before, "# there") && !strings.Contains(readFile(t, path), "# there") {
			t.Errorf("lost the comment:\n%s", readFile(t, path))
		}
	}
}

// Every edit of one of three namesakes leaves the other two as they were.
func TestEditsKeepNamesakesApart(t *testing.T) {
	home := testkit.Abs("/home/me")
	entries := func(t *testing.T, path string) map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, l := range strings.Split(readFile(t, path), "\n") {
			if k, _, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") {
				out[k] = l
			}
		}
		return out
	}
	same := func(t *testing.T, was, now map[string]string, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if was[k] != now[k] {
				t.Errorf("%s changed: %q, was %q", k, now[k], was[k])
			}
		}
	}
	t.Run("a key kept here", func(t *testing.T) {
		path := writeMesh(t, threeWebs)
		was := entries(t, path)
		if err := SetKeptKey(path, home, "web@orb", "claude", SecretRef{Scheme: "env", Name: "ORB_KEY"}); err != nil {
			t.Fatal(err)
		}
		m := loaded(t, path)
		if got := m.ProjectAt(at("web", "orb")).Overrides.Auth.V["claude"].APIKey.String(); got != "env:ORB_KEY" {
			t.Errorf("web@orb's key = %q\n%s", got, readFile(t, path))
		}
		if !strings.Contains(readFile(t, path), "\n  web@orb: { auth: {claude: {api_key: 'env:ORB_KEY'}} }\n") {
			t.Errorf("its entry:\n%s", readFile(t, path))
		}
		if m.Project("web").Overrides.Auth.Set || m.ProjectAt(at("web", "wtt")).Overrides.Auth.V["claude"].APIKey.String() != "env:WTT_KEY" {
			t.Errorf("another web's key changed:\n%s", readFile(t, path))
		}
		same(t, was, entries(t, path), "web", "web@wtt", "api", "lead")
		// And taken out again.
		if err := SetKeptKey(path, home, "web@orb", "claude", SecretRef{}); err != nil {
			t.Fatal(err)
		}
		if m := loaded(t, path); m.ProjectAt(at("web", "orb")).Overrides.Auth.Set || readFile(t, path) != threeWebs {
			t.Errorf("still kept, or not as it was:\n%s", readFile(t, path))
		}
		same(t, was, entries(t, path), "web", "web@wtt", "api")
	})
	t.Run("settings", func(t *testing.T) {
		path := writeMesh(t, threeWebs)
		was := entries(t, path)
		model := "opus"
		if err := UpdateProject(path, home, "web", ProjectUpdate{Model: &model}); err != nil {
			t.Fatal(err)
		}
		m := loaded(t, path)
		if m.Project("web").Overrides.Model.V != "opus" || m.ProjectAt(at("web", "orb")).Overrides.Model.Set {
			t.Errorf("after:\n%s", readFile(t, path))
		}
		same(t, was, entries(t, path), "web@orb", "web@wtt", "api")
		// Another machine's settings are set there.
		if err := UpdateProject(path, home, "web@orb", ProjectUpdate{Model: &model}); err == nil || !strings.Contains(err.Error(), "web@orb runs on host orb") {
			t.Errorf("web@orb: %v", err)
		}
		f, err := ProjectEntry(path, home, "web@wtt")
		if err != nil || f.Host != "wtt" || f.Auth["claude"].APIKey.Name != "WTT_KEY" {
			t.Errorf("ProjectEntry(web@wtt) = %+v, %v", f, err)
		}
		if f, err := ProjectEntry(path, home, "web"); err != nil || f.Host != "" || f.Model != "opus" {
			t.Errorf("ProjectEntry(web) = %+v, %v", f, err)
		}
		if err := SetEntryLists(path, home, "web", Entry{Egress: []string{"x.com"}}, false, true); err != nil {
			t.Fatal(err)
		}
		if m := loaded(t, path); !slices.Equal(m.Project("web").Overrides.Egress.V, []string{"x.com"}) || m.ProjectAt(at("web", "orb")).Overrides.Egress.Set {
			t.Errorf("egress:\n%s", readFile(t, path))
		}
	})
	t.Run("remove", func(t *testing.T) {
		for _, tc := range []struct {
			addr string
			left []string
			refs []string
		}{
			{"web", []string{"api@orb", "web@orb", "web@wtt"}, []string{"orchestrator.lead.coordinates", "peers.web", "peers.web@orb"}},
			{"web@orb", []string{"api@orb", "web", "web@wtt"}, []string{"orchestrator.lead.coordinates", "peers.web@orb", "peers.web"}},
			{"web@wtt", []string{"api@orb", "web", "web@orb"}, []string{"peers.web"}},
		} {
			path := writeMesh(t, threeWebs)
			refs, err := RemoveProject(path, home, tc.addr)
			if err != nil {
				t.Errorf("%s: %v", tc.addr, err)
				continue
			}
			m := loaded(t, path)
			var left []string
			for _, p := range m.Projects {
				left = append(left, p.Address().String())
			}
			slices.Sort(left)
			if !slices.Equal(left, tc.left) || !slices.Equal(refs, tc.refs) {
				t.Errorf("%s: left %v, refs %v\n%s", tc.addr, left, refs, readFile(t, path))
			}
			for from, to := range m.Peers {
				if from == tc.addr || slices.Contains(to, tc.addr) {
					t.Errorf("%s is still in peers: %v", tc.addr, m.Peers)
				}
			}
		}
		// Neither a name that's only on other machines, nor one that isn't there.
		path := writeMesh(t, threeWebs)
		before := readFile(t, path)
		for addr, want := range map[string]string{
			"api":         `no agent "api": api is on host orb, so write api@orb`,
			"web@nowhere": `no agent "web@nowhere": web is here and on orb and wtt, so write web, web@orb or web@wtt`,
			"lead@orb":    `no agent "lead@orb" (agents: `,
			"nope":        `no agent "nope" (agents: `,
			"Not A Name":  `no agent "Not A Name" (agents: `,
		} {
			if _, err := RemoveProject(path, home, addr); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("%s: %v", addr, err)
			}
		}
		if _, err := RemoveProject(path, home, "lead"); err == nil || !strings.Contains(err.Error(), "orchestrator") {
			t.Errorf("lead: %v", err)
		}
		if readFile(t, path) != before {
			t.Error("a refused removal changed the file")
		}
		// A read of this machine's web stays when orb's goes, and goes with its own.
		path = writeMesh(t, "version: 1\nhosts: { orb: ssh://orb }\nprojects:\n  web: { path: /w }\n  ui: { path: /u, reads: [web] }\n  web@orb: {}\n")
		if refs, err := RemoveProject(path, home, "web@orb"); err != nil || len(refs) != 0 || !slices.Equal(loaded(t, path).Project("ui").Overrides.Reads.V, []string{"web"}) {
			t.Errorf("reads after web@orb went: %v %v\n%s", refs, err, readFile(t, path))
		}
		if refs, err := RemoveProject(path, home, "web"); err != nil || !slices.Equal(refs, []string{"projects.ui.reads"}) {
			t.Errorf("reads after web went: %v %v", refs, err)
		}
	})
	t.Run("a machine goes", func(t *testing.T) {
		path := writeMesh(t, threeWebs)
		was := entries(t, path)
		refs, err := RemoveHost(path, home, "orb")
		if err != nil {
			t.Fatal(err)
		}
		m := loaded(t, path)
		if m.Project("web") == nil || m.ProjectAt(at("web", "wtt")) == nil || len(m.Projects) != 2 || m.Host("orb") != nil {
			t.Errorf("after:\n%s", readFile(t, path))
		}
		if !slices.Equal(refs, []string{"projects.web@orb", "projects.api", "orchestrator.lead.coordinates", "peers.web", "peers.web@orb"}) {
			t.Errorf("refs = %q", refs)
		}
		if !slices.Equal(m.Peers["web"], []string{"web@wtt"}) || !slices.Equal(m.Orchestrator("lead").Coordinates, []string{"web"}) {
			t.Errorf("peers %v, coordinates %v", m.Peers, m.Orchestrator("lead").Coordinates)
		}
		_ = was
		// The one machine that has the old-form key of a name this machine uses too.
		path = writeMesh(t, "version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web@orb: { host: orb }\n  web: { path: ~/web }\n")
		if _, err := RemoveHost(path, home, "orb"); err != nil {
			t.Fatal(err)
		}
		if m := loaded(t, path); m.Project("web") == nil || len(m.Projects) != 1 {
			t.Errorf("this machine's web went with orb:\n%s", readFile(t, path))
		}
	})
	t.Run("links", func(t *testing.T) {
		path := writeMesh(t, "version: 1\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\nprojects:\n  web: { path: ~/web }\n  web@orb: {}\n  web@wtt: {}\n  lead@orb: {}\n")
		if _, err := Peer(path, home, "web", "web@orb", false); err != nil {
			t.Fatal(err)
		}
		if _, err := Peer(path, home, "web@wtt", "web", true); err != nil {
			t.Fatal(err)
		}
		m := loaded(t, path)
		if !slices.Equal(m.Peers["web"], []string{"web@orb"}) || !slices.Equal(m.Peers["web@orb"], []string{"web"}) || !slices.Equal(m.Peers["web@wtt"], []string{"web"}) {
			t.Errorf("peers = %v\n%s", m.Peers, readFile(t, path))
		}
		if _, err := Peer(path, home, "web", "web", false); err == nil {
			t.Error("web was linked to itself")
		}
		if _, err := Unpeer(path, home, "web", "web@orb", false); err != nil {
			t.Fatal(err)
		}
		if m := loaded(t, path); len(m.Peers["web"]) != 0 || len(m.Peers["web@orb"]) != 0 || !slices.Equal(m.Peers["web@wtt"], []string{"web"}) {
			t.Errorf("after unlinking: %v", m.Peers)
		}
		// An orchestrator here may be called what a project there is, and
		// coordinates either web.
		if err := SetOrchestrator(path, home, "lead", OrchestratorEntry{New: true, Coordinates: []string{"web@orb", "lead@orb"}}); err != nil {
			t.Fatal(err)
		}
		if ch, err := Coordinate(path, home, "lead", "web", true); err != nil || !ch {
			t.Fatalf("coordinate web: %v %v", ch, err)
		}
		if _, err := Peer(path, home, "lead", "web@wtt", false); err != nil {
			t.Fatalf("a link from the orchestrator: %v", err)
		}
		m = loaded(t, path)
		if !slices.Equal(m.Orchestrator("lead").Coordinates, []string{"web@orb", "lead@orb", "web", "web@wtt"}) {
			t.Errorf("coordinates = %v", m.Orchestrator("lead").Coordinates)
		}
		// lead@orb is a project: it may have peers, which lead here may not.
		if _, err := Peer(path, home, "lead@orb", "web", true); err != nil {
			t.Errorf("lead@orb to web: %v", err)
		}
		if ch, err := Coordinate(path, home, "lead", "web@orb", false); err != nil || !ch {
			t.Fatalf("uncoordinate web@orb: %v %v", ch, err)
		}
		if m := loaded(t, path); !slices.Equal(m.Orchestrator("lead").Coordinates, []string{"lead@orb", "web", "web@wtt"}) {
			t.Errorf("coordinates = %v", m.Orchestrator("lead").Coordinates)
		}
		// A project here can't take the orchestrator's name; one there has it.
		if err := AddProject(path, home, "lead", testkit.Abs("/x")); err == nil || !strings.Contains(err.Error(), "lead is already an agent on this machine") {
			t.Errorf("a project called lead here: %v", err)
		}
		if err := SetOrchestrator(path, home, "web", OrchestratorEntry{New: true, Coordinates: []string{"web@orb"}}); err == nil || !strings.Contains(err.Error(), "already a project's name") {
			t.Errorf("an orchestrator called web: %v", err)
		}
	})
}

// A pair is made and unmade, in every order, and the file is a mesh at
// each step.
func TestPairMadeAndUnmade(t *testing.T) {
	home := testkit.Abs("/home/me")
	dir := testkit.Abs("/home/me/web")
	const start = "version: 1\n# hosts\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\n\n# projects\nprojects:\n  a: { path: ~/a }\n\n# links\npeers:\n  a: []\n"
	steps := map[string]func(path string) error{
		"+web":     func(p string) error { return AddProject(p, home, "web", dir) },
		"+web@orb": func(p string) error { return AddRemoteProject(p, home, "web", "orb") },
		"+web@wtt": func(p string) error { return AddRemoteProject(p, home, "web", "wtt") },
		"-web":     func(p string) error { _, err := RemoveProject(p, home, "web"); return err },
		"-web@orb": func(p string) error { _, err := RemoveProject(p, home, "web@orb"); return err },
		"-web@wtt": func(p string) error { _, err := RemoveProject(p, home, "web@wtt"); return err },
	}
	for _, order := range [][]string{
		{"+web", "+web@orb", "+web@wtt", "-web", "-web@orb", "-web@wtt"},
		{"+web@orb", "+web", "-web@orb", "+web@orb", "-web", "+web"},
		{"+web@orb", "+web@wtt", "+web", "-web@wtt", "-web", "+web", "-web@orb"},
		{"+web@wtt", "+web@orb", "-web@wtt", "+web", "+web@wtt", "-web@orb", "-web", "-web@wtt"},
	} {
		path := writeMesh(t, start)
		want := map[string]bool{}
		for i, step := range order {
			if err := steps[step](path); err != nil {
				t.Fatalf("%v, step %d (%s): %v\n%s", order, i, step, err, readFile(t, path))
			}
			want[step[1:]] = step[0] == '+'
			m := loaded(t, path)
			for addr, there := range want {
				a, _ := ParseAddress(addr)
				if (m.ProjectAt(a) != nil) != there {
					t.Fatalf("%v, after %s: %s there = %v\n%s", order, step, addr, !there, readFile(t, path))
				}
			}
			if m.Project("a") == nil || !strings.Contains(readFile(t, path), "# hosts") {
				t.Fatalf("%v, after %s: a or the comments went\n%s", order, step, readFile(t, path))
			}
		}
	}
}

// What the other machine must say names this machine's agent by the key it
// can have there.
func TestAllowThereNamesakes(t *testing.T) {
	if got, want := AllowThere("mac", "orb", nil, [2]string{"web", "api@orb"}, [2]string{"api@orb", "web"}), "projects: { web: { host: mac } }\npeers: { web@mac: [api], api: [web@mac] }"; got != want {
		t.Errorf("no namesake:\n%s", got)
	}
	got := AllowThere("mac", "orb", []string{"docs"}, [2]string{"web", "web@orb"}, [2]string{"web@orb", "web"}, [2]string{"ui", "web@orb"}, [2]string{"docs", "web@orb"})
	if want := "projects: { web@mac: {}, ui: { host: mac }, docs@mac: {} }\npeers: { web@mac: [web], web: [web@mac], ui@mac: [web], docs@mac: [web] }"; got != want {
		t.Errorf("a namesake:\n%s", got)
	}
	// It is a mesh.yaml's lines, on a machine that has a web of its own.
	if _, err := ParseMesh("mesh.yaml", []byte("hosts: { mac: {} }\n"+strings.Replace(got, "projects: { ", "projects: { web: { path: /w }, docs: { path: /d }, ", 1)+"\n"), testkit.Abs("/home/u")); err != nil {
		t.Errorf("as that machine's mesh.yaml: %v", err)
	}
}

// Two kinds of name that a new agent can't have, and one from before keeps.
func TestNewNames(t *testing.T) {
	for name, want := range map[string]string{
		"web": "", "a-b": "", "mesh2": "", "my-mesh": "", "a-b-c": "",
		"mesh":     "agentyard's own name for the orchestrators' session",
		"a--b":     "two dashes in a row",
		"web--t-1": "two dashes in a row",
		"a---b":    "two dashes in a row",
		"Web":      "not a valid name",
		"":         "not a valid name",
		"a-":       "ends with a dash",
	} {
		if err := NewName(name); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", name, err)
		}
	}
	// A mesh.yaml from before has both: it is read, edited and added to.
	home := t.TempDir()
	path := filepath.Join(home, "mesh.yaml")
	const before = "hosts:\n  orb: {}\nprojects:\n  mesh: { path: ~/mesh }\n  a--b: { path: ~/ab }\norchestrator:\n  x--y: { coordinates: [mesh] }\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMesh(path, home)
	if err != nil || m.Project("mesh") == nil || m.Project("a--b") == nil || m.Orchestrator("x--y") == nil {
		t.Fatalf("a mesh.yaml from before: %v", err)
	}
	d := "about it"
	if err := UpdateProject(path, home, "mesh", ProjectUpdate{Description: &d}); err != nil {
		t.Errorf("changing one from before: %v", err)
	}
	if err := SetOrchestrator(path, home, "x--y", OrchestratorEntry{Coordinates: []string{"mesh", "a--b"}}); err != nil {
		t.Errorf("changing an orchestrator from before: %v", err)
	}
	if _, err := Peer(path, home, "mesh", "a--b", false); err != nil {
		t.Errorf("linking two from before: %v", err)
	}
	// Another machine's agent of such a name was added there before: listed.
	for _, name := range []string{"mesh", "c--d"} {
		if err := AddRemoteProject(path, home, name, "orb"); err != nil {
			t.Errorf("listing orb's %s: %v", name, err)
		}
	}
	// New ones aren't added, by any way in.
	for _, name := range []string{"mesh", "e--f"} {
		if err := AddProject(path, home, name, filepath.Join(home, "new")); err == nil {
			t.Errorf("a new project %s", name)
		}
		if err := AddProjectEntry(path, home, name, filepath.Join(home, "new"), Entry{}); err == nil {
			t.Errorf("a new project %s, with an entry", name)
		}
		if err := SetOrchestrator(path, home, name, OrchestratorEntry{}); err == nil {
			t.Errorf("a new orchestrator %s", name)
		}
	}
	m, err = LoadMesh(path, home)
	if err != nil || len(m.Projects) != 4 || len(m.Orchestrators) != 1 {
		t.Errorf("after it all: %v, %d projects", err, len(m.Projects))
	}
}

// Edits in any order, on files written every way, keep each address's entry
// its own: after every edit the file still reads, lists exactly the agents
// it should with the settings they were given and the links between them,
// keeps its comments, and an edit that's refused changes nothing. (Line ends
// aren't looked at: an edited line of a CRLF file is written with LF, as it
// was before names could repeat.)
func TestRandomEditsKeepNamesakesApart(t *testing.T) {
	// What the editors won't write as text (a new entry in a list on one
	// line, an anchored entry) they refuse, and say to edit by hand.
	byHand := func(err error) bool { return strings.Contains(err.Error(), "by hand") }
	home := testkit.Abs("/home/me")
	bases := map[string]string{
		"block":   "# keep me 1\nversion: 1\nhosts:\n  orb: { url: ssh://orb } # keep me 2\n  wtt: { url: ssh://wtt }\nprojects:\n  # keep me 3\n  web: { path: ~/web } # keep me 4\n  api:\n    host: orb # keep me 5\npeers:\n  web: [api@orb] # keep me 6\n",
		"flow":    "version: 1\nhosts: { orb: { url: ssh://orb }, wtt: { url: ssh://wtt } }\nprojects: { web: { path: ~/web }, api: { host: orb } } # keep me 1\npeers: { web: [api@orb] }\n",
		"none":    "version: 1 # keep me 1\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\n",
		"empty":   "version: 1\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\n# keep me 1\nprojects: {}\npeers: {}\n",
		"anchors": "version: 1\nhosts:\n  orb: &orb { url: ssh://orb }\n  wtt: { url: ssh://wtt }\nprojects:\n  web: &web { path: ~/web } # keep me 1\n  \"api\": { host: orb }\n  db@wtt: {} # keep me 2\n",
		"pairs":   "version: 1\nhosts:\n  orb: { url: ssh://orb }\n  wtt: { url: ssh://wtt }\nprojects:\n  web@orb: {}\n  web: { path: ~/web }\n  web@wtt: { host: wtt } # keep me 1\n  db: { host: wtt }\n  db@orb: {}\npeers:\n  web@orb: [web, web@wtt]\n  web: [web@orb]\n",
	}
	bases["crlf"] = strings.ReplaceAll(bases["block"], "\n", "\r\n")
	bases["crlf pairs"] = strings.ReplaceAll(bases["pairs"], "\n", "\r\n")
	names, hosts := []string{"web", "api", "db"}, []string{"", "orb", "wtt"}
	type model struct {
		mark  map[string]string          // address → the setting it was last given ("" none)
		peers map[string]map[string]bool // from → to
	}
	read := func(t *testing.T, path string) (model, map[string]string) {
		t.Helper()
		m, err := LoadMesh(path, home)
		if err != nil {
			t.Fatalf("it doesn't read any more: %v\n%s", err, readFile(t, path))
		}
		got, keys := model{map[string]string{}, map[string]map[string]bool{}}, map[string]string{}
		for _, p := range m.Projects {
			a := p.Address().String()
			if _, twice := got.mark[a]; twice {
				t.Fatalf("%s is listed twice\n%s", a, readFile(t, path))
			}
			got.mark[a], keys[a] = p.Overrides.Description.V+p.Overrides.Auth.V["claude"].APIKey.Name, p.Key
			if p.Host == "" && p.Key != p.Name {
				t.Fatalf("this machine's %s has the key %s", p.Name, p.Key)
			}
		}
		for from, to := range m.Peers {
			for _, x := range to {
				if got.peers[from] == nil {
					got.peers[from] = map[string]bool{}
				}
				got.peers[from][x] = true
			}
		}
		return got, keys
	}
	same := func(a, b model) bool {
		if !maps.Equal(a.mark, b.mark) || len(a.peers) != len(b.peers) {
			return false
		}
		for from, to := range a.peers {
			if !maps.Equal(to, b.peers[from]) {
				return false
			}
		}
		return true
	}
	for name, base := range bases {
		for seed := range 12 {
			t.Run(fmt.Sprintf("%s %d", name, seed), func(t *testing.T) {
				rnd := rand.New(rand.NewPCG(uint64(seed), 7))
				path := filepath.Join(t.TempDir(), "mesh.yaml")
				if err := os.WriteFile(path, []byte(base), 0o600); err != nil {
					t.Fatal(err)
				}
				want, _ := read(t, path)
				comments := strings.Count(base, "# keep me")
				var did []string
				for step := range 40 {
					addr := Address{Name: names[rnd.IntN(len(names))], Host: hosts[rnd.IntN(len(hosts))]}
					other := Address{Name: names[rnd.IntN(len(names))], Host: hosts[rnd.IntN(len(hosts))]}
					a, b := addr.String(), other.String()
					_, has := want.mark[a]
					_, hasOther := want.mark[b]
					before := readFile(t, path)
					_, keysBefore := read(t, path)
					var err error
					must := "" // "ok", "fail", or "" where either is right
					next := model{maps.Clone(want.mark), map[string]map[string]bool{}}
					for from, to := range want.peers {
						next.peers[from] = maps.Clone(to)
					}
					what := ""
					switch op := rnd.IntN(7); op {
					case 0: // add
						if addr.Host == "" {
							what = "add " + a
							err = AddProject(path, home, addr.Name, filepath.Join(home, addr.Name))
						} else {
							what = "list " + a
							err = AddRemoteProject(path, home, addr.Name, addr.Host)
						}
						if must = "ok"; has && addr.Host == "" {
							must = "fail"
						}
						if !has {
							next.mark[a] = ""
						}
					case 1: // remove
						what = "remove " + a
						_, err = RemoveProject(path, home, a)
						if must = "fail"; has {
							must = "ok"
						}
						delete(next.mark, a)
						delete(next.peers, a)
						for from, to := range next.peers {
							if delete(to, a); len(to) == 0 {
								delete(next.peers, from)
							}
						}
					case 2: // a setting of its own
						mark := fmt.Sprintf("M%d", step)
						if addr.Host == "" {
							what = "describe " + a
							err = UpdateProject(path, home, a, ProjectUpdate{Description: &mark})
						} else {
							what = "key for " + a
							err = SetKeptKey(path, home, a, "claude", SecretRef{Scheme: "env", Name: mark})
						}
						if must = "fail"; has {
							must = "ok"
						}
						next.mark[a] = mark
					case 3, 4: // link
						one := op == 4
						what = fmt.Sprintf("peer %s %s (one way: %v)", a, b, one)
						_, err = Peer(path, home, a, b, one)
						if has && hasOther && a != b {
							must = "ok"
						} else {
							must = "fail"
						}
						for _, l := range [][2]string{{a, b}, {b, a}} {
							if l[0] == b && one {
								continue
							}
							if next.peers[l[0]] == nil {
								next.peers[l[0]] = map[string]bool{}
							}
							next.peers[l[0]][l[1]] = true
						}
					case 5: // unlink
						what = "unpeer " + a + " " + b
						_, err = Unpeer(path, home, a, b, false)
						for _, l := range [][2]string{{a, b}, {b, a}} {
							if delete(next.peers[l[0]], l[1]); len(next.peers[l[0]]) == 0 {
								delete(next.peers, l[0])
							}
						}
					case 6: // a machine goes, and comes back
						if addr.Host == "" {
							continue
						}
						what = "remove host " + addr.Host
						_, err = RemoveHost(path, home, addr.Host)
						must = "ok"
						for x := range next.mark {
							if strings.HasSuffix(x, "@"+addr.Host) {
								delete(next.mark, x)
							}
						}
						for from, to := range next.peers {
							for x := range to {
								if strings.HasSuffix(x, "@"+addr.Host) {
									delete(to, x)
								}
							}
							if strings.HasSuffix(from, "@"+addr.Host) || len(to) == 0 {
								delete(next.peers, from)
							}
						}
						if err == nil {
							if err := SetHost(path, home, Host{Name: addr.Host, URL: "ssh://" + addr.Host}); err != nil && byHand(err) {
								return // a file on one line takes no new machine: that's the end of this one
							} else if err != nil {
								t.Fatalf("%s back: %v", addr.Host, err)
							}
						}
					}
					did = append(did, what)
					fail := func(format string, args ...any) {
						t.Helper()
						t.Fatalf("after %q: %s\nbefore:\n%s\nnow:\n%s", did, fmt.Sprintf(format, args...), before, readFile(t, path))
					}
					switch {
					case err != nil && must == "ok" && !byHand(err):
						fail("refused: %v", err)
					case err == nil && must == "fail":
						fail("it wasn't refused")
					case err != nil:
						if readFile(t, path) != before {
							fail("refused (%v), and the file changed", err)
						}
						continue
					}
					want = next
					got, keys := read(t, path)
					if !same(got, want) {
						fail("it lists %v with links %v, and should %v with %v", got.mark, got.peers, want.mark, want.peers)
					}
					now := readFile(t, path)
					// (A first agent added to "projects: {} # …" takes that line's
					// comment with it: so it did before names could repeat.)
					if n := strings.Count(now, "# keep me"); n < comments && !strings.HasPrefix(what, "remove") && !strings.Contains(before, "projects: {} #") {
						fail("%d of %d comments are left", n, comments)
					} else {
						comments = n
					}
					// No entry but the one edited changes its key, except the
					// one a new agent of this machine takes the bare key from.
					for x, k := range keys {
						if was, ok := keysBefore[x]; ok && was != k && !(strings.HasPrefix(what, "add ") && was == addr.Name && k == x) {
							fail("%s's key went from %s to %s", x, was, k)
						}
					}
					// Another machine's is written the old way while the key is free.
					if strings.HasPrefix(what, "list ") && !has {
						taken := false
						for x, k := range keysBefore {
							taken = taken || k == addr.Name && x != a
						}
						if k := keys[a]; !taken && k != addr.Name || taken && k != a {
							fail("%s got the key %s (the bare key taken: %v)", a, k, taken)
						}
					}
				}
			})
		}
	}
}
