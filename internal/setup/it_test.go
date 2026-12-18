package setup

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/smolmesh/smolmesh/internal/progress"
)

// TestITRexApp installs the real Rex.app from Superlogical's disk image
// into a temporary Applications folder (macOS; SMOLMESH_IT=1; 55 MB).
func TestITRexApp(t *testing.T) {
	if os.Getenv("SMOLMESH_IT") == "" || runtime.GOOS != "darwin" {
		t.Skip("SMOLMESH_IT=1 on macOS")
	}
	apps := t.TempDir()
	o := Options{Home: t.TempDir(), User: t.TempDir(), Apps: []string{apps},
		LookPath: func(string) (string, error) { return "", os.ErrNotExist }}
	var events []progress.Event
	rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { events = append(events, e); t.Log(e.Status, e.Step, e.Msg) }), "setup", progress.OpSetup, nil)
	o.fill()
	tool, err := ensureRex(context.Background(), o, rep, true)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Version != RexVersion || tool.Source != "installed by smolmesh" {
		t.Errorf("tool %+v", tool)
	}
	if err := checkSigned(context.Background(), o, filepath.Join(apps, "Rex.app"), RexTeam); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(Dir(o.Home), "mnt-*")); len(left) != 0 {
		t.Errorf("the disk image stayed mounted: %v", left)
	}
}
