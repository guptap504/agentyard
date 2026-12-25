package shell_test

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/shell"
)

func TestMain(m *testing.M) {
	mygo.Use(native.UpdaterPlugin())
	os.Exit(apptest.Run(m))
}

// Started several times at once, the app has one window: the later ones ask
// the first to come to the front while it opens.
func TestOneWindow(t *testing.T) {
	apptest.Reset()
	fake := coretest.Of(coretest.Sample())
	c := core.New(core.Options{Backend: fake, Sessions: fake, System: &nativetest.Fake{}, CLIPath: "agentyard", CLIBuild: "app", Version: "1.0.0", Quit: func() {}})
	defer c.Close()
	host := &shell.Host{Quiet: true}
	a := app.New(app.Options{Core: c, Wake: host.Wake, ToFront: host.ToFront, Quit: func() {}})
	a.Features = features.All(a)
	defer a.Close()
	sh := shell.New(a)
	defer sh.Close()
	host.ToFront() // before there's anything to show
	var all sync.WaitGroup
	for range 8 {
		all.Go(host.ToFront)
	}
	mygo.RunOnMain(func() { host.Ready(a, sh) })
	all.Wait()
	host.ToFront()
	time.Sleep(50 * time.Millisecond)
	if n := len(apptest.Windows()); n != 1 {
		t.Errorf("%d windows", n)
	}
	mygo.RunOnMain(func() { host.Window().Destroy() })
}

// A window that opens behind another app's, or that is told it's in front as
// the screen is locked, isn't in front: what needs the user is then the
// system's to show.
func TestOpenedBehind(t *testing.T) {
	apptest.Reset()
	mygo.RunOnMain(func() {}) // nothing of another test's is on its way
	defer shell.Unfocused()()
	fake := coretest.Of(coretest.Sample())
	c := core.New(core.Options{Backend: fake, Sessions: fake, System: &nativetest.Fake{}, CLIPath: "agentyard", CLIBuild: "app", Version: "1.0.0", Quit: func() {}})
	defer c.Close()
	host := &shell.Host{}
	a := app.New(app.Options{Core: c, Wake: host.Wake, ToFront: host.ToFront, Quit: func() {}})
	a.Features = features.All(a)
	defer a.Close()
	sh := shell.New(a)
	defer sh.Close()
	mygo.RunOnMain(func() { host.Ready(a, sh) })
	defer mygo.RunOnMain(func() { host.Window().Destroy() })
	behind := func(when string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); c.Front(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: the app takes itself for the one in front", when)
			}
		}
	}
	behind("opened")
	host.Window().Focus()
	behind("told so")
}
