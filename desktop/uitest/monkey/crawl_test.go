package monkey

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// The crawler reaches everything there is to press, open or fill, screen by
// screen: it does each thing once where it first shows, from an app newly
// started, and goes on from what that shows. It fails on what the monkey does
// (layout, focus, panics…), on what does nothing at all, on a failing call
// that's kept quiet, and on what the keyboard alone doesn't get to (tabs);
// and says what it never reached.

var (
	crawlMesh = flag.String("mesh", "", "the meshes to crawl, by comma; all by default")
	crawlLog  = flag.Bool("reached", false, "list all the crawler reached")
)

// crawl is one, of a mesh.
type crawl struct {
	t       *testing.T
	start   Start
	dir     string
	seen    map[string]bool // what was reached (key), done or waiting to be
	queue   []todo
	asked   map[string]int // the daemon's methods called
	screens map[string]bool
	said    map[string]bool
	idle    []string // what does nothing
	quiet   []string // calls that fail without a word
	noTab   []string
	covered map[string]bool // under a toast
	asks    bool            // whether what was done last had the system ask
}

type todo struct {
	key  string
	path []Step
}

func (c *crawl) fail(kind string, path []Step, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if k := kindOf(errors.New(kind + msg)); c.said[k] {
		return
	} else {
		c.said[k] = true
	}
	c.t.Errorf("%s, mac %v, dark %v: %v\n  %s", c.start.Mesh, c.start.Mac, c.start.Dark, path, msg)
}

var agents = regexp.MustCompile(`\b(lead|web|api|docs|billing|mobile|infra|etl|s[0-9]+|agent-[0-9]+|a-very-long-name[-a-z0-9]*)(@devbox)?\b`)

// general leaves out what tells one agent or number from another.
func general(s string) string {
	return numbers.ReplaceAllString(agents.ReplaceAllString(s, "AGENT"), "#")
}

// screen says where in the app it is.
func screen(w *world, v view) string {
	if m := v.modal(); m > 0 && v.layers[m-1].Box >= 0 {
		for i := v.layers[m-1].Box; i < len(v.boxes); i++ {
			if n := v.boxes[i].Name; n != "" {
				return "in " + general(clip(n))
			}
		}
	}
	x := w.App.View.Peek()
	out := string(x.Kind)
	if x.Kind == app.Agent {
		if a := w.App.PeekAgent(x.Agent); a != nil {
			out += " " + string(a.State)
		}
		if out += " " + string(w.App.Tabs(x.Agent).Pane); x.Agent == "web" {
			out += " of web" // which has files and changes
		}
	}
	return out
}

// key names an element so that one on many screens, or of many agents, is
// one.
func (v view) key(i int, on string) string {
	var in []string
	for p := v.boxes[i].Parent; p >= 0; p = v.boxes[p].Parent {
		n := general(clip(v.boxes[p].Name))
		if n != "" && !slices.Contains(in, n) {
			in = append(in, n)
		}
		if n == "Agents" || n == "Views" {
			on = "everywhere"
		}
	}
	if len(in) > 3 {
		in = in[:3]
	}
	return fmt.Sprintf("%s: %v %q in %v", on, v.boxes[i].Role, general(v.name(i)), in)
}

// shows is all a person sees or hears of the app now, and what it did
// outside the window.
func (w *world) shows() string {
	var b strings.Builder
	boxes, layers := w.Boxes()
	for _, x := range boxes {
		if x.Shown.W > 0 && x.Shown.H > 0 {
			fmt.Fprint(&b, x.Layer, x.Name, x.Text, x.Value, x.Disabled, x.Shown, x.ScrollX, x.ScrollY, "\n")
		}
	}
	for _, x := range w.AccessAll() {
		fmt.Fprint(&b, x.Checked, x.Mixed, x.Expanded, x.Selected, x.Value)
	}
	fmt.Fprint(&b, len(layers), w.App.View.Peek(), w.SystemMenu() != nil)
	s := w.Sys
	check, down := s.AutoUpdate()
	fmt.Fprint(&b, s.Opened(), s.Revealed(), s.Clipboard(), s.Beeps(), s.Relaunched(), s.UpdateChecks(), s.Settings, len(s.Asked()), s.Shortcuts(), check, down)
	fmt.Fprint(&b, w.Daemon.Calls(), w.Fronts, w.Quits, w.Dark, w.OpenedURLs(), w.Clipboard())
	w.g.mu.Lock()
	for _, m := range slices.Sorted(maps.Keys(w.g.asked)) {
		if !polled[m] {
			fmt.Fprint(&b, m, w.g.asked[m])
		}
	}
	w.g.mu.Unlock()
	for _, t := range w.Terms {
		fmt.Fprint(&b, t.Shown, t.Size, t.Finds, t.Retries, t.Closed)
	}
	for _, x := range w.Webs {
		fmt.Fprint(&b, x.Sent, x.Closed)
	}
	for _, x := range w.Engine.Pages {
		fmt.Fprint(&b, x.Did, x.Closed)
	}
	return b.String()
}

// polled are the calls the app makes by itself. The list of results is read as
// it starts, for the count of new ones; its view says why it couldn't be. So
// is that of scheduled tasks, for Home.
// One that couldn't be noted as seen keeps its dot.
var polled = map[string]bool{"ConnectorText": true, "Results": true, "Schedules": true, "SeeResult": true, "Snapshot": true, "Events": true, "Log": true, "Windows": true, "TabState": true, "FileStat": true, "GitStatus": true, "EnsureDaemon": true, "FileList": true}

// at starts the app and takes it along a path. The caller ends it.
func (c *crawl) at(path []Step) (*world, error) {
	w := open(c.start, sub(c.dir))
	w.Sys.Folder = "/Users/me/code/new"
	w.answer.Store(0)
	if err := w.settle(); err != nil {
		return w, err
	}
	// What the app reads once it knows of its daemon isn't the next step's.
	for end := time.Now().Add(12 * time.Second); !w.App.Loaded.Peek(); time.Sleep(200 * time.Microsecond) {
		if w.pump(); time.Now().After(end) {
			return w, errors.New("no first snapshot after 12 s")
		}
	}
	if err := w.settle(); err != nil {
		return w, err
	}
	for _, s := range path {
		w.do(s)
		w.pump()
		if err := w.settle(); err != nil {
			return w, err
		}
		if err := w.steady(); err != nil {
			return w, err
		}
	}
	return w, nil
}

// find queues what's on screen that wasn't there before.
func (c *crawl) find(w *world, path []Step) {
	v := look(w.Tester)
	on := screen(w, v)
	c.screens[on] = true
	count := map[string]int{}
	add := func(key string, s Step) {
		if !c.seen[key] {
			c.seen[key] = true
			c.queue = append(c.queue, todo{key, append(slices.Clone(path), s)})
		}
	}
	top := v.modal()
	if w.SystemMenu() != nil { // the last step opened it
		if last := path[len(path)-1]; last.Do == "press" && last.X == 0 {
			for j, item := range w.MenuPaths() {
				last.X = float32(j + 1)
				key := "press " + on + ": " + general(last.What+" → "+strings.Join(item, " → "))
				if !c.seen[key] {
					c.seen[key] = true
					c.queue = append(c.queue, todo{key, append(slices.Clone(path[:len(path)-1]), last)})
				}
			}
		}
		w.CloseMenu()
	}
	for i, b := range v.boxes {
		if b.Shown.W <= 0 || b.Shown.H <= 0 || b.Layer < top {
			continue
		}
		n := v.name(i)
		key := v.key(i, on)
		nth := func(kind string) int {
			count[kind+n]++
			return count[kind+n] - 1
		}
		if takes(b) {
			if id := w.PressAt(b.Shown.Center()); id != b.ID && b.Clicks && !b.Disabled && b.Layer == 0 && n != "" {
				for j, over := range v.boxes {
					if over.ID == id && over.Layer > 0 && v.name(j) != "" {
						c.covered[key+" under "+general(v.name(j))] = true
					}
				}
			}
			at := nth("press")
			if !b.Disabled && n != "" {
				add("press "+key, Step{Do: "press", What: n, N: at})
			}
			if b.Pointer {
				add("drag "+key, Step{Do: "drag", What: n, N: at, X: 60, Y: 40})
			}
		}
		if b.Field {
			at := nth("field")
			if !b.Disabled {
				add("fill "+key, Step{Do: "fill", What: n, N: at})
			}
		}
		if b.Menu {
			at := nth("menu")
			p := b.Shown.Center()
			w.RightClickAt(p)
			for j, item := range w.MenuPaths() {
				add("menu "+key+" → "+general(strings.Join(item, " → ")), Step{Do: "menu", What: n, N: at, X: float32(j)})
			}
			if w.SystemMenu() != nil {
				w.CloseMenu()
			}
		}
	}
	if w.App.Tabs(w.App.View.Peek().Agent).Pane == app.Canvas {
		for i := range 6 {
			add(fmt.Sprintf("page %s: %d", on, i), Step{Do: "page", N: i})
		}
	}
	if w.App.Tabs(w.App.View.Peek().Agent).Pane == app.Browser {
		for i := range browserSteps {
			add(fmt.Sprintf("browser %s: %d", on, i), Step{Do: "browser", N: i})
		}
	}
	// Each shortcut, on each screen.
	if top == 0 {
		w.App.Keys.Each(func(a keys.Action, _ ui.Modifiers, _ ui.Key) {
			add("shortcut "+on+": "+string(a), Step{Do: "shortcut", What: string(a)})
		})
	}
}

// tabs says what the keyboard alone doesn't get to, of all that's on screen
// to press, by this rule:
//
//   - Tab from where the keyboard is gets to it. The tabs of a list and the
//     choices of a group are one stop, with the arrows between them.
//   - A terminal keeps Tab for its program, and an editor for its text. With
//     the keyboard there and no dialog open, the key that leaves them
//     (keys.Controls) and then Tab, or Shift+Tab, gets to all of the window's
//     own: its sidebar, header and views, and what's in the pane.
//   - The messages in the corner have their key (keys.Notices): it, and Tab
//     from there, gets to their buttons. Nothing of the window's own may need
//     that way round.
func (c *crawl) tabs(w *world) []string {
	v := look(w.Tester)
	top := v.modal()
	want, layer := map[uint32]string{}, map[uint32]int{}
	for i, b := range v.boxes {
		if b.Focusable && !b.Disabled && b.Clicks && b.Layer >= top && b.Shown.W > 0 && b.Shown.H > 0 && v.name(i) != "" {
			want[b.ID], layer[b.ID] = fmt.Sprintf("%v %s", b.Role, v.key(i, screen(w, v))), b.Layer
		}
	}
	group := func(boxes []ui.TestBox, i int) int {
		for p := i; p >= 0; p = boxes[p].Parent {
			if r := boxes[p].Role; r == ui.RoleTabList || r == ui.RoleRadioGroup {
				return p
			}
		}
		return -1
	}
	at := func() (boxes []ui.TestBox, i int) {
		boxes, _ = w.Boxes()
		return boxes, slices.IndexFunc(boxes, func(b ui.TestBox) bool { return b.Focused })
	}
	walk := func(mods ui.Modifiers) {
		for range len(v.boxes) {
			boxes, at := at()
			if at >= 0 {
				delete(want, boxes[at].ID)
				if g := group(boxes, at); g >= 0 {
					for i, b := range boxes {
						if group(boxes, i) == g {
							delete(want, b.ID)
						}
					}
				}
			}
			if len(want) == 0 || at >= 0 && boxes[at].Name == "Terminal" {
				return
			}
			w.Key(mods, ui.KeyTab)
			w.Frame()
		}
	}
	walk(0)
	if top > 0 || len(want) == 0 {
		return slices.Sorted(maps.Values(want))
	}
	for _, mods := range []ui.Modifiers{0, ui.Shift} {
		for range 2 { // from the sidebar or the header it goes back first
			w.Key(w.App.Keys.Of(keys.Controls))
			w.Frame()
			if boxes, at := at(); at >= 0 && strings.HasSuffix(boxes[at].Name, " the sidebar") {
				break
			}
		}
		walk(mods)
	}
	var own []string // the window's, which only the way round gets to, if any
	for id, k := range want {
		if layer[id] == 0 {
			own = append(own, k)
			delete(want, id)
		}
	}
	for i := range 8 {
		if len(want) == 0 {
			break
		}
		for range i/2 + 1 { // the newest message, then the one before it…
			w.Key(w.App.Keys.Of(keys.Notices))
			w.Frame()
		}
		walk([]ui.Modifiers{0, ui.Shift}[i%2])
	}
	return slices.Sorted(slices.Values(append(own, slices.Collect(maps.Values(want))...)))
}

func (c *crawl) one(x todo) {
	last := x.path[len(x.path)-1]
	c.asks = false
	err := guard(func() error {
		w, err := c.at(x.path[:len(x.path)-1])
		defer func() {
			if e := guard(w.end); e != nil && err == nil {
				c.fail("end", x.path, "%v", e)
			}
		}()
		if err != nil {
			return err
		}
		before, on, questions := w.shows(), screen(w, look(w.Tester)), len(w.Sys.Asked())
		if !w.do(last) {
			c.seen["lost "+x.key] = true
			return nil
		}
		w.pump()
		if err := w.settle(); err != nil {
			return err
		}
		if err := w.steady(); err != nil {
			return err
		}
		c.asks = len(w.Sys.Asked()) > questions
		// A drag needn't do a thing, a press in a text puts the caret there.
		if caret := last.Do == "press" && strings.Contains(x.key, ": 0 ") || strings.HasSuffix(x.key, "→ Select All"); !caret && last.Do != "drag" && w.shows() == before {
			c.idle = append(c.idle, x.key)
		}
		w.g.mu.Lock()
		for m, n := range w.g.asked {
			c.asked[m] += n
		}
		w.g.mu.Unlock()
		v := look(w.Tester)
		for _, p := range v.problems() {
			c.fail("", x.path, "%s", p)
		}
		if p := v.focus(); p != "" {
			c.fail("", x.path, "%s", p)
		}
		now := screen(w, v)
		fresh := !c.screens[now]
		c.find(w, x.path)
		// The same at the smallest and a large window.
		width, height := w.Width, w.Height
		for _, z := range sizes {
			w.Resize(max(z[0], least(w.Mac)), z[1])
			w.Advance(300 * time.Millisecond)
			for _, p := range look(w.Tester).problems() {
				c.fail("", x.path, "at %.0f×%.0f: %s", max(z[0], least(w.Mac)), z[1], p)
			}
		}
		w.Resize(width, height)
		if fresh || now != on && strings.HasPrefix(now, "in ") {
			for _, k := range c.tabs(w) {
				if !c.seen["tab "+k] {
					c.seen["tab "+k] = true
					c.noTab = append(c.noTab, k)
				}
			}
		}
		if w.Daemon.Called("Down") {
			return nil
		}
		return w.calm()
	})
	if err != nil {
		c.fail("", x.path, "%v", err)
		return
	}
	c.failing(x)
	if c.asks {
		c.refusing(x)
	}
}

// refusing does it again and says no to the system's question it asks: then
// nothing is done.
func (c *crawl) refusing(x todo) {
	err := guard(func() error {
		w, err := c.at(x.path[:len(x.path)-1])
		defer func() { _ = guard(w.end) }()
		if err != nil {
			return err
		}
		w.answer.Store(9) // cancel
		calls, quits, relaunched, opened := len(w.Daemon.Calls()), w.Quits, w.Sys.Relaunched(), len(w.Sys.Opened())
		if !w.do(x.path[len(x.path)-1]) {
			return nil
		}
		w.pump()
		if err := w.settle(); err != nil {
			return err
		}
		if err := w.steady(); err != nil {
			return err
		}
		if got := w.Daemon.Calls()[calls:]; len(got) > 0 || w.Quits != quits || w.Sys.Relaunched() != relaunched || len(w.Sys.Opened()) != opened {
			c.fail("", x.path, "told no, it did it: %q", got)
		}
		return w.calm()
	})
	if err != nil {
		c.fail("", x.path, "told no: %v", err)
	}
}

const broken = "the disk is on fire"

// failing does it again while every call fails: whoever did it must be told.
func (c *crawl) failing(x todo) {
	err := guard(func() error {
		w, err := c.at(x.path[:len(x.path)-1])
		defer func() { _ = guard(w.end) }()
		if err != nil {
			return err
		}
		calls := func() map[string]int {
			w.g.mu.Lock()
			defer w.g.mu.Unlock()
			return maps.Clone(w.g.asked)
		}
		before := calls()
		for _, m := range methods {
			if !polled[m] {
				w.Daemon.Fail(m, errors.New(broken))
			}
		}
		if !w.do(x.path[len(x.path)-1]) {
			return nil
		}
		w.pump()
		if err := w.settle(); err != nil {
			return err
		}
		if err := w.steady(); err != nil {
			return err
		}
		// The app replaces a daemon of another version by itself as it starts
		// (core's matchDaemon), which on a busy machine can be as late as
		// this step. Nobody asked, and where it fails the box that says the
		// daemon is another version stays, with its button to restart it: that
		// is its word. A restart that was asked for is another matter.
		last := x.path[len(x.path)-1]
		unasked := !strings.Contains(strings.ToLower(last.What), "restart") && w.HasText("The daemon is another version of agentyard")
		// With a subagent on screen, its main agent's session is opened too,
		// for its tabs: the main agent's page says why it isn't.
		main := func(m string) bool {
			at := w.App.View.Peek().Agent
			return m == "OpenRunning" && app.MainOf(at) != at && w.App.PeekTabs(app.MainOf(at)).Error != ""
		}
		var made []string
		for m, n := range calls() {
			// A task's toast fetches its message, and offers to read it
			// in Messages where that fails.
			if !polled[m] && n > before[m] && !(m == "Task" && w.HasText("Read it")) && !(m == "RestartDaemon" && unasked) && !main(m) {
				made = append(made, m)
			}
		}
		if len(made) == 0 {
			return nil
		}
		slices.Sort(made)
		told := func(v view) bool {
			return slices.ContainsFunc(v.boxes, func(b ui.TestBox) bool {
				return strings.Contains(b.Name+b.Text+b.Value+b.Tip, broken[1:]) // it may begin a sentence
			})
		}
		v := look(w.Tester)
		if !told(v) {
			// How it got there, for it may not come again; and whether the
			// word was only late.
			late := ""
			if w.settle() == nil && told(look(w.Tester)) {
				late = " (said a moment later)"
			}
			c.quiet = append(c.quiet, fmt.Sprintf("%s: %v%s, by %v", x.key, made, late, x.path))
		}
		for _, p := range v.problems() {
			c.fail("", x.path, "with all calls failing: %s", p)
		}
		return w.calm()
	})
	if err != nil {
		c.fail("", x.path, "with all calls failing: %v", err)
	}
}

func (c *crawl) run(until time.Time) (done int) {
	w, err := c.at(nil)
	if err != nil {
		c.t.Fatal(err)
	}
	c.find(w, nil)
	first := app.Listed(w.App.Snap.Peek())
	_ = guard(w.end)
	for i := range 3 { // where the agent with files is
		c.one(todo{fmt.Sprintf("pane %d", i), []Step{{Do: "pane", N: i}}})
	}
	c.one(todo{"pages", []Step{{Do: "pane", N: 2}, {Do: "browser"}, {Do: "browser", N: 4}}})
	// The files of another branch and of a worktree, and what changed in them.
	for i := range 2 {
		c.one(todo{fmt.Sprintf("look %d", i), []Step{{Do: "pane"}, {Do: "look", N: 2 - 2*i}, {Do: "press", What: "Changes"}}})
	}
	// And a terminal that a click gave the keyboard: however short the crawl,
	// what the keyboard gets to from there is looked at (tabs).
	if len(first) > 0 {
		c.one(todo{"press the first agent", []Step{{Do: "press", What: first[0].Name}, {Do: "press", What: first[0].Name}}})
	}
	for len(c.queue) > 0 && time.Now().Before(until) {
		x := c.queue[0]
		c.queue = c.queue[1:]
		c.one(x)
		done++
	}
	return done
}

func TestCrawl(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AGENTYARD_CRAWL"))
	names := append(meshNames(), "sample+lost") // with unsaved text from the last time
	switch {
	case *crawlMesh != "":
		names = strings.Split(*crawlMesh, ",")
	case long == 0: // a taste of it, each time
		names = []string{"sample"}
	}
	limit := long
	if long == 0 {
		limit = 8 * time.Second
	}
	asked, end := map[string]int{}, time.Now().Add(limit)
	for i, name := range names {
		mesh, lost := strings.CutSuffix(name, "+lost")
		if meshes[mesh] == nil {
			t.Fatalf("no mesh %q; there are %v", name, meshNames())
		}
		c := &crawl{t: t, start: Start{Seed: 3, Mesh: mesh, Lost: map[bool]int{true: 3}[lost], Mac: i%2 == 0, Dark: i%4 > 1, Width: 1320, Height: 840}, dir: t.TempDir(), seen: map[string]bool{}, asked: asked, screens: map[string]bool{}, said: map[string]bool{}, covered: map[string]bool{}}
		done := c.run(time.Now().Add(time.Until(end) / time.Duration(len(names)-i))) // each its share
		left := time.Until(end).Round(time.Second)
		list := func(what string, x []string) {
			slices.Sort(x)
			t.Logf("%s: %d %s\n    %s", name, len(x), what, strings.Join(x, "\n    "))
		}
		if long == 0 {
			t.Logf("%s: %d things done, %d not yet", name, done, len(c.queue))
			// The taste fails as the whole does, on what it got to.
			if len(c.quiet) > 0 {
				t.Fail()
				list("fail without a word", c.quiet)
			}
			if len(c.noTab) > 0 {
				t.Fail()
				list("aren't reached by the keyboard (see tabs)", c.noTab)
			}
			continue
		}
		var gone []string
		for k := range c.seen {
			if strings.HasPrefix(k, "lost ") {
				gone = append(gone, k[5:])
			}
		}
		slices.Sort(gone)
		t.Logf("%s: %d things done, %d not yet, %v left", name, done, len(c.queue), left)
		list("screens", slices.Collect(maps.Keys(c.screens)))
		list("do nothing", c.idle)
		if len(c.quiet)+len(c.noTab) > 0 {
			t.Fail()
		}
		list("fail without a word", c.quiet)
		list("aren't reached by the keyboard (see tabs)", c.noTab)
		list("weren't there again", gone)
		list("were covered", slices.Collect(maps.Keys(c.covered)))
		if *crawlLog {
			list("reached", slices.Collect(maps.Keys(c.seen)))
		}
	}
	for m := range asked {
		if !slices.Contains(methods, m) {
			t.Errorf("%s is called, and isn't one of methods: it never fails here", m)
		}
	}
	if long > 0 {
		var never []string
		for _, m := range methods {
			if asked[m] == 0 {
				never = append(never, m)
			}
		}
		t.Logf("the daemon's calls never made: %v", never)
	}
}
