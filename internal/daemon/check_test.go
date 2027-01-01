package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/wire"
)

// x here has y on another machine change its project: that machine runs y's
// check, this one x's, even with the link gone for a while in between.
func TestCheckOverTheLink(t *testing.T) {
	t.Parallel()
	f := newFar(t)
	rexA := f.rexA
	for home, name := range map[string]string{"a": "x", "b": "y"} {
		file, cmd := filepath.Join(f.tmp, home, "mesh.yaml"), "make "+name
		if err := config.UpdateProject(file, f.tmp, name, config.ProjectUpdate{Check: &cmd}); err != nil {
			t.Fatal(err)
		}
	}
	f.a.d.ReloadConfig()
	f.b.d.ReloadConfig()
	if _, err := f.a.d.Up(f.ctx, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	f.b.agents.holdOn("y", true)
	raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": "Change it", "wait": false})
	res, err := f.a.d.Broker.Call(f.ctx, "x", wire.MethodSendTask, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := res.(wire.Task).TaskID
	waitUntil(t, "y to have it", 20*time.Second, func() bool { return f.b.agents.heldCount("y") == 1 })
	os.WriteFile(filepath.Join(f.tmp, "repo", "y", "work"), []byte("done"), 0o600)
	f.b.agents.release("y")

	runs := func(rx *fake.Rex, cmd string) (b driver.Block) {
		t.Helper()
		waitUntil(t, cmd+" to run", 30*time.Second, func() bool {
			i := slices.IndexFunc(rx.Launches(), func(l fake.Launch) bool { return strings.Contains(strings.Join(l.Argv, " "), cmd) })
			if i >= 0 {
				b = rx.Launches()[i].Block
			}
			return i >= 0
		})
		return b
	}
	mine := func() wire.Task { v, _ := f.a.d.TaskDetail(id); return v }
	y := runs(f.rex, "make y")
	waitUntil(t, "A to say it's being checked", 10*time.Second, func() bool { return mine().Check == wire.CheckRunning })
	f.cut()
	f.rex.ExitWith(y.ID, 0)
	time.Sleep(3 * time.Second)
	f.mend()
	x := runs(rexA, "make x")
	rexA.SetOutput(x.ID, []string{"no rule to make target"})
	rexA.ExitWith(x.ID, 2)
	waitUntil(t, "the result", 15*time.Second, func() bool { return mine().Check == wire.CheckFixing })
	if n := mine().CheckNote; n != "y@b: make y passed\nx: make x failed (exit 2)" {
		t.Errorf("note %q", n)
	}
	told := 0
	for _, v := range f.a.d.Broker.Tasks() {
		if v.From == wire.CheckSender && v.To == "x" {
			told++
		}
	}
	if told != 1 {
		t.Errorf("x was told %d times", told)
	}
}
