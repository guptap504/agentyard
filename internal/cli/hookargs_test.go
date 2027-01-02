package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/ui"
)

func TestHookArgs(t *testing.T) {
	for _, c := range []struct {
		in      []string
		harness string
		event   string
	}{
		{[]string{"Stop"}, "", "Stop"},
		{[]string{"--harness", "agy", "PreInvocation"}, "agy", "PreInvocation"},
		{[]string{"--harness=agy", "Stop"}, "agy", "Stop"},
		{[]string{"--harness"}, "", ""},
		{nil, "", ""},
	} {
		if h, e := hookArgs(c.in); h != c.harness || e != c.event {
			t.Errorf("%q → %q %q", c.in, h, e)
		}
	}
}

// agyFixture adds an agy project, gem, picked by its repo spec.
func agyFixture(t *testing.T) *fixture {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "gem"), 0o755)
	os.WriteFile(filepath.Join(f.home, "code", "gem", ".agentyard.yaml"), []byte("agent: { harness: agy, model: gemini-3.6-flash-low }\n"), 0o644)
	mesh := filepath.Join(f.home, ".agentyard", "mesh.yaml")
	b, _ := os.ReadFile(mesh)
	os.WriteFile(mesh, []byte(strings.Replace(string(b), "projects:\n", "projects:\n  gem: { path: ~/code/gem }\n", 1)), 0o600)
	return f
}

func TestAgySpecAndList(t *testing.T) {
	f := agyFixture(t)
	if code := f.run("spec", "gem"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.err)
	}
	out := f.out.String()
	for _, want := range []string{
		"harness            agy", "harness_version    " + agyVersion(),
		"auth               login (default: no fresh host agy login",
		"agy --gemini_dir=/state/gemini --no-server --settings=/state/gemini/agentyard-settings.json --model gemini-3.6-flash-low --dangerously-skip-permissions -i '<envelope>'",
		"--allow-host daily-cloudcode-pa.googleapis.com",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("spec gem lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "claude") {
		t.Errorf("spec gem mentions claude:\n%s", out)
	}

	// The daemon projected a fresh host login: the default is reuse.
	os.MkdirAll(filepath.Join(f.home, ".agentyard", "secrets"), 0o700)
	meta, _ := json.Marshal(map[string]any{"expiresAt": time.Now().Add(40 * time.Minute).UnixMilli(), "auth_method": "consumer"})
	os.WriteFile(filepath.Join(f.home, ".agentyard", "secrets", "agy-access-token.meta.json"), meta, 0o600)
	os.WriteFile(filepath.Join(f.home, ".agentyard", "secrets", "agy-access-token"), []byte("ya29.fake"), 0o600)
	f.run("spec", "gem")
	if !strings.Contains(f.out.String(), "auth               reuse (default: the host's agy login is fresh") {
		t.Errorf("spec gem with a fresh login:\n%s", f.out)
	}

	if code := f.run("list", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.err)
	}
	var found bool
	for l := range strings.SplitSeq(strings.TrimSpace(f.out.String()), "\n") {
		var c struct{ Address, Harness string }
		json.Unmarshal([]byte(l), &c)
		if c.Address == "gem" {
			found = c.Harness == "agy"
		}
	}
	if !found {
		t.Errorf("list --json:\n%s", f.out)
	}
	f.run("list")
	if !strings.Contains(f.out.String(), "gem\tproject\t") || !strings.Contains(f.out.String(), "\tagy\t") {
		t.Errorf("list:\n%s", f.out)
	}
}

// agy is offered for every isolation it runs in: on a machine with no
// sandbox, or only a dev container or gVisor, as in a microVM.
func TestAgyOfferedEverywhere(t *testing.T) {
	for _, iso := range []string{"none", "devcontainer", "gvisor", "vm"} {
		var m ui.Machine
		harnessesOf(&m, []ui.Sandbox{{ID: iso, Available: true}}, harness.Offers("linux"))
		for _, c := range m.Harnesses {
			if c.ID == "agy" && (!c.Available || c.Why != "" || strings.Contains(c.Detail, "microVM")) {
				t.Errorf("%s: %+v", iso, c)
			}
		}
		if !slices.Contains(m.Runs["agy"], iso) {
			t.Errorf("%s: runs %v", iso, m.Runs["agy"])
		}
	}
}

func agyVersion() string {
	a, _ := harness.Get("agy")
	return a.Info().Version
}
