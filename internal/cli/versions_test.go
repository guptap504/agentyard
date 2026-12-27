package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/versions"
)

// status says which version each coding agent here is, and why it isn't the
// newest, with no daemon too.
func TestStatusVersions(t *testing.T) {
	var out bytes.Buffer
	writeVersions(&out, []versions.Status{
		{Label: "One", Version: "1.2.3-456", State: versions.Checking, Newest: "1.3.0"},
		{Label: "Two", Version: "2.0.0", State: versions.Refused, Failed: &versions.Failed{Version: "2.1.0", Check: "it starts", Why: "exit 1\n\x1b[31mboom"}},
		{Label: "Three", Version: "3.0.0", State: versions.Waiting, Note: "3.1.0 waits: this computer's battery is low"},
	})
	want := `versions: One 1.2.3 (checking 1.3.0)
          Two 2.0.0 (2.1.0 didn't pass: it starts; agents stay on 2.0.0)
            exit 1 [31mboom
          Three 3.0.0 (3.1.0 waits: this computer's battery is low)
`
	if out.String() != want {
		t.Errorf("%s\nwant\n%s", out.String(), want)
	}

	f := newFixture(t)
	name := harness.DefaultName()
	t.Cleanup(func() { harness.Use(name, ""); harness.Avoid(name, "") })
	rec := map[string]any{name: map[string]any{
		"in_use": map[string]any{"version": "99.0.1", "sums": map[string]string{"linux/amd64": strings.Repeat("a", 64)}},
		"failed": map[string]any{"version": "99.0.2", "check": "it starts", "why": "x"},
	}}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(f.env.dir(), versions.File), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.run("status"); code != 0 || !strings.Contains(f.out.String(), "99.0.1 (99.0.2 didn't pass: it starts; agents stay on 99.0.1)") {
		t.Errorf("status: %d\n%s%s", code, f.out, f.err)
	}
	if code := f.run("status", "--json"); code != 0 {
		t.Fatal(f.err)
	}
	var st struct{ Versions []versions.Status }
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || len(st.Versions) == 0 || st.Versions[0].Version != "99.0.1" || st.Versions[0].State != "failed" {
		t.Errorf("status --json: %+v %v", st.Versions, err)
	}
	// What agents are planned with is that version too.
	if code := f.run("spec", "backend"); code != 0 || !strings.Contains(f.out.String(), "harness_version    99.0.1") {
		t.Errorf("spec: %d\n%s", code, f.err)
	}
}
