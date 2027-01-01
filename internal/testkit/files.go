package testkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/sys"
)

// ReadJSON reads the JSON object in the file at path. (The plugins' tests, in
// agentyard-harnesses, use it.)
func ReadJSON(t testing.TB, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

// CopyProgram copies the file at from to to, which can then be run.
func CopyProgram(t testing.TB, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// FileSHA256 is the SHA-256 of the file at path, in hex.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Git runs git in dir as the committer "t" and returns what it printed,
// trimmed. A git that fails fails the test. It tidies nothing up: git does
// that in the background, in a folder that's being copied or deleted by then.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := sys.Command("git", append([]string{"-C", dir, "-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	var errb strings.Builder
	cmd.Stderr = &errb // apart: an older git's hints aren't what it answers
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, errb.String())
	}
	return strings.TrimSpace(string(out))
}

// Golden compares got with testdata/<name>.golden, beside the test; with
// update (the package's own -update flag) it writes the file instead.
func Golden(t testing.TB, update bool, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// HomePrefix is a home's VMPrefix (spec.VMPrefix) at the start of a VM's
// name: a test's home is never the default one, so its VMs have one.
var HomePrefix = regexp.MustCompile(`^ay[0-9a-f]{6}-`)

// AgentOfVM is the agent whose VM is vm, for the fake VMs: its name
// without its home's prefix or the -agent suffix.
func AgentOfVM(vm string) string {
	return strings.TrimSuffix(HomePrefix.ReplaceAllString(vm, ""), "-agent")
}
