package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

// testHarnessesOverTheLink: a's user sets up b's coding agents from a, each
// machine has its own, and b, which was dialed, has no say on a.
func testHarnessesOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	name := harness.DefaultName()
	wasA, wasB := a.versions, b.versions
	t.Cleanup(func() {
		harness.Shelve(func(string) bool { return false })
		harness.Use(name, "")
		harness.Keep(name, false)
	})
	defer func() { a.versions, b.versions = wasA, wasB }()
	homeA, homeB := t.TempDir(), t.TempDir()
	none := func() map[string][]string { return nil }
	a.versions = versions.New(versions.Config{Home: homeA, Log: a.log, Agents: none})
	b.versions = versions.New(versions.Config{Home: homeB, Log: b.log, Agents: none})
	d, _ := harness.Get(name)
	v := d.Info().Version

	kept := func(d *Daemon) string {
		t.Helper()
		c, err := d.versions.Choice(name)
		if err != nil {
			t.Fatal(err)
		}
		if c.Version == nil {
			return "newest"
		}
		return c.Version.Version
	}
	want := func(onA, onB string) {
		t.Helper()
		if x, y := kept(a), kept(b); x != onA || y != onB {
			t.Errorf("a stays on %s, b on %s: want %s, %s", x, y, onA, onB)
		}
	}
	do := func(p control.HarnessesParams) control.HarnessesAnswer {
		t.Helper()
		r, err := a.Harnesses(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	do(control.HarnessesParams{Action: control.HarnessesVersion, Host: "b", Name: name, Version: v})
	want("newest", v)
	if err := a.UseVersion(ctx, control.VersionsParams{Harness: name, Version: v}); err != nil {
		t.Fatal(err)
	}
	if err := a.UseVersion(ctx, control.VersionsParams{Host: "b", Harness: name}); err != nil {
		t.Fatal(err)
	}
	want(v, "newest")
	do(control.HarnessesParams{Action: control.HarnessesEverywhere, Name: name})
	want(v, v)
	if err := a.UseVersion(ctx, control.VersionsParams{Harness: name}); err != nil {
		t.Fatal(err)
	}
	want("newest", v) // it was once
	do(control.HarnessesParams{Action: control.HarnessesEverywhere, Host: "b", Name: name})
	want(v, v)
	if got := do(control.HarnessesParams{Action: control.HarnessesList, Host: "b"}).Installed; len(got) == 0 {
		t.Error("b lists none")
	}

	// A repository of b's is b's alone, and b is who looks at it.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "theirs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "theirs", "theirs.lua"), []byte("harness { api = 6, version = 1, title = \"Theirs\" }"), 0o644); err != nil {
		t.Fatal(err)
	}
	do(control.HarnessesParams{Action: control.HarnessesFrom, Host: "b", Repo: dir})
	from := func(home string) []string { return pluginindex.Sources(home, pluginindex.Harness, plugins.Repo) }
	if x, y := from(homeA), from(homeB); !slices.Equal(x, []string{plugins.Repo}) || !slices.Equal(y, []string{dir, plugins.Repo}) {
		t.Errorf("a gets them from %q, b from %q", x, y)
	}
	do(control.HarnessesParams{Action: control.HarnessesEverywhere, Repo: dir}) // that b has it is no error
	if x := from(homeA); !slices.Equal(x, []string{dir, plugins.Repo}) {
		t.Errorf("a gets them from %q", x)
	}
	gone := filepath.Join(dir, "gone")
	if _, err := a.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesEverywhere, Repo: gone}); err == nil || !strings.Contains(err.Error(), "b: ") || !strings.Contains(err.Error(), "this computer: ") {
		t.Errorf("both should say what's wrong: %v", err)
	}

	if _, err := b.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesList, Host: "a"}); err == nil {
		t.Error("b sets up a")
	}
	if err := a.control(ctx, "b", control.MethodHarnesses, control.HarnessesParams{Action: control.HarnessesEverywhere, Name: name}, nil); err == nil {
		t.Error("b was asked to tell everybody")
	}
}
