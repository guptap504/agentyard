package setup

import (
	"context"
	"os"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/versions"
)

// TestITRex installs the real Rex from Superlogical's builds into a temporary
// home (AGENTYARD_IT=1; 20 MB): the built-in one, and what their page says is
// the newest.
func TestITRex(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") == "" {
		t.Skip("AGENTYARD_IT=1")
	}
	o := Options{Home: t.TempDir(), User: t.TempDir(), Apps: []string{},
		LookPath: func(string) (string, error) { return "", os.ErrNotExist }}
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { t.Log(e.Status, e.Step, e.Msg) }), "setup", progress.OpSetup, nil)
	ctx := context.Background()
	o.fill()
	tool, err := ensureRex(ctx, o, rep, true, RexVersion)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Version != RexVersion || tool.Source != "installed by agentyard" {
		t.Errorf("tool %+v", tool)
	}
	r, err := newestRex(ctx, versions.Fetch)
	if err != nil || harness.Older(r.Version, RexVersion) || r.Sums[o.platform()] == "" {
		t.Fatalf("the newest: %+v %v", r, err)
	}
	if r.Version == RexVersion && r.Commit != RexCommit {
		t.Errorf("Rex %s is commit %s, not %s", r.Version, r.Commit, RexCommit)
	}
	harness.Know(Rex, r)
	if _, err := InstallRex(ctx, o, rep, r.Version); err != nil {
		t.Error(err)
	}
}
