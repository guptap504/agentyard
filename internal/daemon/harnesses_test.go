package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/versions"
)

// testHarnessesOverTheLink: what a's user chooses of a coding agent is so on b
// too, and b, which was dialed, has no such say on a.
func testHarnessesOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	name := harness.DefaultName()
	wasA, wasB := a.versions, b.versions
	t.Cleanup(func() {
		harness.Shelve(func(string) bool { return false })
		harness.Use(name, "")
		harness.Keep(name, false)
	})
	defer func() { a.versions, b.versions = wasA, wasB }()
	none := func() map[string][]string { return nil }
	a.versions = versions.New(versions.Config{Home: t.TempDir(), Log: a.log, Agents: none})
	b.versions = versions.New(versions.Config{Home: t.TempDir(), Log: b.log, Agents: none})
	d, _ := harness.Get(name)
	v := d.Info().Version

	if err := a.UseVersion(ctx, control.VersionsParams{Host: "b", Harness: name}); err == nil || !strings.Contains(err.Error(), "same version on all your machines") {
		t.Errorf("a version of its own on b: %v", err)
	}
	of := func(d *Daemon) versions.Choice {
		all := d.versions.Choices()
		return all[slices.IndexFunc(all, func(c versions.Choice) bool { return c.Name == name })]
	}
	if _, err := a.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesVersion, Name: name, Version: v}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "b stays on it too", 10*time.Second, func() bool { c := of(b); return c.Version != nil && c.Version.Version == v })
	if err := a.UseVersion(ctx, control.VersionsParams{Harness: name}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "b follows the newest again", 10*time.Second, func() bool { return of(b).Version == nil })

	if _, err := b.Harnesses(ctx, control.HarnessesParams{Action: control.HarnessesVersion, Name: name, Version: v}); err != nil {
		t.Fatal(err)
	}
	if err := b.control(ctx, "a", control.MethodFollowHarnesses, control.HarnessChoices{Choices: b.versions.Choices()}, nil); err == nil {
		t.Error("b told a")
	}
	if of(a).Version != nil {
		t.Error("what was chosen on b is so on a")
	}
}
