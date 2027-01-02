package monkey

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/vcs"
)

// Step is one thing done to the app. It names what it's done to, so that it
// does the same, or nothing, once steps before it are left out.
type Step struct {
	Do   string
	What string  // an element's name, a text, a method…
	N    int     // which of those with the name; a seed; a key
	X, Y float32 // a place or a distance
}

func (s Step) String() string {
	out := s.Do
	if s.What != "" {
		out += fmt.Sprintf(" %q", clip(s.What))
	}
	if s.N != 0 {
		out += fmt.Sprintf(" #%d", s.N)
	}
	if s.X != 0 || s.Y != 0 {
		out += fmt.Sprintf(" %.0f,%.0f", s.X, s.Y)
	}
	return out
}

// Start is how a run's app begins.
type Start struct {
	Seed          uint64
	Mesh          string
	Mac, Dark     bool
	Width, Height float32
	NoWeb         bool
	// Bugs has parts of the app panic (bugs_test.go) while the app catches
	// that, as it does for its user, and Lost has it find that many copies of
	// unsaved text from the last time.
	Bugs bool
	Lost int
}

func (s Start) String() string {
	return fmt.Sprintf("seed %d: mesh %q, mac %v, dark %v, %.0f×%.0f, no web view %v, bugs %v, lost %d", s.Seed, s.Mesh, s.Mac, s.Dark, s.Width, s.Height, s.NoWeb, s.Bugs, s.Lost)
}

// The smallest window there is, the usual one and a large screen's.
var sizes = [][2]float32{{760, 460}, {1320, 840}, {2560, 1440}}

func least(mac bool) float32 {
	if mac {
		return 760
	}
	return 900
}

func startOf(seed uint64) Start {
	r := rand.New(rand.NewPCG(seed, 1))
	names := meshNames()
	s := Start{Seed: seed, Mesh: names[r.IntN(len(names))], Mac: r.IntN(2) == 0, Dark: r.IntN(2) == 0, NoWeb: r.IntN(8) == 0}
	z := sizes[r.IntN(len(sizes))]
	s.Width, s.Height = max(z[0], least(s.Mac)), z[1]
	s.Bugs, s.Lost = r.IntN(4) == 0, max(0, r.IntN(12)-8)
	return s
}

// world is an app and all that a monkey can do to it.
type world struct {
	Start
	*uitest.Rig
	t      *probe
	g      *gate
	answer atomic.Int64 // what the system's questions are answered with
	quits  int
	bug    *ui.Signal[string] // where the app breaks now
	log    string             // bugs.log
}

func open(s Start, dir string) *world {
	w := &world{Start: s, t: &probe{}, g: &gate{}, bug: ui.NewSignal(""), log: filepath.Join(dir, "bugs.log")}
	bar := uitest.WindowsBar
	if s.Mac {
		bar = uitest.MacBar
	}
	r := rand.New(rand.NewPCG(s.Seed, 2))
	leave(dir, s.Lost, r)
	w.Rig = uitest.New(w.t, uitest.Options{CatchBugs: s.Bugs, Features: w.buggy, Mesh: meshes[s.Mesh](), Width: s.Width, Height: s.Height, Keys: keyMap(s.Mac), TitleBar: bar, NoWebView: s.NoWeb, StateDir: dir, Empty: true, CLIPath: nextCommand(s.Mesh, dir),
		Before: func(r2 *uitest.Rig) {
			r2.Daemon.Gate = w.g.wait
			f := r2.Sys
			f.Folder = []string{"", "/Users/me/code/new", "/tmp/" + hostile[r.IntN(len(hostile))]}[r.IntN(3)]
			f.Save = []string{"", "/tmp/out.txt"}[r.IntN(2)]
			if r.IntN(4) == 0 {
				f.NotifyErr = native.ErrDenied
			}
			if r.IntN(6) == 0 {
				f.ShortcutErr = errors.New("another app has it")
			}
			f.Guide = func(context.Context, native.Permission, string, string) (bool, error) {
				return w.answer.Load() == 0, nil
			}
			f.Answer = func(q native.Question) int {
				if n := int(w.answer.Load()); n < len(q.Buttons) {
					return n
				}
				return q.Cancel
			}
		}})
	w.answer.Store(9) // cancel
	w.SetDark(s.Dark)
	if s.Mesh == "updated" {
		w.Sys.InstallUpdate()
	}
	return w
}

// nextCommand is the agentyard command an update put in place, for the mesh
// that has one, and nextBuild its build.
func nextCommand(mesh, dir string) string {
	if mesh != "updated" {
		return ""
	}
	p := filepath.Join(dir, "agentyard-next")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(p, []byte(nextText), 0o600)
	return p
}

const nextText = "the next version"

var nextBuild = func() string {
	h := sha256.Sum256([]byte(nextText))
	return hex.EncodeToString(h[:])[:12]
}()

func selectAll() (ui.Modifiers, ui.Key) {
	if runtime.GOOS == "darwin" {
		return ui.Super, ui.KeyA
	}
	return ui.Ctrl, ui.KeyA
}

func keyMap(mac bool) keys.Map { return keys.Map{Mac: mac} }

// pump lets what's under way go on for a moment, without waiting for it.
func (w *world) pump() {
	for range 3 {
		w.App.Drain()
		w.Frame()
		if w.App.Pending() <= w.g.held() {
			break
		}
		runtime.Gosched()
	}
	for _, x := range w.Webs { // a page that closes saves first
		if n := len(x.Sent); n > 0 && x.Sent[n-1].Name == "flush" && !x.Closed {
			x.Post("/flushed", "")
		}
	}
}

// settle has everything answered, and ends once nothing is under way.
func (w *world) settle() error {
	w.g.open()
	for end, quiet := time.Now().Add(12*time.Second), 0; quiet < 3; {
		w.pump()
		if w.App.Pending() == 0 {
			quiet++
			continue
		}
		if quiet = 0; time.Now().After(end) {
			return fmt.Errorf("still %d calls under way after 12 s\n%s", w.App.Pending(), stacks())
		}
		time.Sleep(200 * time.Microsecond)
	}
	w.Advance(500 * time.Millisecond)
	return nil
}

// helper says that a goroutine is one of MyGo's that draw on several cores:
// they're the program's, started the first time a frame needs that many and
// kept from then on (raster.hire), whichever app drew it.
func helper(stack string) bool { return strings.Contains(stack, "internal/raster.help") }

// all are the stacks of every goroutine.
func all() []string {
	b := make([]byte, 1<<20)
	for {
		if n := runtime.Stack(b, true); n < len(b) {
			return strings.Split(string(b[:n]), "\n\n")
		}
		b = make([]byte, 2*len(b))
	}
}

// goroutines is how many there are, but for MyGo's helpers.
func goroutines() int { return len(slices.DeleteFunc(all(), helper)) }

// leftover are the goroutines but the test's own and MyGo's helpers, whatever
// they're in: one left by an app may be in no code of ours.
func leftover() string {
	return strings.Join(slices.DeleteFunc(all(), func(g string) bool {
		return helper(g) || strings.Contains(g, "monkey.play") || strings.Contains(g, "testing.(*T).Run") || strings.Contains(g, "testing.tRunner")
	}), "\n\n")
}

// stacks are the app's goroutines.
func stacks() string {
	b := make([]byte, 1<<20)
	all := strings.Split(string(b[:runtime.Stack(b, true)]), "\n\n")
	return strings.Join(slices.DeleteFunc(all, func(g string) bool {
		return !strings.Contains(g, "agentyard/desktop/") || strings.Contains(g, "monkey.play") || strings.Contains(g, "raster.help")
	}), "\n\n")
}

// find is the nth element with a name that ok takes.
func (v view) find(name string, n int, ok func(ui.TestBox) bool) int {
	for i, b := range v.boxes {
		if v.name(i) == name && b.Shown.W > 0 && b.Shown.H > 0 && ok(b) {
			if n == 0 {
				return i
			}
			n--
		}
	}
	return -1
}

func canMenu(b ui.TestBox) bool   { return b.Menu }
func canScroll(b ui.TestBox) bool { return b.Scrolls }
func canField(b ui.TestBox) bool  { return b.Field }

var kinds = map[string]func(ui.TestBox) bool{"press": takes, "double": takes, "hover": takes, "middle": takes, "drag": takes, "cancel": takes, "type into": canField, "fill": canField, "menu": canMenu, "scroll": canScroll}

// pick is a step on an element on screen.
func (v view) pick(r *rand.Rand, do string) Step {
	ok := kinds[do]
	var at []int
	top := v.modal()
	for i, b := range v.boxes {
		if b.Shown.W > 0 && b.Shown.H > 0 && ok(b) && (b.Layer >= top || r.IntN(20) == 0) {
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return Step{Do: "frame"}
	}
	i := at[r.IntN(len(at))]
	s := Step{Do: do, What: v.name(i)}
	for j := range i {
		if v.name(j) == s.What && v.boxes[j].Shown.W > 0 && v.boxes[j].Shown.H > 0 && ok(v.boxes[j]) {
			s.N++
		}
	}
	return s
}

var plain = []ui.Key{ui.KeyTab, ui.KeyEnter, ui.KeySpace, ui.KeyEscape, ui.KeyUp, ui.KeyDown, ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown, ui.KeyBackspace, ui.KeyDelete, ui.KeyF10, ui.KeyContextMenu, ui.KeyBack}

// next is what the monkey does next.
func next(r *rand.Rand, w *world, v view) Step {
	if w.Bugs && r.IntN(8) == 0 {
		return Step{Do: "bug", What: places[r.IntN(len(places))]}
	}
	pickOne := func(s []string) string { return s[r.IntN(len(s))] }
	switch n := r.IntN(100); {
	case n < 34:
		s := v.pick(r, "press")
		if s.Do == "press" && r.IntN(2) == 0 {
			s.X = float32(r.IntN(24)) // the item of the menu it may open
		}
		return s
	case n < 36:
		return v.pick(r, "double")
	case n < 37:
		return v.pick(r, "middle")
	case n < 39:
		return v.pick(r, "cancel")
	case n < 41:
		return v.pick(r, "hover")
	case n < 43:
		s := v.pick(r, "drag")
		s.X, s.Y = float32(r.IntN(800)-400), float32(r.IntN(600)-300)
		return s
	case n < 47:
		s := v.pick(r, "menu")
		if s.Do == "menu" {
			s.X = float32(r.IntN(24)) // the item, or none
		}
		return s
	case n < 50:
		s := v.pick(r, "scroll")
		s.X, s.Y = float32(r.IntN(3)-1)*200, float32(r.IntN(9)-4)*300
		return s
	case n < 53:
		return Step{Do: "type", What: pickOne(hostile)}
	case n < 58:
		return Step{Do: "type", What: pickOne(words)}
	case n < 59:
		return Step{Do: "paste", What: pickOne(hostile)}
	case n < 66:
		var acts []string
		w.App.Keys.Each(func(a keys.Action, _ ui.Modifiers, _ ui.Key) { acts = append(acts, string(a)) })
		return Step{Do: "shortcut", What: pickOne(acts)}
	case n < 74:
		return Step{Do: "key", N: int(plain[r.IntN(len(plain))]), X: float32([]ui.Modifiers{0, 0, 0, 0, ui.Shift, ui.Alt, ui.Ctrl, ui.Super}[r.IntN(8)])}
	case n < 76:
		return Step{Do: "key", N: r.IntN(int(ui.KeyForward) + 1), X: float32(r.IntN(16))}
	case n < 78:
		z := sizes[r.IntN(len(sizes))]
		if r.IntN(3) == 0 {
			z = [2]float32{760 + float32(r.IntN(900)), 460 + float32(r.IntN(700))}
		}
		return Step{Do: "resize", X: max(z[0], least(w.Mac)), Y: z[1]}
	case n < 79:
		return Step{Do: "dark", N: r.IntN(2)}
	case n < 86:
		return Step{Do: "mesh", N: r.IntN(1 << 30)}
	case n < 88:
		return Step{Do: "event", N: r.IntN(1 << 30)}
	case n < 90:
		return Step{Do: "fail", What: pickOne(methods), N: r.IntN(len(errs))}
	case n < 91:
		return Step{Do: "works again"}
	case n < 93:
		return Step{Do: "hold", What: pickOne(methods)}
	case n < 96:
		return Step{Do: "answer", N: r.IntN(64)}
	case n < 97:
		return Step{Do: "question", N: r.IntN(4)}
	case n < 98:
		return Step{Do: "system", N: r.IntN(8)}
	case n < 99:
		return Step{Do: "terminal", N: r.IntN(9), What: pickOne(hostile)}
	}
	return Step{Do: []string{"advance", "window", "page", "go", "pane", "browser", "look"}[r.IntN(7)], N: r.IntN(64)}
}

// do does a step, and says whether there was something to do it to.
func (w *world) do(s Step) bool {
	v := view{}
	at := -1
	if ok := kinds[s.Do]; ok != nil {
		v = look(w.Tester)
		if at = v.find(s.What, s.N, ok); at < 0 {
			return false
		}
	}
	var mid ui.Point
	if at >= 0 {
		mid = v.boxes[at].Shown.Center()
	}
	if w.SystemMenu() != nil {
		w.CloseMenu() // the system's has the pointer and the keyboard until it's gone
	}
	choose := func(i int) {
		if items := w.MenuPaths(); i < len(items) {
			if err := w.ChooseMenuItem(items[i]...); err != nil {
				w.t.Error(err)
			}
		} else if w.SystemMenu() != nil {
			w.CloseMenu()
		}
	}
	switch s.Do {
	case "press":
		w.ClickAt(mid)
		if s.X > 0 { // the item of the menu that opens, from 1
			choose(int(s.X) - 1)
		}
	case "double":
		w.ClickAt(mid)
		w.PressButton(mid, 0, 2)
		w.ReleaseButton(mid, 0)
	case "middle":
		w.PressButton(mid, 2, 1)
		w.ReleaseButton(mid, 2)
	case "cancel": // pressed, and let go elsewhere
		w.PressButton(mid, 0, 1)
		w.MoveTo(ui.Point{X: 5, Y: 5})
		w.ReleaseButton(ui.Point{X: 5, Y: 5}, 0)
	case "hover":
		w.MoveTo(mid)
		w.Advance(time.Second)
	case "drag":
		to := ui.Point{X: mid.X + s.X, Y: mid.Y + s.Y}
		w.PressButton(mid, 0, 1)
		w.MoveTo(ui.Point{X: mid.X + 8, Y: mid.Y + 2})
		w.MoveTo(to)
		w.ReleaseButton(to, 0)
	case "scroll":
		w.Scroll(mid, s.X, s.Y)
	case "menu":
		w.RightClickAt(mid)
		choose(int(s.X))
	case "fill":
		w.ClickAt(mid)
		w.Key(selectAll())
		w.Type("web")
	case "type into":
		w.ClickAt(mid)
		w.Type(s.What)
	case "type":
		w.Type(s.What)
	case "paste":
		w.SetClipboard(s.What)
		mod := ui.Ctrl
		if runtime.GOOS == "darwin" {
			mod = ui.Super
		}
		w.Key(mod, ui.KeyV)
	case "shortcut":
		m, k := w.App.Keys.Of(keys.Action(s.What))
		w.Key(m, k)
	case "key":
		w.Key(ui.Modifiers(s.X), ui.Key(s.N))
	case "resize":
		w.Resize(s.X, s.Y)
	case "dark":
		w.SetDark(s.N == 1)
	case "mesh":
		r := rand.New(rand.NewPCG(uint64(s.N), 3))
		w.Daemon.Update(func(m *coretest.Mesh) { change(m, r) })
		if r.IntN(12) == 0 {
			w.Daemon.Gone(r.IntN(2) == 0)
		}
		w.Core.Wake()
	case "event":
		w.Daemon.Push(event(rand.New(rand.NewPCG(uint64(s.N), 4))))
	case "bug":
		w.bug.Set(s.What)
	case "fail":
		w.Daemon.Fail(s.What, errs[s.N%len(errs)])
	case "works again":
		for _, m := range methods {
			w.Daemon.Fail(m, nil)
		}
	case "hold":
		w.g.set(s.What, true)
	case "answer":
		var err error
		if s.N%4 == 0 {
			err = errs[s.N%len(errs)]
		}
		return w.g.answer(s.N, err)
	case "question":
		w.answer.Store(int64(s.N))
	case "system":
		switch s.N {
		case 0:
			w.Sys.Wake()
		case 1:
			w.Sys.FindUpdate("9.9.9", time.Now())
		case 2:
			w.Sys.FindUpdate("", time.Now())
		case 3:
			w.Sys.InstallUpdate()
		case 4:
			w.Sys.FolderChanged()
		case 5:
			w.SetFocused(false)
			w.Core.SetFront(false)
		case 6:
			w.SetFocused(true)
			w.Core.SetFront(true)
		case 7:
			w.App.MayQuit(func() { w.quits++ })
		}
	case "terminal":
		return w.terminal(s)
	case "advance":
		w.Advance(time.Duration(s.N) * time.Second)
	case "window": // closed and made again, as on macOS
		w.Tester.Close()
		width, height := w.Width, w.Height
		w.Tester = ui.NewTester(w.Shell.View, width, height)
		w.SetTitleBar(map[bool]ui.TitleBar{true: uitest.MacBar, false: uitest.WindowsBar}[w.Mac])
	case "page":
		if len(w.Webs) == 0 {
			return false
		}
		x := w.Webs[s.N%len(w.Webs)]
		if x.Closed || w.g.held() > 0 {
			return false
		}
		q := [][2]string{{"/load", ""}, {"/save", `{"elements":[],"files":{}}`}, {"/save", "not json"}, {"/link", `{"url":"https://example.com"}`}, {"/link", `{"url":"file:///etc/passwd"}`}, {"/nothing", ""}}[s.N%6]
		if q[0] == "/load" || q[0] == "/save" {
			w.g.open()
		}
		x.Post(q[0], q[1])
	case "pane":
		w.App.ShowPane([]string{"web", "api"}[s.N/3%2], []app.Pane{app.Editor, app.Canvas, app.Browser, app.Works}[s.N%4])
	case "browser":
		return w.browser(s.N)
	case "look": // at another branch of web's, or back at its folder
		at := app.Place{Agent: "web"}
		var all []vcs.Place
		w.Daemon.Update(func(m *coretest.Mesh) { all = m.Places["web"] })
		if i := s.N % (len(all) + 1); i < len(all) {
			at.Look, at.Name = all[i].Look, all[i].Name
		}
		w.App.LookAt(at)
	case "go":
		w.App.Go([]app.Target{{Agent: "web"}, {Agent: "gone"}, {Task: "t-15"}, {Task: "t-gone"}, {Agent: "web", Window: "sh-web"}, {Agent: "web", Window: "gone"}, {}}[s.N%7])
	}
	return true
}

// browser has a page of the agents' browsers do something, as pages do by
// themselves; the first ways open one.
func (w *world) browser(n int) bool {
	how, n := n%browserSteps, n/browserSteps
	url := fmt.Sprintf("https://%d.example.com/", n)
	if how == 0 {
		w.App.Browse([]string{"web", "api"}[n%2], url)
		return true
	}
	live := w.Engine.Live()
	if len(live) == 0 {
		return false
	}
	p := live[n%len(live)]
	switch how {
	case 1:
		p.Set(func(s *app.PageState) { s.Audible, s.Edited = !s.Audible, n%2 == 0 })
	case 2:
		p.Set(func(s *app.PageState) { s.Error, s.Title = "It can't be found.", strings.Repeat("long ", 80) })
	case 3:
		p.Crash("it ran out of memory")
	case 4, 5:
		p.Open(url, how == 4)
	case 6:
		p.Options.OnClose()
	case 7:
		p.Ask(app.PageQuestion{Kind: []string{"alert", "confirm", "prompt", "leave", "login"}[n%5], From: "example.com", Text: "Sure?"})
	case 8, 9:
		p.Options.OnDownload(app.Download{ID: n % 3, Name: "a.zip", Path: "/tmp/a.zip", Got: 5e6, All: 2e7, Done: how == 9})
	case 10:
		p.Options.OnHover([]string{url, ""}[n%2])
	case 11:
		p.Options.Files("Upload", true, n%2 == 0, func([]string) {})
	case 12:
		if items := p.Options.Menu(app.PageClick{Link: url, Selection: "some text", Editable: n%2 == 0}); len(items) > 0 {
			if x := items[n%len(items)]; x.Run != nil && !x.Disabled {
				x.Run()
			}
		}
	}
	return true
}

const browserSteps = 13

// terminal has the terminal on screen say something.
func (w *world) terminal(s Step) bool {
	t := w.Shell.Term()
	if t == nil {
		return false
	}
	o := t.Terminal.(*uitest.Term).Options
	switch s.N {
	case 0:
		o.OnState(app.TermStatus{State: app.TermRetrying, Why: s.What})
	case 1:
		o.OnState(app.TermStatus{State: app.TermEnded, Why: s.What})
	case 2:
		o.OnState(app.TermStatus{State: app.TermLive})
	case 3:
		o.OnLink(core.Link{Text: s.What, Or: []string{s.What + "x"}})
	case 4:
		o.OnLink(core.Link{Text: s.What, Dir: "/workspace"})
	case 5:
		o.OnLink(core.Link{Text: "src/App.tsx:999999999999"})
	case 6:
		o.OnCopy()
	case 7:
		o.OnZoom(len(s.What) - 5)
	case 8:
		o.OnFind(app.TermFind{Query: s.What, Active: 1, Count: 99999})
	}
	return true
}

// steady is what must hold after each step.
func (w *world) steady() error {
	if f := w.t.take(); len(f) > 0 {
		return errors.New(f[0])
	}
	for _, x := range slices.Concat(w.Untracked(), w.OwnedWrites(), w.StoreWrites()) {
		return errors.New("a signal is read or written where it isn't followed: " + x)
	}
	if w.Bugs {
		return w.ownBugs()
	}
	return nil
}

// calm is what must hold once all has settled.
func (w *world) calm() error {
	if err := w.settle(); err != nil {
		return err
	}
	v := look(w.Tester)
	if p := v.problems(); len(p) > 0 {
		w.picture()
		return fmt.Errorf("%s (of %d)", p[0], len(p))
	}
	if p := v.focus(); p != "" {
		return errors.New(p)
	}
	if w.Daemon.Called("Down") {
		return nil // agentyard stopped, or is about to: the app quits
	}
	// A form's button asks about a login over the form, which goes on after.
	if n := v.modals(); n > 2 || n > 1 && w.App.SignIn.Peek() == nil { // a toast's button waits
		var names []string
		for _, l := range v.layers {
			if l.Modal && l.Box >= 0 {
				names = append(names, fmt.Sprintf("%q", v.name(l.Box)))
			}
		}
		return fmt.Errorf("%d dialogs over each other: %s", n, strings.Join(names, ", "))
	}
	// Nothing keeps the user: Escape closes what's open, and then the
	// palette's keys work.
	w.answer.Store(0) // unsaved changes may go
	w.bug.Set("")
	for range 6 {
		if look(w.Tester).modal() == 0 {
			break
		}
		if q := w.App.SignIn.Peek(); q != nil && q.Run.Peek() != nil && !q.Run.Peek().Exited { // Escape is its terminal's
			w.Key(w.App.Keys.Of(keys.CloseWindow))
		} else {
			w.Key(0, ui.KeyEscape)
		}
		if err := w.settle(); err != nil {
			return err
		}
	}
	v = look(w.Tester)
	if m := v.modal(); m > 0 {
		at := v.layers[m-1].Box
		return fmt.Errorf("Escape doesn't close %s", v.where(max(at, 0)))
	}
	if w.App.Recording.Peek() { // the next keys would be the launcher's
		w.Key(0, ui.KeyEscape)
		if err := w.settle(); err != nil {
			return err
		}
	}
	m, k := w.App.Keys.Of(keys.Palette)
	w.Key(m, k)
	if !w.App.Palette.Peek() {
		return errors.New("the palette's keys do nothing")
	}
	w.Advance(300 * time.Millisecond)
	if p := look(w.Tester).focus(); p != "" {
		return errors.New("in the palette: " + p)
	}
	for range 2 { // the first may close the tooltip of the row the pointer rests on
		w.Key(0, ui.KeyEscape)
		w.Advance(300 * time.Millisecond)
	}
	if w.App.Palette.Peek() {
		return errors.New("Escape doesn't close the palette")
	}
	terms := 0
	for _, t := range w.Terms {
		if !t.Closed {
			terms++
		}
	}
	if terms > 8 {
		return fmt.Errorf("%d terminals are kept", terms)
	}
	// The keyboard stays where it's put: frames alone don't move it, as a
	// function that runs after each of them would (ui.AfterFrame in a
	// handler). A view that shows just now takes it, once, and so does what
	// waited for the palette to close (App.DialogsClosed): the app may be on
	// its way to an agent as this looks. So it's given twice, and must stay
	// the second time, in the same view.
	for _, name := range []string{"Hide the sidebar", "Show the sidebar"} {
		if w.Focus(name) != nil {
			continue
		}
		stays := func() bool {
			for range 3 {
				w.Frame()
			}
			return w.Focused(name)
		}
		if view := w.App.View.Peek(); !stays() {
			once := keyboard(w.Rig)
			if err := w.settle(); err != nil {
				return err
			}
			if w.Focus(name) != nil { // the sidebar's button is another now
				break
			}
			if !stays() {
				return fmt.Errorf("the keyboard, given to %q, is taken from it as frames go by: it's at %s (the view was %+v, is %+v; the first time it went to %s)", name, keyboard(w.Rig), view, w.App.View.Peek(), once)
			}
		}
		w.App.ToView()
		break
	}
	w.answer.Store(9)
	return w.steady()
}

// picture keeps what's on screen in $AGENTYARD_SHOTS, if that's set.
func (w *world) picture() {
	if dir := os.Getenv("AGENTYARD_SHOTS"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("monkey-%d.png", w.Seed))); err == nil {
			_ = png.Encode(f, w.Image())
			f.Close()
		}
	}
}

// end closes the app and says what it left.
func (w *world) end() error {
	w.g.open()
	w.t.end()
	for _, t := range w.Terms {
		if !t.Closed {
			return errors.New("a terminal is left open")
		}
	}
	return nil
}

// guard gives a panic as an error.
func guard(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(stopped); !ok {
				err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
			}
		}
	}()
	return fn()
}

// play starts an app, does the steps, and gives those done and what went
// wrong. more, unless nil, makes further ones.
func play(s Start, dir string, steps []Step, more func(w *world, i int) (Step, bool)) (done []Step, err error) {
	before := goroutines()
	var w *world
	// What never comes back can't be shrunk or gone on from.
	at := Step{Do: "open"}
	late := time.AfterFunc(time.Minute, func() { panic(fmt.Sprintf("%v: the app hangs, at %v", s, at)) })
	defer late.Stop()
	err = guard(func() error {
		w = open(s, dir)
		for i := 0; ; i++ {
			var x Step
			if i < len(steps) {
				x = steps[i]
			} else if more == nil {
				break
			} else if y, ok := more(w, i); ok {
				x = y
			} else {
				break
			}
			done, at = append(done, x), x
			late.Reset(time.Minute)
			if x.Do == "calm" {
				if err := w.calm(); err != nil {
					return err
				}
				continue
			}
			w.do(x)
			w.pump()
			if err := w.steady(); err != nil {
				return err
			}
		}
		return w.calm()
	})
	if w == nil || w.Rig == nil {
		return done, err
	}
	if err == nil {
		for _, f := range w.t.take() {
			err = errors.New(f)
		}
	}
	if e := guard(w.end); err == nil {
		err = e
	}
	if err == nil {
		for end := time.Now().Add(5 * time.Second); goroutines() > before; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				return done, fmt.Errorf("%d goroutines are left of an app that closed\n%s", goroutines()-before, leftover())
			}
		}
	}
	return done, err
}

var numbers = regexp.MustCompile(`[0-9]+`)

// same says that two failures are one: their first lines, but for numbers.
func same(a, b error) bool { return a != nil && b != nil && kindOf(a) == kindOf(b) }

func kindOf(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return numbers.ReplaceAllString(line, "#")
}

// shrink leaves out steps for as long as the app fails the same way.
func shrink(s Start, dir string, steps []Step, err error, limit time.Duration) []Step {
	fails := func(x []Step) bool {
		_, e := play(s, sub(dir), x, nil)
		return same(err, e)
	}
	end := time.Now().Add(limit)
	for n := len(steps) / 2; n > 0 && time.Now().Before(end); {
		smaller := false
		for at := 0; at < len(steps) && time.Now().Before(end); {
			less := slices.Delete(slices.Clone(steps), at, min(at+n, len(steps)))
			if fails(less) {
				steps, smaller = less, true
			} else {
				at += n
			}
		}
		if n == 1 && !smaller {
			break
		}
		if n > 1 {
			n /= 2
		}
	}
	return steps
}

var dirs atomic.Int64

func sub(dir string) string {
	d := filepath.Join(dir, strconv.FormatInt(dirs.Add(1), 10))
	_ = os.MkdirAll(d, 0o700)
	return d
}

var (
	seedFlag  = flag.Uint64("seed", 0, "the monkey's run to do again")
	baseFlag  = flag.Uint64("base", 0, "the first seed of a long run, instead of the time")
	stepsFlag = flag.Int("steps", 250, "steps in each of the monkey's runs")
)

// monkeyRun is one seed's.
func monkeyRun(t *testing.T, seed uint64, steps int, limit time.Duration, seen map[string]int) (done int) {
	s, dir := startOf(seed), t.TempDir()
	r := rand.New(rand.NewPCG(seed, 5))
	did, err := play(s, sub(dir), nil, func(w *world, i int) (Step, bool) {
		if i >= steps {
			return Step{}, false
		}
		if i%50 == 49 {
			return Step{Do: "calm"}, true
		}
		return next(r, w, look(w.Tester)), true
	})
	if err == nil {
		return len(did)
	}
	kind := kindOf(err)
	if seen[kind]++; seen[kind] > 1 {
		return len(did)
	}
	least := shrink(s, dir, did, err, limit)
	var b strings.Builder
	if len(least) > 40 {
		fmt.Fprintf(&b, " the last of %d", len(least))
		least = least[len(least)-40:]
	}
	for _, x := range least {
		fmt.Fprintf(&b, "\n    %s", x)
	}
	t.Errorf("%v\n  after %d steps, of which these are needed:%s\n%v", s, len(did), b.String(), err)
	return len(did)
}

func TestMonkey(t *testing.T) {
	was := app.SignInEvery
	app.SignInEvery = 5 * time.Millisecond // a run lasts a second
	defer func() { app.SignInEvery = was }()
	if s := *seedFlag; s != 0 {
		monkeyRun(t, s, *stepsFlag, time.Minute, map[string]int{})
		return
	}
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_MONKEY"))
	if long == 0 {
		seen := map[string]int{}
		for seed := range uint64(12) {
			monkeyRun(t, seed+1, 150, 5*time.Second, seen)
		}
		return
	}
	// A run of its own seeds, which each says before it starts: a panic on
	// another goroutine ends the process.
	base := *baseFlag
	if base == 0 {
		base = uint64(time.Now().UnixNano())
	}
	now := filepath.Join(os.TempDir(), fmt.Sprintf("agentyard-monkey-%d", os.Getpid()))
	t.Logf("the seed under way is in %s", now)
	seen, total, runs := map[string]int{}, 0, 0
	var heap, first uint64
	for end := time.Now().Add(long); time.Now().Before(end); runs++ {
		seed := base + uint64(runs)
		_ = os.WriteFile(now, []byte(strconv.FormatUint(seed, 10)+"\n"), 0o600)
		if total += monkeyRun(t, seed, *stepsFlag, 20*time.Second, seen); len(seen) >= 15 {
			break
		}
		if runs%200 == 199 {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if heap = m.HeapAlloc; first == 0 {
				first = heap
			}
			fmt.Printf("%s  %d runs, %d steps, %d MB of heap, failures: %v\n", time.Now().Format("15:04:05"), runs+1, total, heap>>20, seen)
		}
	}
	os.Remove(now)
	if heap > first*2+50<<20 {
		t.Errorf("the heap grew from %d to %d MB", first>>20, heap>>20)
	}
	t.Logf("%d runs, %d steps, failures: %v", runs, total, seen)
}
