package browser_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
)

func (r *rig) own(agent string, on bool) string {
	r.App.SetOwnBrowser(agent, on)
	r.Settle()
	return r.App.BrowserProfile(agent)
}

func (r *rig) dropped(agent string) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Cards = slices.DeleteFunc(slices.Clone(m.Snap.Cards), func(x registry.Card) bool { return x.Address == agent })
	})
	r.Refresh()
	r.Settle()
}

// An agent's browser can have a profile of its own: its pages load again in
// it, the others' stay, and so does what the agent opens itself.
func TestOwnProfile(t *testing.T) {
	r := browse(t)
	a := r.visit("https://a.test/one")
	r.Go("api")
	r.show("api")
	b := r.visit("https://b.test")
	if a.Options.Profile != "" || b.Options.Profile != "" {
		t.Fatalf("%q and %q, not the shared one", a.Options.Profile, b.Options.Profile)
	}
	id := r.own("api", true)
	if len(id) != 32 || !b.Closed || a.Closed {
		t.Fatalf("profile %q; api's page closed %v, web's %v", id, b.Closed, a.Closed)
	}
	last := func() *uitest.Page { return r.Engine.Pages[len(r.Engine.Pages)-1] }
	if x := last(); x == b || x.State.URL != "https://b.test" || x.Options.Profile != id {
		t.Errorf("the page on screen is %q in %q", x.State.URL, x.Options.Profile)
	}
	if x := last().Open("https://b.test/new", false); x.Options.Profile != id {
		t.Errorf("a tab that it opened is in %q", x.Options.Profile)
	}
	r.Settle()
	n := len(r.Engine.Live())
	r.own("web", false) // it has the shared one: nothing changes
	r.own("api", true)
	if len(r.Engine.Live()) != n {
		t.Error("pages were closed for nothing")
	}
	other := r.own("web", true)
	if other == id || other == "" || !a.Closed {
		t.Errorf("web has %q, its page closed %v", other, a.Closed)
	}
	if want := []string{id, other}; !slices.Equal(r.Engine.Kept, slices.Sorted(slices.Values(want))) {
		t.Errorf("kept %q", r.Engine.Kept)
	}
	// Back to the shared one, its own is kept, and is there again.
	r.own("api", false)
	if x := last(); x.Options.Profile != "" || len(r.Engine.Kept) != 2 {
		t.Errorf("in %q, kept %q", x.Options.Profile, r.Engine.Kept)
	}
	if again := r.own("api", true); again != id || last().Options.Profile != id {
		t.Errorf("on again it has %q", again)
	}
}

// Its history is its own too: the others don't suggest from it.
func TestOwnHistory(t *testing.T) {
	dir := t.TempDir()
	r := browse(t, uitest.Options{StateDir: dir})
	file := func(id string) string {
		b, _ := os.ReadFile(filepath.Join(dir, "browser", "history"+id+".json"))
		return string(b)
	}
	r.typedTo("https://shared.test/one")
	id := r.own("web", true)
	r.typedTo("https://secret.test/two")
	r.Pass(time.Minute)
	if x := file(""); !strings.Contains(x, "shared.test") || strings.Contains(x, "secret.test") {
		t.Errorf("the shared one has %s", x)
	}
	if x := file("-" + id); strings.Contains(x, "shared.test/one") || !strings.Contains(x, "secret.test") {
		t.Errorf("its own has %s", x)
	}
	r.key(keys.PageAddress)
	r.letters("shared.te")
	r.suggests()
	r.own("web", false)
	r.key(keys.PageAddress)
	r.letters("secret.te")
	r.suggests()

	// It's there after a new start, and goes with the agent.
	r.own("web", true)
	r.App.Quitting(false)
	r = browse(t, uitest.Options{StateDir: dir})
	if got := r.App.BrowserProfile("web"); got != id || !slices.Equal(r.Engine.Kept, []string{id}) {
		t.Fatalf("after a new start it's %q, not %q; kept %q", got, id, r.Engine.Kept)
	}
	r.typedTo("https://secret.test/three") // not written yet
	r.dropped("web")
	r.Pass(time.Minute)
	if file("-"+id) != "" || file("") == "" || len(r.Engine.Kept) != 0 {
		t.Errorf("removed: its history %q; kept %q", file("-"+id), r.Engine.Kept)
	}
	if r.own("web", true) == id {
		t.Error("another of the name has the old one's")
	}
	// Nobody's, from a time when it couldn't be deleted.
	old := "-" + strings.Repeat("0", 32)
	_ = os.WriteFile(filepath.Join(dir, "browser", "history"+old+".json"), []byte(`{"pages":[]}`), 0o600)
	r = start(t, uitest.Options{StateDir: dir})
	r.Until("the file is gone", func() bool { r.Settle(); return file(old) == "" })
}

// One of an agent that isn't listed yet waits for it, and another machine's
// stays while that can't be heard.
func TestProfilesOfTheMissing(t *testing.T) {
	r := browse(t)
	r.own("shop", true)
	r.own("infra@devbox", true)
	r.dropped("docs")
	if !r.App.OwnBrowser("shop") {
		t.Error("one just added lost its profile before it was listed")
	}
	link := func(up bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Links = []control.LinkInfo{{Host: "devbox", Up: up, Since: r.now.Add(-time.Hour)}}
		})
	}
	link(false)
	r.dropped("infra@devbox")
	if !r.App.OwnBrowser("infra@devbox") {
		t.Error("dropped while its machine is out of reach")
	}
	link(true)
	r.dropped("infra@devbox")
	if r.App.OwnBrowser("infra@devbox") {
		t.Error("it stays though its machine says that it's gone")
	}
}

// Without a browser for this computer there's nothing to choose.
func TestNoProfileWithoutABrowser(t *testing.T) {
	r := start(t, uitest.Options{NoBrowser: app.ErrNoBrowser})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Click("Access")
	r.Has("Allowed hosts")
	r.Hasnt("A browser profile of its own")
}
