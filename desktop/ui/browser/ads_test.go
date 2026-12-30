package browser_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

func (r *rig) more(path ...string) {
	r.T.Helper()
	r.Click("More")
	if err := r.ChooseMenuItem(path...); err != nil {
		r.T.Fatal(err, r.Menu())
	}
	r.Settle()
}

func (r *rig) offers() []string { r.T.Helper(); r.Click("More"); return r.Menu() }

func TestBlockAds(t *testing.T) {
	r := browse(t)
	p := five(r)
	if has := r.offers(); !slices.Contains(has, "Block ads") || strings.Contains(strings.Join(has, "\n"), "Allow ads") || r.Core.AdBlocker() != "" {
		t.Errorf("before: %q, %q", has, r.Core.AdBlocker())
	}
	// It can't be had: nothing changes.
	r.Daemon.Fail("InstallVersion", errors.New("no network"))
	r.more("Block ads")
	r.Has("Getting the ad blocker failed", "no network")
	if r.Core.Ads().Block || r.Engine.Restarts != 0 {
		t.Error("it's on without an ad blocker")
	}
	r.Daemon.Fail("InstallVersion", nil)
	// Got, and the page on screen loads again; the others as they're chosen.
	r.more("Block ads")
	if !r.Core.Ads().Block || r.Core.AdBlocker() == "" || r.Engine.Restarts != 1 || !p[4].Closed {
		t.Errorf("on: %+v, %q, %d restarts", r.Core.Ads(), r.Core.AdBlocker(), r.Engine.Restarts)
	}
	r.loaded("https://e.com")
	r.listed("A", "B", "C", "D", "E")
	// A site where they stay: only that page loads again.
	r.more("Allow ads on e.com")
	e := r.Engine.Live()[0]
	if got := r.Core.Ads().Allowed; !slices.Equal(got, []string{"e.com"}) || !slices.Equal(r.Engine.Allowed, got) || e.Did[len(e.Did)-1] != "reload" || r.Engine.Restarts != 1 {
		t.Errorf("allowed %q, told %q; the page %q", got, r.Engine.Allowed, e.Did)
	}
	r.more("Allow ads on e.com")
	if got := r.Core.Ads().Allowed; len(got) != 0 || len(r.Engine.Allowed) != 0 {
		t.Errorf("still allowed: %q", got)
	}
	r.Engine.Deaf = errors.New("The ad blocker stopped.")
	r.more("Allow ads on e.com")
	r.Has("The ad blocker stopped.")
	// With text typed in, or a download, it asks.
	e.Set(func(s *app.PageState) { s.Edited = true })
	e.Options.OnDownload(app.Download{ID: 1, Name: "x.zip", Got: 1, All: 9, Cancel: func() {}})
	r.Settle()
	say := 1
	var asked string
	r.Sys.Answer = func(q native.Question) int { asked = q.Detail; return say }
	r.more("Block ads")
	if !strings.Contains(asked, "“E” has text you typed") || !strings.Contains(asked, "1 download under way ends") || r.Engine.Restarts != 1 || !r.Core.Ads().Block {
		t.Errorf("asked %q; %d restarts", asked, r.Engine.Restarts)
	}
	say = 0
	r.more("Block ads")
	if r.Core.AdBlocker() != "" || r.Engine.Restarts != 2 || !e.Closed && e.Options.OnGone == nil {
		t.Errorf("off: %q, %d restarts", r.Core.AdBlocker(), r.Engine.Restarts)
	}
	r.loaded("https://e.com", "https://e.com") // the stand-in keeps the old one, which the engine ended
	r.Click("Downloads")
	r.Has("the browser stopped")
}

// Removed in Machines: it's off, and turning it on gets it again.
func TestAdBlockerRemoved(t *testing.T) {
	r := browse(t)
	r.visit("https://www.a.com/x")
	r.Core.SetAds(core.Ads{Block: true, Allowed: []string{"a.com", "b.com"}})
	if has := r.offers(); slices.ContainsFunc(has, func(s string) bool { return strings.HasPrefix(s, "Allow") }) {
		t.Errorf("with none here: %q", has)
	}
	r.more("Block ads")
	if r.Core.AdBlocker() == "" {
		t.Error("it wasn't got again")
	}
	// One site's name goes with what's above it.
	r.visit("https://news.a.com")
	r.more("Allow ads on news.a.com")
	if got := r.Core.Ads().Allowed; !slices.Equal(got, []string{"b.com"}) {
		t.Errorf("allowed %q", got)
	}
}
