package config

import (
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPeerEditsTextInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	orig := string(mustRead(t, "testdata/mesh.yaml"))
	os.WriteFile(path, []byte(orig), 0o600)

	// infra has no peers entry; backend already has infra.
	changes, err := Peer(path, home, "infra", "backend", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PeerChange{{"infra", "backend", true}, {"backend", "infra", false}}; !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %+v", changes)
	}
	got := string(mustRead(t, path))
	want := strings.Replace(orig, "  trainer@devbox: [backend]\n", "  trainer@devbox: [backend]\n  infra: [backend]\n", 1)
	if got != want {
		t.Errorf("peer should add exactly one line; got:\n%s", got)
	}

	// An existing list grows in place, keeping its line comment and spacing.
	if _, err := Peer(path, home, "frontend", "infra", true); err != nil {
		t.Fatal(err)
	}
	got = string(mustRead(t, path))
	if !strings.Contains(got, "  frontend: [backend, infra]\n") || !strings.Contains(got, "  backend:  [frontend, infra]\n") {
		t.Errorf("after one-way peer:\n%s", got)
	}
	m, _ := LoadMesh(path, home)
	if !reflect.DeepEqual(m.Peers["frontend"], []string{"backend", "infra"}) || contains(m.Peers["infra"], "frontend") {
		t.Errorf("peers = %v", m.Peers)
	}

	// Unpeer both ways; infra's list empties and its line goes.
	changes, err = Unpeer(path, home, "infra", "backend", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []PeerChange{{"infra", "backend", true}, {"backend", "infra", true}}; !reflect.DeepEqual(changes, want) {
		t.Errorf("unpeer changes = %+v", changes)
	}
	got = string(mustRead(t, path))
	if strings.Contains(got, "infra: [") || !strings.Contains(got, "  backend:  [frontend]\n") || !strings.Contains(got, "# who may message whom") {
		t.Errorf("after unpeer:\n%s", got)
	}

	// Nothing to do: the file isn't rewritten.
	before := mustRead(t, path)
	fi, _ := os.Stat(path)
	if changes, err := Unpeer(path, home, "infra", "backend", false); err != nil || changes[0].Changed || changes[1].Changed {
		t.Errorf("no-op unpeer = %+v, %v", changes, err)
	}
	if fi2, _ := os.Stat(path); string(mustRead(t, path)) != string(before) || !fi2.ModTime().Equal(fi.ModTime()) {
		t.Error("a no-op rewrote the file")
	}
}

func TestPeerCreatesSectionAndRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("projects:\n  a: { path: /a }   # first\n  b: { path: /b }\norchestrator:\n  lead: { coordinates: [a] }\n"), 0o600)
	if _, err := Peer(path, home, "a", "b", false); err != nil {
		t.Fatal(err)
	}
	got := string(mustRead(t, path))
	if want := "projects:\n  a: { path: /a }   # first\n  b: { path: /b }\norchestrator:\n  lead: { coordinates: [a] }\npeers:\n  a: [b]\n  b: [a]\n"; got != want {
		t.Errorf("new peers section:\n%s\nwant\n%s", got, want)
	}
	for _, tc := range []struct{ a, b, want string }{
		{"a", "nope", `no agent "nope" (agents: a, b, lead; see agentyard list)`},
		{"aa", "b", "did you mean a?"},
		{"a", "lead", "lead is an orchestrator: it takes tasks only from you"}, // one way only
		{"a", "a", "can't be its own peer"},
	} {
		if _, err := Peer(path, home, tc.a, tc.b, tc.b == "lead"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Peer(%s, %s) = %v, want %q", tc.a, tc.b, err, tc.want)
		}
	}
	if string(mustRead(t, path)) != got {
		t.Error("a refused edit changed the file")
	}
	if _, err := Peer(filepath.Join(t.TempDir(), "none.yaml"), home, "a", "b", false); err == nil || !strings.Contains(err.Error(), "agentyard add <path> first") {
		t.Errorf("no mesh: %v", err)
	}

	// A block-style peers list falls back to the node edit.
	os.WriteFile(path, []byte("projects:\n  a: { path: /a }\n  b: { path: /b }\n  c: { path: /c }\npeers:\n  # a talks to b\n  a:\n    - b\n"), 0o600)
	if _, err := Peer(path, home, "a", "c", true); err != nil {
		t.Fatal(err)
	}
	m, _ := LoadMesh(path, home)
	if !reflect.DeepEqual(m.Peers["a"], []string{"b", "c"}) || !strings.Contains(string(mustRead(t, path)), "# a talks to b") {
		t.Errorf("block list: %v\n%s", m.Peers, mustRead(t, path))
	}
}

func TestAddProjectEntryWithLists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	orig := string(mustRead(t, "testdata/mesh.yaml"))
	os.WriteFile(path, []byte(orig), 0o600)
	e := Entry{
		Init:          []string{"curl -fsSL https://go.dev/dl/go1.27.5.linux-arm64.tar.gz | tar -C /usr/local -xz", "echo 'a: b'"},
		InitComment:   "# toolchain detected by agentyard add",
		Egress:        []string{"proxy.golang.org", "sum.golang.org"},
		EgressComment: "# runtime: Go modules",
	}
	if err := AddProjectEntry(path, home, "api", testpath.Abs("/home/me/code/api"), e); err != nil {
		t.Fatal(err)
	}
	trainer := "  trainer:  { path: ~/code/ml, host: devbox, inbound: auto }\n"
	block := "  api:\n    path: ~/code/api\n    # toolchain detected by agentyard add\n    init:\n" +
		"      - curl -fsSL https://go.dev/dl/go1.27.5.linux-arm64.tar.gz | tar -C /usr/local -xz\n      - 'echo ''a: b'''\n" +
		"    egress: [proxy.golang.org, sum.golang.org] # runtime: Go modules\n"
	if got, want := string(mustRead(t, path)), strings.Replace(orig, trainer, trainer+block, 1); got != want {
		t.Errorf("block entry:\n%s", got)
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if p := m.Project("api"); !reflect.DeepEqual(p.Overrides.Init.V, e.Init) || !reflect.DeepEqual(p.Overrides.Egress.V, e.Egress) {
		t.Errorf("api = %+v", p.Overrides)
	}

	// A new file gets the block entry too.
	fresh := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := AddProjectEntry(fresh, home, "api", testpath.Abs("/home/me/code/api"), Entry{Egress: []string{"pypi.org"}}); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, fresh)); got != "version: 1\nprojects:\n  api:\n    path: ~/code/api\n    egress: [pypi.org]\n" {
		t.Errorf("fresh = %q", got)
	}
}

func TestSetEntryLists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, mustRead(t, "testdata/mesh.yaml"), 0o600)
	e := Entry{Init: []string{"apt-get install -yqq make"}, InitComment: "# detected", Egress: []string{"crates.io"}, EgressComment: "# runtime"}
	if err := SetEntryLists(path, home, "backend", e, true, true); err != nil {
		t.Fatal(err)
	}
	got := string(mustRead(t, path))
	if !strings.Contains(got, "  backend:\n    path: ~/code/backend\n    lifecycle: resident\n    # detected\n    init:\n      - apt-get install -yqq make\n    egress: [crates.io] # runtime\n") ||
		!strings.Contains(got, "# who may message whom") {
		t.Errorf("after SetEntryLists:\n%s", got)
	}
	if err := SetEntryLists(path, home, "backend", Entry{}, true, false); err != nil {
		t.Fatal(err)
	}
	m, _ := LoadMesh(path, home)
	if p := m.Project("backend"); p.Overrides.Init.Set || !reflect.DeepEqual(p.Overrides.Egress.V, []string{"crates.io"}) {
		t.Errorf("after removing init: %+v", p.Overrides)
	}
	if err := SetEntryLists(path, home, "nope", e, true, true); err == nil || !strings.Contains(err.Error(), `no agent "nope"`) {
		t.Errorf("unknown project: %v", err)
	}
}
