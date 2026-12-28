package browser_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/browser"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// rig is the app with a clock for the browser that stands still but for
// Pass.
type rig struct {
	*uitest.Rig
	now   time.Time
	waits []*wait
}

type wait struct {
	at time.Time
	fn func()
}

func start(t *testing.T, opts ...uitest.Options) *rig {
	t.Helper()
	r := &rig{now: time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)}
	var o uitest.Options
	if len(opts) > 0 {
		o = opts[0]
	}
	o.Features = func(a *app.App, all []app.Feature) []app.Feature {
		if notMac {
			a.Keys = keys.Map{}
		}
		i := slices.IndexFunc(all, func(f app.Feature) bool { return f.Name == "browser" })
		all[i] = browser.NewAt(a, func() time.Time { return r.now }, r.after)
		return all
	}
	r.Rig = uitest.New(t, o)
	return r
}

func (r *rig) after(d time.Duration, fn func()) func() {
	w := &wait{r.now.Add(d), fn}
	r.waits = append(r.waits, w)
	return func() { r.waits = slices.DeleteFunc(r.waits, func(x *wait) bool { return x == w }) }
}

// Pass lets time go by, with what waits for it on the way.
func (r *rig) Pass(d time.Duration) {
	r.T.Helper()
	for end := r.now.Add(d); ; {
		var next *wait
		for _, w := range r.waits {
			if !w.at.After(end) && (next == nil || w.at.Before(next.at)) {
				next = w
			}
		}
		if next == nil {
			r.now = end
			return
		}
		if next.at.After(r.now) {
			r.now = next.at
		}
		r.waits = slices.DeleteFunc(r.waits, func(w *wait) bool { return w == next })
		next.fn()
		r.Settle()
	}
}

// notMac has the keys be Windows' and Linux's.
var notMac bool

// browse is the app with web's browser on screen.
func browse(t *testing.T, o ...uitest.Options) *rig {
	t.Helper()
	r := start(t, o...)
	r.Go("web")
	r.show("web")
	return r
}

func (r *rig) show(agent string) { r.App.ShowPane(agent, app.Browser); r.Settle() }

// visit opens an address in a new tab, and is its page.
func (r *rig) visit(url string) *uitest.Page {
	r.T.Helper()
	r.now = r.now.Add(time.Second)
	n := len(r.Engine.Pages)
	r.App.Browse(r.App.View.Peek().Agent, url)
	r.Settle()
	if len(r.Engine.Pages) != n+1 {
		r.T.Fatalf("%s: %d new pages", url, len(r.Engine.Pages)-n)
	}
	return r.Engine.Pages[n]
}

func (r *rig) live() (out []string) {
	for _, p := range r.Engine.Live() {
		out = append(out, p.State.URL)
	}
	slices.Sort(out)
	return out
}

func (r *rig) loaded(want ...string) {
	r.T.Helper()
	slices.Sort(want)
	if got := r.live(); !slices.Equal(got, want) {
		r.T.Errorf("loaded: %s; want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}
