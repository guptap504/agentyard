package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The browser's data is in agentyard's home, and what 0.10.0 kept in the app's
// folder is moved there once, to the usual home alone.
func TestBrowserDir(t *testing.T) {
	user, app, other := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	t.Setenv("AGENTYARD_HOME", "")
	t.Setenv("AGENTYARD_APP_DIR", "")
	old, dir := filepath.Join(app, "browser"), filepath.Join(user, ".agentyard", "browser")
	put := func(text string) {
		t.Helper()
		if err := os.MkdirAll(old, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(old, "history.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	has := func(d, text string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(d, "history.json")); string(b) != text {
			t.Errorf("%s has %q, not %q", d, b, text)
		}
	}
	is := func(want string) {
		t.Helper()
		if got := browserDir(app); got != want {
			t.Errorf("%s, not %s", got, want)
		}
	}
	is(dir) // a new install
	put("kept")

	// Other homes and second copies leave it alone.
	t.Setenv("AGENTYARD_HOME", other)
	is(filepath.Join(other, "browser"))
	t.Setenv("AGENTYARD_HOME", "")
	t.Setenv("AGENTYARD_APP_DIR", app)
	is(old)
	t.Setenv("AGENTYARD_APP_DIR", "")
	has(old, "kept")

	is(dir)
	has(dir, "kept")
	if _, err := os.Lstat(old); err == nil {
		t.Error("the old folder is still there")
	}

	// One that came back (an older version ran) doesn't replace it.
	put("older")
	is(dir)
	has(dir, "kept")

	// Where it can't be moved it's used where it is.
	file := filepath.Join(other, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := movedTo(file, old); got != old {
		t.Error(got)
	}
}
