package selfcheck_test

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// TestITNewest downloads the newest version of every harness
// (AGENTYARD_IT_CHECK: "all", or names with commas; "name@built-in" for the
// built-in version) into AGENTYARD_IT_CHECK_HOME, an agentyard home of its
// own that keeps them, and tries each as the daemon does. AGENTYARD_IT_EXE is
// a built agentyard; rex must be on the PATH. No login is needed or read.
func TestITNewest(t *testing.T) {
	want, home, exe := os.Getenv("AGENTYARD_IT_CHECK"), os.Getenv("AGENTYARD_IT_CHECK_HOME"), os.Getenv("AGENTYARD_IT_EXE")
	if want == "" || home == "" || exe == "" {
		t.Skip("set AGENTYARD_IT_CHECK, AGENTYARD_IT_CHECK_HOME and AGENTYARD_IT_EXE")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	names := strings.Split(want, ",")
	for _, a := range harness.All() {
		in := a.Info()
		pin := slices.Contains(names, in.Name+"@built-in")
		if want != "all" && !pin && !slices.Contains(names, in.Name) {
			continue
		}
		t.Run(in.Name, func(t *testing.T) {
			ctx := context.Background()
			v := in.Version
			if !pin {
				r, err := in.Newest(ctx, versions.Fetch)
				if err != nil {
					t.Fatal(err)
				}
				harness.Know(in.Name, r)
				v = r.Version
			}
			rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) {
				if e.Status == progress.OK || e.Status == progress.Fail {
					t.Logf("%s %s: %s", e.Step, e.Status, e.Msg)
				}
			}), "it", progress.OpSetup, nil)
			bin, err := setup.InstallVersion(ctx, setup.Options{Home: home, User: home}, rep, in.Name, v)
			if err != nil {
				t.Fatal(err)
			}
			res, said, err := versions.Try(ctx, home, exe, in.Name, bin)
			t.Logf("%s %s (built in: %s): %+v %v\n%s", in.Label, v, in.Version, res, err, said)
			if err != nil || res.Failed != "" {
				t.Errorf("%s %s didn't pass: %s: %s %v", in.Label, v, res.Failed, res.Why, err)
			}
		})
	}
}
