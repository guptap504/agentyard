package score

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness/scripts"
)

// TestAdapterTests runs the tests of each adapter in Go as they are, with the
// script in its place: the package's own files are swapped for one that asks
// the script (shims/<name>.go.txt). It builds a test program for each, so it
// runs only when it's asked for, with SCORE_TESTS=on.
func TestAdapterTests(t *testing.T) {
	if os.Getenv("SCORE_TESTS") == "" {
		t.Skip("set SCORE_TESTS=on to run the adapters' own tests against the scripts")
	}
	for _, a := range scripts.All() { // one by one: each links much of agentyard
		if only := os.Getenv("SCORE_ONLY"); only != "" && only != a.Name() {
			continue
		}
		t.Run(a.Name(), func(t *testing.T) { adapterTests(t, a.Name()) })
	}
}

func adapterTests(t *testing.T, name string) {
	abs := func(p string) string {
		p, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	dir := abs(filepath.Join("..", name))
	shim := abs(filepath.Join("shims", name+".go.txt"))
	if _, err := os.Stat(shim); err != nil {
		t.Fatalf("no %s", shim)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	swap := map[string]string{filepath.Join(dir, "shim.go"): shim}
	for _, f := range files {
		if !strings.HasSuffix(f, "_test.go") {
			swap[f] = "" // there's none
		}
	}
	b, _ := json.Marshal(map[string]any{"Replace": swap})
	overlay := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(overlay, b, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-json", "-count=1", "-overlay", overlay, "../"+name)
	var bad bytes.Buffer
	cmd.Stderr = &bad
	out, runErr := cmd.Output()
	said := map[string]*strings.Builder{}
	var passed, skipped, failed []string
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		var e struct{ Action, Test, Output string }
		if json.Unmarshal(lines.Bytes(), &e) != nil {
			continue
		}
		if said[e.Test] == nil {
			said[e.Test] = &strings.Builder{}
		}
		said[e.Test].WriteString(e.Output)
		if e.Test == "" || strings.Contains(e.Test, "/") {
			continue
		}
		switch e.Action {
		case "pass":
			passed = append(passed, e.Test)
		case "skip":
			skipped = append(skipped, e.Test)
		case "fail":
			failed = append(failed, e.Test)
		}
	}
	slices.Sort(failed)
	for _, f := range failed {
		t.Errorf("%s: %s", f, said[f])
	}
	if runErr != nil && len(failed) == 0 {
		t.Errorf("%v\n%s%s", runErr, bad.String(), said[""])
	}
	t.Logf("SCORE %-9s %d of the Go adapter's tests pass, %d fail, %d skip themselves (%s)", name, len(passed), len(failed), len(skipped), strings.Join(skipped, ", "))
}
