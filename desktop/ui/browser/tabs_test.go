package browser_test

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/browser"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
)

// names are the rows of the list of tabs, from the top.
func (r *rig) names() (out []string) {
	type at struct {
		y    float32
		name string
	}
	var all []at
	for _, x := range r.AccessAll() {
		if x.Role == ui.RoleListItem {
			all = append(all, at{x.Bounds.Y, x.Name})
		}
	}
	slices.SortStableFunc(all, func(x, y at) int { return int(x.y - y.y) })
	for _, x := range all {
		out = append(out, x.name)
	}
	return out
}

func (r *rig) listed(want ...string) {
	r.T.Helper()
	if got := r.names(); !slices.Equal(got, want) {
		r.T.Errorf("tabs %q, want %q", got, want)
	}
}

// key does one of the pane's shortcuts as the window gets it.
func (r *rig) key(act keys.Action) {
	r.T.Helper()
	mods, key := r.App.Keys.OfPage(act)
	r.Key(mods, key)
	r.Settle()
}

func (r *rig) row(name string) ui.Rect {
	r.T.Helper()
	for _, x := range r.AccessAll() {
		if x.Role == ui.RoleListItem && x.Name == name {
			return x.Bounds
		}
	}
	r.T.Fatalf("no row %q among %q", name, r.names())
	return ui.Rect{}
}

func center(b ui.Rect) ui.Point { return ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2} }

func (r *rig) clickRow(name string) {
	r.T.Helper()
	r.now = r.now.Add(time.Second)
	r.ClickAt(center(r.row(name)))
	r.Settle()
}

func (r *rig) menu(name string, path ...string) {
	r.T.Helper()
	r.RightClickAt(center(r.row(name)))
	if err := r.ChooseMenuItem(path...); err != nil {
		r.T.Fatal(err, r.Menu())
	}
	r.Settle()
}

func (r *rig) address() string {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleComboBox, "Address or search")
	if !ok {
		r.T.Fatal("no address field")
	}
	return x.Value
}

func five(r *rig) (out []*uitest.Page) {
	r.Engine.Titles = map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		r.Engine.Titles["https://"+n+".com"] = strings.ToUpper(n)
		out = append(out, r.visit("https://"+n+".com"))
	}
	return out
}

func TestTypeAnAddress(t *testing.T) {
	r := browse(t)
	if !r.Focused("Address or search") {
		t.Fatal("an empty browser doesn't start at its address")
	}
	r.Type("example.com")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.loaded("https://example.com")
	p := r.Engine.Pages[0]
	if p.Focuses == 0 {
		t.Error("the page didn't get the keyboard")
	}
	if got := r.address(); got != "https://example.com" {
		t.Errorf("the address is %q", got)
	}
	r.listed("Page https://example.com")
	// What's typed stays while the page goes on, and Esc has the address back.
	r.key(keys.PageAddress)
	r.Type("two words")
	p.Set(func(s *app.PageState) { s.Title = "New"; s.URL = "https://example.com/2" })
	r.Settle()
	if got := r.address(); got != "two words" {
		t.Errorf("a page changed what was typed to %q", got)
	}
	r.Key(0, ui.KeyEscape)
	if got := r.address(); got != "https://example.com/2" {
		t.Errorf("after Esc: %q", got)
	}
	r.key(keys.PageAddress)
	r.Type("two words")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if got := p.Did[len(p.Did)-1]; got != "load https://www.google.com/search?q=two+words" {
		t.Errorf("a search did %q", got)
	}
	if len(r.Engine.Pages) != 1 {
		t.Error("an address typed in a tab opened another")
	}
	// Enter with nothing changed loads it again.
	r.key(keys.PageAddress)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if got := p.Did[len(p.Did)-1]; got != "reload" {
		t.Errorf("Enter did %q", got)
	}
}

func TestPortsOnAnEmptyTab(t *testing.T) {
	r := browse(t)
	r.Click("Open localhost:5173")
	r.loaded("http://localhost:5173")
	// From the ports list, into a tab that's empty, else a new one.
	r.Click("Ports")
	r.Click("Open http://localhost:5173 in agentyard's browser")
	if len(r.Engine.Pages) != 2 {
		t.Errorf("%d pages", len(r.Engine.Pages))
	}
}

func TestLinksFromATerminal(t *testing.T) {
	r := start(t)
	r.Go("web")
	x := r.Showing()
	has := func() (out []string) {
		for _, i := range x.Options.Menu(core.Link{Text: x.Link}) {
			out = append(out, i.Text)
		}
		return out
	}
	if slices.Contains(has(), app.BrowseLabel) {
		t.Error("offered with no link")
	}
	for _, u := range []string{"file:///etc/passwd", "mailto:a@example.com"} {
		if x.Link = u; slices.Contains(has(), app.BrowseLabel) {
			t.Errorf("offered for %s", u)
		}
	}
	x.Link = "https://example.com/x"
	for _, i := range x.Options.Menu(core.Link{Text: x.Link}) {
		if i.Text == app.BrowseLabel {
			i.Run()
		}
	}
	r.Settle()
	r.loaded("https://example.com/x")
	if r.App.PeekTabs("web").Pane != app.Browser {
		t.Error("the browser isn't on screen")
	}
	// Nothing else gets in, whoever asks.
	for _, u := range []string{"javascript:alert(1)", "file:///etc/passwd", "", "https://" + strings.Repeat("a", 9000)} {
		r.App.Browse("web", u)
		r.Settle()
	}
	if len(r.Engine.Pages) != 1 {
		t.Errorf("%d pages", len(r.Engine.Pages))
	}
	r.App.Browse("gone", "https://example.com") // an agent that isn't there
	r.Settle()
}

func TestShortcuts(t *testing.T) {
	t.Run("here", shortcuts)
	notMac = true
	defer func() { notMac = false }()
	t.Run("not on macOS", shortcuts)
}

func shortcuts(t *testing.T) {
	r := browse(t)
	p := five(r)
	r.key(keys.PageNext) // round
	r.Has("https://a.com")
	r.key(keys.PagePrev)
	if r.address() != "https://e.com" {
		t.Errorf("at %s", r.address())
	}
	e := p[4]
	r.key(keys.PageReload)
	r.key(keys.PageReloadAll)
	r.key(keys.PageTools)
	r.key(keys.PageLarger)
	r.key(keys.PageLarger)
	if e.Zoomed != 1.25 {
		t.Errorf("zoomed to %v", e.Zoomed)
	}
	r.Has("125%")
	r.key(keys.PageSmaller)
	r.key(keys.PageUsual)
	if e.Zoomed != 1 {
		t.Errorf("zoomed to %v", e.Zoomed)
	}
	for range 30 {
		r.key(keys.PageLarger)
	}
	if e.Zoomed != 5 {
		t.Errorf("zoomed to %v", e.Zoomed)
	}
	r.key(keys.PageBack) // there's none
	if want := []string{"load https://e.com", "reload", "reload all", "devtools"}; !slices.Equal(e.Did[:4], want) || slices.Contains(e.Did, "back") {
		t.Errorf("did %q", e.Did)
	}
	e.Load("https://e.com/2")
	r.Settle()
	r.key(keys.PageBack)
	r.key(keys.PageForward)
	if r.address() != "https://e.com/2" || !slices.Contains(e.Did, "back") || !slices.Contains(e.Did, "forward") {
		t.Errorf("at %s, did %q", r.address(), e.Did)
	}
	// The key closes tabs, then the pane; another has them back.
	r.key(keys.PageClose)
	r.key(keys.PageClose)
	r.key(keys.PageReopen)
	r.listed("A", "B", "C", "D")
	if r.address() != "https://d.com" {
		t.Errorf("reopened, at %s", r.address())
	}
	r.key(keys.PageReopen)
	if r.address() != "https://e.com/2" {
		t.Errorf("reopened, at %s", r.address())
	}
	for range 5 {
		if !slices.Contains(r.App.PeekTabs("web").Panes, app.Browser) {
			t.Fatal("the pane closed with tabs in it")
		}
		r.key(keys.PageClose)
	}
	r.key(keys.PageNew) // an empty one doesn't count
	r.listed("New tab")
	r.key(keys.PageClose)
	if slices.Contains(r.App.PeekTabs("web").Panes, app.Browser) {
		t.Error("the pane stays with nothing in it")
	}
	r.loaded()
	// Elsewhere they're what they were.
	n := len(r.Daemon.Calls())
	r.Press(keys.NewShell)
	r.Settle()
	if len(r.Daemon.Calls()) == n {
		t.Error("the new shell's key does nothing on a terminal")
	}
}

// The menu bar's items run Do, not the window's shortcuts.
func TestMenuBar(t *testing.T) {
	r := browse(t)
	five(r)
	r.App.Do(keys.Find)
	r.Settle()
	if !r.Focused("Find") {
		t.Error("Find isn't the page's")
	}
	// A new shell and closing the agent's tab are what they are anywhere, from
	// the menu bar, in the pane and in a page.
	for _, do := range []func(keys.Action){r.App.Do, r.Press, func(act keys.Action) { r.Engine.Live()[0].Key(r.App.Keys.Of(act)) }} {
		r.App.ShowPane("web", app.Browser)
		r.Settle()
		n := len(r.Daemon.Calls())
		do(keys.NewShell)
		r.Settle()
		if p := r.App.PeekTabs("web").Pane; len(r.Daemon.Calls()) == n || p != "" {
			t.Errorf("no new shell: %q is on screen", p)
		}
		r.App.ShowPane("web", app.Browser)
		r.Settle()
		do(keys.CloseWindow)
		r.Settle()
		if slices.Contains(r.App.PeekTabs("web").Panes, app.Browser) {
			t.Error("the browser stays")
		}
		r.App.ShowPane("web", app.Browser)
		r.Settle()
		r.listed("A", "B", "C", "D", "E")
	}
}

// Keys pressed in a page come to the app first.
// The arrows go through the agents and the tabs from a page as from anywhere,
// but for one with the keyboard in a text field.
func TestArrowsInAPage(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	for _, act := range []keys.Action{keys.NextWindow, keys.PrevWindow, keys.NextAgent, keys.PrevAgent} {
		r.App.ShowAgent("web")
		r.App.ShowPane("web", app.Browser)
		r.Settle()
		p.Set(func(s *app.PageState) { s.InText = true })
		r.Settle()
		if p.Key(r.App.Keys.Of(act)) {
			t.Errorf("%s is taken from a text field", act)
		}
		p.Set(func(s *app.PageState) { s.InText = false })
		r.Settle()
		if !p.Key(r.App.Keys.Of(act)) {
			t.Errorf("%s does nothing in a page", act)
		}
		r.Settle()
		if at := r.App.View.Peek(); at.Agent == "web" && r.App.PeekTabs("web").Pane == app.Browser {
			t.Errorf("%s leaves the page on screen", act)
		}
	}
}

func TestKeysInAPage(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	press := func(act keys.Action) bool { return p.Key(r.App.Keys.OfPage(act)) }
	took := press(keys.PageAddress)
	r.Settle()
	if !took || !r.Focused("Address or search") {
		t.Error("the address key did nothing in a page")
	}
	if p.Key(0, ui.KeyA) || p.Key(ui.Cmd, ui.KeyC) || p.Key(0, ui.KeyEnter) {
		t.Error("the app took a key of the page's")
	}
	if r.App.Keys.Mac {
		for _, k := range []ui.Key{ui.KeyR, ui.KeyBracketLeft, ui.KeyBracketRight} { // the pane's have ⌥ too
			if p.Key(ui.Super, k) {
				t.Errorf("the app took ⌘ and %v from a page", k)
			}
		}
	}
	at := slices.IndexFunc(r.App.PeekTabs("web").Named(), func(x app.Tab) bool { return x.Pane == app.Browser })
	if !p.Key(r.App.Keys.Of(keys.WindowAt(0))) {
		t.Error("the first tab's key did nothing in a page")
	}
	r.Settle()
	if r.App.PeekTabs("web").Pane == app.Browser {
		t.Error("the browser is still on screen")
	}
	r.Press(keys.WindowAt(at))
	if r.App.PeekTabs("web").Pane != app.Browser {
		t.Error("the browser's own number doesn't show it")
	}
	r.Settle()
	if !p.Key(r.App.Keys.Of(keys.Palette)) {
		t.Error("the app's own key did nothing")
	}
	r.Settle()
	if !r.App.Palette.Peek() {
		t.Error("the palette isn't open")
	}
	// The key that leaves a terminal leaves a page too, for its own Tab.
	r.Key(0, ui.KeyEscape)
	r.Settle()
	p.Focus()
	r.Settle()
	if !r.Focused("Web page") {
		t.Fatal("the page doesn't have the keyboard")
	}
	p.Key(r.App.Keys.Of(keys.Controls))
	r.Settle()
	if r.Focused("Web page") {
		t.Error("the keyboard doesn't leave a page")
	}
}

func TestFind(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	r.key(keys.PageFind)
	if !r.Focused("Find") {
		t.Fatal("no find bar")
	}
	r.Type("go")
	r.Settle()
	p.Options.OnFind(app.TermFind{Query: "go", Active: 2, Count: 7})
	r.Settle()
	r.Has("2 of 7")
	r.Key(0, ui.KeyEnter)
	r.Key(ui.Shift, ui.KeyEnter)
	if !slices.Equal(p.Did[len(p.Did)-3:], []string{"find go", "find go", "find back go"}) {
		t.Errorf("did %q", p.Did)
	}
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if p.Did[len(p.Did)-1] != "find " {
		t.Errorf("did %q", p.Did)
	}
	p.Options.OnFind(app.TermFind{Query: "go", Active: 2, Count: 7}) // too late
	r.key(keys.PageFind)
	r.Type("stop") // in place of what was searched for
	r.Settle()
	if p.Did[len(p.Did)-1] != "find stop" {
		t.Errorf("did %q", p.Did)
	}
	r.key(keys.PageNext) // it goes with the page
	if _, ok := r.AccessNamed("Find on the page"); ok {
		t.Error("the find bar stays for another page")
	}
}

func TestFolders(t *testing.T) {
	r := browse(t)
	five(r)
	r.Click("New folder")
	r.Type("  Docs   and\tmore ")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.listed("Docs and more, folder", "A", "B", "C", "D", "E")
	r.menu("B", "Move to folder", "Docs and more")
	r.menu("D", "Move to folder", "Docs and more")
	r.listed("Docs and more, folder", "B", "D", "A", "C", "E")
	r.menu("A", "Move to folder", "New folder…")
	r.Fill("Folder name", "Two")
	r.Click("Make folder")
	r.listed("Docs and more, folder", "B", "D", "Two, folder", "A", "C", "E")
	r.clickRow("Docs and more, folder")
	r.listed("Docs and more, folder", "Two, folder", "A", "C", "E")
	// A page in a closed folder that shows opens it.
	r.Fill("Search tabs", "b")
	r.listed("B")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.address() != "https://b.com" {
		t.Errorf("at %s", r.address())
	}
	r.Fill("Search tabs", "")
	r.listed("Docs and more, folder", "B", "D", "Two, folder", "A", "C", "E")
	r.menu("Docs and more, folder", "Rename…")
	r.Fill("Folder name", "Docs")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.menu("Docs, folder", "New tab in the folder")
	r.listed("Docs, folder", "B", "D", "New tab", "Two, folder", "A", "C", "E")
	r.menu("D", "Move to folder", "Out of its folder")
	r.listed("Docs, folder", "B", "New tab", "Two, folder", "A", "C", "E", "D")
	r.menu("Docs, folder", "Close its 2 tabs")
	r.menu("Two, folder", "Remove the folder, keep its tabs")
	r.listed("Docs, folder", "C", "E", "A", "D")
	r.key(keys.PageReopen)
	r.listed("Docs, folder", "B", "C", "E", "A", "D")
}

func TestDragging(t *testing.T) {
	r := browse(t)
	five(r)
	r.Click("New folder")
	r.Type("F")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	drag := func(from, to string, part float32) {
		t.Helper()
		b := r.row(to)
		r.Drag(center(r.row(from)), ui.Point{X: b.X + b.W/2, Y: b.Y + b.H*part})
		r.Settle()
	}
	drag("E", "F, folder", 0.5)
	r.listed("F, folder", "E", "A", "B", "C", "D")
	drag("D", "A", 0.2)
	r.listed("F, folder", "E", "D", "A", "B", "C")
	drag("D", "B", 0.8)
	r.listed("F, folder", "E", "A", "B", "D", "C")
	drag("A", "E", 0.8)
	r.listed("F, folder", "E", "A", "B", "D", "C")
	drag("B", "E", 0.2)
	r.listed("F, folder", "B", "E", "A", "D", "C")
	drag("E", "D", 0.2) // out of it
	r.listed("F, folder", "B", "A", "E", "D", "C")
	drag("C", "C", 0.9)
	r.listed("F, folder", "B", "A", "E", "D", "C")
	c := r.row("C")
	r.Drag(center(r.row("B")), ui.Point{X: c.X + 40, Y: c.Y + 90}) // under the last
	r.Settle()
	r.listed("F, folder", "A", "E", "D", "C", "B")
	r.Click("New folder")
	r.Type("G")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	drag("G, folder", "F, folder", 0.2)
	r.listed("G, folder", "F, folder", "A", "E", "D", "C", "B")
	drag("G, folder", "D", 0.2)
	r.listed("F, folder", "A", "G, folder", "E", "D", "C", "B")
	// A drag isn't a click: what shows stays.
	if r.address() != "https://e.com" {
		t.Errorf("at %s", r.address())
	}
}

func TestListKeys(t *testing.T) {
	r := browse(t)
	five(r)
	r.Click("New folder")
	r.Type("F")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.menu("A", "Move to folder", "F")
	r.clickRow("C")
	if err := r.Focus("Tabs"); err != nil {
		t.Fatal(err)
	}
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyDelete)
	r.Settle()
	r.listed("F, folder", "A", "B", "C", "E")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.address() != "https://e.com" {
		t.Errorf("Enter shows %s", r.address())
	}
	_ = r.Focus("Tabs")
	r.Key(0, ui.KeyHome)
	r.Key(0, ui.KeyLeft)
	r.Settle()
	r.listed("F, folder", "B", "C", "E")
	r.Key(0, ui.KeyRight)
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyLeft) // to its folder
	r.Key(0, ui.KeyF2)
	r.Settle()
	r.Fill("Folder name", "G")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.listed("G, folder", "A", "B", "C", "E")
	// Down from the search goes through what's found.
	r.Fill("Search tabs", ".com")
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.address() != "https://b.com" {
		t.Errorf("the second found is %s", r.address())
	}
}

func TestTabMenu(t *testing.T) {
	r := browse(t)
	p := five(r)
	r.menu("E", "Load again")
	if got := p[4].Did[len(p[4].Did)-1]; got != "reload" {
		t.Errorf("did %q", got)
	}
	r.menu("B", "Load again") // which isn't loaded
	if r.address() != "https://b.com" {
		t.Errorf("at %s", r.address())
	}
	r.menu("B", "Copy the address")
	if r.Clipboard() != "https://b.com" {
		t.Errorf("copied %q", r.Clipboard())
	}
	r.menu("B", "Open in your browser")
	if !slices.Contains(r.Sys.Opened(), "https://b.com") {
		t.Errorf("opened %q", r.Sys.Opened())
	}
	r.menu("B", "Open it twice")
	r.listed("A", "B", "B", "C", "D", "E")
	r.menu("C", "Close")
	r.menu("D", "Close the others")
	r.listed("D")
	if r.address() != "https://d.com" {
		t.Errorf("at %s", r.address())
	}
	r.menu("D", "Open the closed tab again")
	if len(r.names()) != 2 {
		t.Errorf("tabs %q", r.names())
	}
}

// The middle button and the × close a row that isn't shown, and leave the
// rest as it was.
func TestCloseByPointer(t *testing.T) {
	r := browse(t)
	five(r)
	p := center(r.row("B"))
	r.PressButton(p, 2, 1)
	r.ReleaseButton(p, 2)
	r.Settle()
	r.listed("A", "C", "D", "E")
	r.MoveTo(center(r.row("C")))
	r.Click("Close C")
	r.listed("A", "D", "E")
	if r.address() != "https://e.com" {
		t.Errorf("at %s", r.address())
	}
}

// ---- what's loaded

func TestMemory(t *testing.T) {
	r := browse(t)
	five(r)
	r.loaded("https://c.com", "https://d.com", "https://e.com") // the one on screen and two more
	r.Pass(browser.KeepFor - 10*time.Second)
	if len(r.live()) != 3 {
		t.Errorf("after 4:59: %q", r.live())
	}
	r.Pass(12 * time.Second)
	r.loaded("https://e.com")
	r.Pass(24 * time.Hour)
	r.loaded("https://e.com")
	if len(r.waits) != 0 {
		t.Errorf("%d timers with nothing to let go of", len(r.waits))
	}
	// Its row is as it was, and it loads again.
	r.listed("A", "B", "C", "D", "E")
	r.clickRow("A")
	r.loaded("https://a.com", "https://e.com")
	// What plays or was typed in stays, however long, and beside the two.
	r.clickRow("B")
	b := r.Engine.Pages[len(r.Engine.Pages)-1]
	b.Set(func(s *app.PageState) { s.Audible = true })
	r.Settle()
	r.clickRow("C")
	c := r.Engine.Pages[len(r.Engine.Pages)-1]
	c.Set(func(s *app.PageState) { s.Edited = true })
	r.Settle()
	r.clickRow("D")
	r.loaded("https://a.com", "https://b.com", "https://c.com", "https://d.com", "https://e.com")
	r.Pass(time.Hour)
	r.loaded("https://b.com", "https://c.com", "https://d.com")
	b.Set(func(s *app.PageState) { s.Audible = false })
	r.Settle()
	r.Pass(browser.KeepFor - time.Second) // from the end of the song
	if b.Closed {
		t.Error("a page was closed as its sound ended")
	}
	r.Pass(2 * time.Second)
	r.loaded("https://c.com", "https://d.com")
	// Off screen the page that showed is one of those used last.
	r.App.ShowTab("web", app.Tab{})
	r.Settle()
	r.loaded("https://c.com", "https://d.com")
	r.Pass(browser.KeepFor + time.Second)
	r.loaded("https://c.com")
	r.show("web")
	r.loaded("https://c.com", "https://d.com")
	// Other agents' count too.
	r.App.ShowAgent("api")
	r.show("api")
	r.visit("https://x.com")
	r.visit("https://y.com")
	r.visit("https://z.com")
	r.loaded("https://c.com", "https://x.com", "https://y.com", "https://z.com")
}

func TestPaneClosed(t *testing.T) {
	r := browse(t)
	p := five(r)
	r.App.CloseTab("web", app.Tab{Pane: app.Browser})
	r.Settle()
	r.loaded()
	if len(r.waits) != 2 { // the tabs' file's, and the history's
		t.Errorf("%d timers", len(r.waits))
	}
	for _, x := range p {
		x.Options.OnState(app.PageState{URL: "https://late.com"}) // too late: nothing is told after Close
		x.Options.OnIcon(nil)
		x.Options.OnHover("https://late.com")
		x.Options.OnGone("late")
		x.Options.OnClose()
		x.Options.OnOpen("https://late.com", false, nil)
	}
	r.show("web")
	r.listed("A", "B", "C", "D", "E")
	r.loaded("https://e.com")
	// Text that would be lost: it asks.
	r.Engine.Live()[0].Set(func(s *app.PageState) { s.Edited = true })
	r.Settle()
	no := true
	r.Sys.Answer = func(q native.Question) int {
		if !strings.Contains(q.Detail, "“E” has text you typed") {
			t.Errorf("asks %q", q.Detail)
		}
		if no {
			return 1
		}
		return 0
	}
	r.App.CloseTab("web", app.Tab{Pane: app.Browser})
	r.Settle()
	r.loaded("https://e.com")
	no = false
	r.App.CloseTab("web", app.Tab{Pane: app.Browser})
	r.Settle()
	r.loaded()
}

func TestManyTabs(t *testing.T) {
	r := browse(t)
	r.Engine.Titles = map[string]string{}
	for i := range 200 {
		r.Engine.Titles[fmt.Sprintf("https://%d.com", i)] = fmt.Sprintf("Tab number %d", i)
		r.visit(fmt.Sprintf("https://%d.com", i))
	}
	if n := len(r.live()); n != 3 {
		t.Errorf("%d pages loaded", n)
	}
	if n := len(r.names()); n > 60 {
		t.Errorf("%d rows are made for a window with room for 25", n)
	}
	if !slices.Contains(r.names(), "Tab number 199") {
		t.Error("the tab shown isn't in sight")
	}
	r.Fill("Search tabs", "number 157")
	r.listed("Tab number 157")
	r.Key(0, ui.KeyEnter)
	r.Fill("Search tabs", "")
	if r.Settle(); !slices.Contains(r.names(), "Tab number 157") {
		t.Errorf("the tab found isn't in sight: %q", r.names())
	}
	r.menu("Tab number 157", "Close the others")
	r.listed("Tab number 157")
}

// With nothing going on the pane does nothing: what moves is the window's
// beside it, as with a terminal on screen.
func TestIdle(t *testing.T) {
	r := start(t)
	r.Go("web")
	minute := func() int {
		r.Advance(5 * time.Second)
		was := r.Stats()
		r.Advance(time.Minute)
		return r.Stats().Bindings - was.Bindings
	}
	want := minute()
	r.show("web")
	five(r)
	if got := minute(); got > want {
		t.Errorf("%d bindings ran in an idle minute, %d without the browser", got, want)
	}
}

// ---- the file

func TestRestart(t *testing.T) {
	dir := t.TempDir()
	r := browse(t, uitest.Options{StateDir: dir})
	r.Pass(time.Minute)
	files := func() []string {
		list, _ := filepath.Glob(filepath.Join(dir, "browser", "*"))
		return list
	}
	if len(files()) != 0 {
		t.Errorf("an empty browser wrote %q", files())
	}
	r.key(keys.PageNew)
	r.Pass(time.Minute)
	if len(files()) != 0 {
		t.Errorf("an empty tab wrote %q", files())
	}
	p := five(r)
	p[4].Options.OnIcon(dot(color.RGBA{220, 0, 0, 255}))
	r.Click("New folder")
	r.Type("F")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.menu("B", "Move to folder", "F")
	r.clickRow("F, folder")
	r.clickRow("C")
	r.Click("Hide the tabs")
	r.Pass(2 * time.Second)
	if len(files()) != 2 { // the tabs, and the history
		t.Fatalf("files %q", files())
	}
	for _, f := range files() {
		if i, err := os.Stat(f); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
			t.Errorf("%v %v", i.Mode(), err)
		}
	}
	r.App.Quitting(false)

	again := func() {
		titles := r.Engine.Titles
		r = start(t, uitest.Options{StateDir: dir})
		r.Engine.Titles = titles
		r.Go("web")
		r.show("web")
	}
	again()
	if r.address() != "https://c.com" {
		t.Errorf("at %s", r.address())
	}
	r.loaded("https://c.com")
	if n := r.names(); len(n) != 0 {
		t.Errorf("the list shows: %q", n)
	}
	r.Click("Show the tabs")
	r.listed("F, folder", "A", "C", "D", "E")
	if len(r.App.PeekTabs("api").Panes) != 0 {
		t.Error("another agent has a browser")
	}
	// What changed a moment before quitting is kept too.
	r.clickRow("D")
	r.App.Quitting(false)
	again()
	if r.address() != "https://d.com" {
		t.Errorf("at %s", r.address())
	}
}

func TestDamagedFile(t *testing.T) {
	good := `{"agent":"web","tabs":[{"url":"https://a.com","title":"A\u202e\u0000","folder":9},{"url":"javascript:alert(1)"},{"url":"file:///x"},{"url":"https://b.com","icon":"x","folder":-1}],"icons":{"x":"AAAA"},"shown":99,"width":100000}`
	for name, text := range map[string]string{"half": good[:60], "empty": "", "another's": strings.Replace(good, `"web"`, `"api"`, 1), "good": good, "null": "null", "list": "[]"} {
		dir := t.TempDir()
		file := filepath.Join(dir, "browser", "tabs-web.json")
		_ = os.MkdirAll(filepath.Dir(file), 0o700)
		_ = os.WriteFile(file, []byte(text), 0o600)
		r := browse(t, uitest.Options{StateDir: dir})
		if name == "good" {
			if n := r.names(); len(n) != 2 || !strings.HasPrefix(n[0], "A") || n[1] != "b.com" {
				t.Errorf("tabs %q", n)
			}
			r.loaded()
			continue
		}
		r.listed()
		if _, err := os.Stat(file + ".damaged"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRemovedAgent(t *testing.T) {
	dir := t.TempDir()
	r := browse(t, uitest.Options{StateDir: dir})
	five(r)
	r.show("infra@devbox")
	r.visit("https://far.com")
	r.Pass(2 * time.Second)
	file := func(agent string) bool {
		_, err := os.Stat(filepath.Join(dir, "browser", "tabs-"+agent+".json"))
		return err == nil
	}
	if !file("web") || !file("infra@devbox") {
		t.Fatal("no files")
	}
	drop := func(agent string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Cards = slices.DeleteFunc(slices.Clone(m.Snap.Cards), func(x registry.Card) bool { return x.Address == agent })
		})
		r.Refresh()
		r.Settle()
	}
	// A mesh that can't be read says nothing about its agents.
	r.Daemon.Fail("Snapshot", errors.New("mesh.yaml: line 3"))
	drop("web")
	if !file("web") {
		t.Fatal("dropped for a mesh that can't be read")
	}
	r.Daemon.Fail("Snapshot", nil)
	r.Refresh()
	r.Settle()
	if file("web") {
		t.Error("the file of a removed agent stays")
	}
	// Another machine's, while that can't be heard, may be back.
	link := func(up bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Links = []control.LinkInfo{{Host: "devbox", Up: up, Since: r.now.Add(-time.Hour)}}
		})
	}
	link(false)
	drop("infra@devbox")
	if !file("infra@devbox") {
		t.Error("dropped the tabs of an agent that's out of reach")
	}
	link(true)
	r.Refresh()
	r.Settle()
	if file("infra@devbox") {
		t.Error("the file of another machine's removed agent stays")
	}
	r.loaded()
	// One removed while the app was closed.
	_ = os.WriteFile(filepath.Join(dir, "browser", "tabs-long-gone.json"), []byte(`{"agent":"long-gone"}`), 0o600)
	r = start(t, uitest.Options{StateDir: dir})
	r.Until("the file is gone", func() bool { r.Settle(); return !file("long-gone") })
}

// ---- what goes wrong

func TestInstall(t *testing.T) {
	r := start(t, uitest.Options{NoBrowser: app.ErrNoEngine})
	r.Go("web")
	r.App.Browse("web", "https://example.com")
	r.Settle()
	r.Has(" MB to download, and takes about ", "Open the page in your browser")
	r.Engine.Setup = func(_ context.Context, say func(string)) error {
		say("Downloading 40 of 105 MB")
		return errors.New("no network")
	}
	r.Click("Install")
	r.Has("no network")
	ready := make(chan bool)
	r.Engine.Setup = func(ctx context.Context, say func(string)) error {
		say("Downloading 40 of 105 MB")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
			return nil
		}
	}
	press := func(label string) {
		if err := r.Tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	step := func() { // without waiting for the install itself, as Until would
		t.Helper()
		for i := 0; !r.HasText("Downloading 40 of 105 MB"); i++ {
			if i > 5000 {
				t.Fatal("no step shows")
			}
			time.Sleep(time.Millisecond)
			r.App.Drain()
			r.Frame()
		}
	}
	press("Install")
	step()
	press("Cancel")
	r.Settle()
	r.Hasnt("canceled", "no network", "Downloading 40")
	press("Install")
	step()
	close(ready)
	r.Settle()
	r.loaded("https://example.com") // what was asked for
}

func TestNoBrowserHere(t *testing.T) {
	r := start(t, uitest.Options{NoBrowser: app.ErrNoBrowser})
	r.Go("web")
	if n := slices.IndexFunc(r.App.AgentMenu("web"), func(i kit.MenuItem) bool { return strings.Contains(i.Text, "Browser") }); n >= 0 {
		t.Error("the menu offers it")
	}
	for _, i := range r.Showing().Options.Menu(core.Link{Text: "https://example.com"}) {
		if i.Text == app.BrowseLabel {
			t.Error("a terminal offers it")
		}
	}
	r.show("web") // it was open, on another computer's state
	r.Has("isn't made for this kind of computer yet")
}

func TestErrorsAndCrashes(t *testing.T) {
	r := browse(t)
	p := five(r)
	e := p[4]
	e.Set(func(s *app.PageState) { s.Error = "e.com can't be found."; s.Title = "" })
	r.Settle()
	r.Has("This page didn't load", "e.com can't be found.")
	r.Click("Try again")
	r.Hasnt("This page didn't load")
	e.Crash("it ran out of memory")
	r.Settle()
	r.Has("This page stopped", "it ran out of memory")
	if !e.Closed {
		t.Error("a crashed page wasn't closed")
	}
	r.Pass(time.Hour)
	n := len(r.Engine.Pages)
	r.Click("Load it again")
	r.Hasnt("This page stopped")
	if len(r.Engine.Pages) != n+1 {
		t.Error("it wasn't loaded again")
	}
	r.clickRow("A")
	r.Engine.Live()[0].Crash("behind") // off screen: it loads as it's chosen
	r.Settle()
	r.Hasnt("This page stopped")
	r.Engine.Refuse = errors.New("no memory left")
	r.clickRow("B")
	r.Has("This page stopped", "no memory left")
	r.Engine.Refuse = nil
	r.key(keys.PageReload)
	r.Hasnt("This page stopped")
}

func TestQuestions(t *testing.T) {
	r := browse(t)
	p := five(r)
	e, d := p[4], p[3]
	a := e.Ask(app.PageQuestion{Kind: "alert", From: "e.com", Text: "Hello <b>you</b>"})
	r.Settle()
	r.Has("e.com says", "Hello <b>you</b>")
	r.Click("OK")
	if !a.Said || !a.OK {
		t.Errorf("%+v", a)
	}
	a = e.Ask(app.PageQuestion{Kind: "prompt", From: "e.com", Text: "Name?", First: "Bob"})
	r.Settle()
	r.Has("No more questions from this page")
	r.Fill("Your answer", "Ann")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if a.Text != "Ann" || !a.OK {
		t.Errorf("%+v", a)
	}
	a = e.Ask(app.PageQuestion{Kind: "confirm", From: "e.com", Text: "Sure?"})
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if !a.Said || a.OK {
		t.Errorf("%+v", a)
	}
	a = e.Ask(app.PageQuestion{Kind: "login", From: "e.com"})
	r.Settle()
	r.Fill("Name", "ann")
	r.Key(0, ui.KeyEnter)
	r.Type("sesame")
	r.Hasnt("sesame")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if a.Text != "ann" || a.Secret != "sesame" {
		t.Errorf("%+v", a)
	}
	a = e.Ask(app.PageQuestion{Kind: "allow", From: "e.com", Text: "read what you copied"})
	r.Settle()
	r.Has("e.com wants to read what you copied")
	r.Key(0, ui.KeyEnter) // by accident
	r.Settle()
	if !a.Said || a.OK {
		t.Errorf("%+v", a)
	}
	a = e.Ask(app.PageQuestion{Kind: "allow", From: "e.com", Text: "download several files"})
	r.Settle()
	r.Click("Allow")
	if !a.OK {
		t.Errorf("%+v", a)
	}
	// No more, but for what matters.
	e.Ask(app.PageQuestion{Kind: "confirm", From: "e.com", Text: "Again?"})
	r.Settle()
	r.Click("No more questions from this page")
	r.Click("Cancel")
	if a = e.Ask(app.PageQuestion{Kind: "confirm", From: "e.com", Text: "And again?"}); !a.Said {
		t.Error("it asks again")
	}
	a = e.Ask(app.PageQuestion{Kind: "leave", From: "e.com"})
	r.Settle()
	r.Has("Leave e.com?")
	r.Click("Leave")
	if !a.OK {
		t.Errorf("%+v", a)
	}
	// Off screen it waits, and keeps its page.
	a = d.Ask(app.PageQuestion{Kind: "alert", From: "d.com", Text: "Psst"})
	b := d.Ask(app.PageQuestion{Kind: "alert", From: "d.com", Text: "Second"})
	r.Settle()
	r.Hasnt("Psst")
	r.Pass(time.Hour)
	if d.Closed || a.Said {
		t.Error("a page that waits for an answer was closed")
	}
	r.clickRow("D")
	r.Has("Psst")
	r.Click("OK")
	r.Has("Second")
	d.Crash("gone") // with a question open
	r.Settle()
	r.Hasnt("Second")
	if !b.Said || b.OK {
		t.Errorf("%+v", b)
	}
}

func TestOpensAndCloses(t *testing.T) {
	r := browse(t)
	five(r)
	r.clickRow("D")
	d := r.Engine.Live()[len(r.Engine.Live())-1]
	for _, x := range r.Engine.Live() {
		if x.State.URL == "https://d.com" {
			d = x
		}
	}
	for i := range 3 {
		d.Open(fmt.Sprintf("https://d%d.com", i), true)
	}
	r.Settle()
	r.listed("A", "B", "C", "D", "Page https://d0.com", "Page https://d1.com", "Page https://d2.com", "E")
	if r.address() != "https://d.com" {
		t.Error("one opened behind came on screen")
	}
	in := d.Open("https://login.com", false)
	r.Settle()
	if r.address() != "https://login.com" {
		t.Errorf("at %s", r.address())
	}
	in.Options.OnClose() // it signed in
	r.Settle()
	if r.address() != "https://d.com" {
		t.Errorf("back at %s", r.address())
	}
	d.Options.OnClose() // the user opened this one: it isn't a script's to close
	r.Settle()
	r.Has("The page closed itself")
	r.listed("A", "B", "C", "D", "Page https://d0.com", "Page https://d1.com", "Page https://d2.com", "E")
	blank := r.visit("https://f.com").Open("about:blank", false)
	r.Settle()
	if blank.Closed || r.address() != "" {
		t.Errorf("a script's empty window: %v %q", blank.Closed, r.address())
	}
}

func TestDownloads(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	stopped := false
	d := app.Download{ID: 1, Name: "big\u202e.zip", Got: 5e6, All: 20e6, Cancel: func() { stopped = true }}
	p.Options.OnDownload(d)
	r.Settle()
	r.Click("Downloads")
	r.Has("5 MB of 20 MB")
	r.Click("Stop downloading it")
	if !stopped {
		t.Error("not stopped")
	}
	d.ID, d.Name = 2, "two.zip"
	p.Options.OnDownload(d)
	// The tab closes: the file goes on.
	r.key(keys.PageClose)
	if p.Closed {
		t.Fatal("the page closed with a download under way")
	}
	r.listed("A", "B", "C", "D")
	r.App.ShowTab("web", app.Tab{})
	r.Settle()
	d.ID, d.Err = 1, "stopped"
	p.Options.OnDownload(d)
	d.ID, d.Err, d.Done, d.Path, d.Got = 2, "", true, "/home/me/Downloads/two.zip", 20e6
	p.Options.OnDownload(d)
	r.Settle()
	if !p.Closed {
		t.Error("the page stays after its downloads")
	}
	r.Has("Downloaded two.zip")
	r.Click("Show")
	if !slices.Equal(r.Sys.Revealed(), []string{"/home/me/Downloads/two.zip"}) {
		t.Errorf("revealed %q", r.Sys.Revealed())
	}
	r.show("web")
	r.Click("Downloads")
	r.Has("Not downloaded: stopped", "20 MB")
	r.Click("Show it in its folder")
	r.Click("Clear the list")
	r.Has("Nothing was downloaded")
	// A tab opened only for a file goes.
	r.Engine.Slow = true
	from := r.visit("https://files.com")
	n := len(r.names())
	f := from.Open("https://files.com/x.zip", false)
	f.Options.OnDownload(app.Download{ID: 1, Name: "x.zip"})
	r.Settle()
	if len(r.names()) != n || f.Closed {
		t.Errorf("tabs %q, closed %v", r.names(), f.Closed)
	}
	f.Options.OnGone("crash")
	r.Settle()
	r.Hasnt("so far")
}

func TestPageMenu(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	texts := func(c app.PageClick) (out []string) {
		for _, i := range p.Options.Menu(c) {
			out = append(out, i.Text)
		}
		return out
	}
	run := func(c app.PageClick, text string) {
		t.Helper()
		for _, i := range p.Options.Menu(c) {
			if i.Text == text {
				i.Run()
				r.Settle()
				return
			}
		}
		t.Fatalf("no %q in %q", text, texts(c))
	}
	link := app.PageClick{Link: "https://l.com"}
	run(link, "Add the link to the tabs")
	r.listed("A", "B", "C", "D", "E", "l.com")
	run(link, "Copy the link")
	if r.Clipboard() != "https://l.com" {
		t.Error("not copied")
	}
	if x := texts(app.PageClick{Link: "javascript:alert(1)"}); slices.Contains(x, "Open the link in a new tab") {
		t.Errorf("a script can be opened: %q", x)
	}
	run(app.PageClick{Editable: true, CanPaste: true}, "Paste without its look")
	run(app.PageClick{Selection: "x"}, "Copy")
	if got := p.Did[len(p.Did)-2:]; !slices.Equal(got, []string{"edit paste_plain", "edit copy"}) {
		t.Errorf("did %q", got)
	}
	run(app.PageClick{Selection: " some\n words"}, "Search the web for “some words”")
	if r.address() != "https://www.google.com/search?q=some+words" {
		t.Errorf("at %s", r.address())
	}
}

// Both sheets of keys say what the pane's are.
func TestSheet(t *testing.T) {
	r := start(t)
	r.Press(keys.Shortcuts)
	r.Fill("Search shortcuts", "browser")
	r.Has("Browser", "New tab, close it, open the closed one again", r.App.Keys.PageLabel(keys.PageAddress))
}

func TestCommands(t *testing.T) {
	r := browse(t)
	five(r)
	r.App.ShowTab("web", app.Tab{})
	r.Settle()
	r.Press(keys.Palette)
	r.Type("find a tab")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.App.PeekTabs("web").Pane != app.Browser || !r.Focused("Search tabs") {
		t.Error("the search of the tabs doesn't have the keyboard")
	}
}

// Files to upload are picked in the system's dialog.
func TestUpload(t *testing.T) {
	r := browse(t)
	p := five(r)[4]
	r.Sys.Files = []string{"/a", "/b"}
	r.Sys.Folder = "/dir"
	var got []string
	p.Options.Files("Upload", true, false, func(x []string) { got = x })
	r.Settle()
	if !slices.Equal(got, r.Sys.Files) {
		t.Errorf("got %q", got)
	}
	p.Options.Files("Upload", false, true, func(x []string) { got = x })
	r.Settle()
	if !slices.Equal(got, []string{"/dir"}) {
		t.Errorf("got %q", got)
	}
}

// The page is told of the sidebar's slide before it, to be laid out once.
func TestSidebarSlides(t *testing.T) {
	r := browse(t)
	five(r)
	p := r.Engine.Live()[len(r.Engine.Live())-1]
	for i, want := range []string{"slide 257", "slide -257", "slide 401", "slide -401"} {
		if i == 2 { // the user has it wider
			r.App.SidebarWidth.Set(400)
			r.Settle()
		}
		r.App.ToggleSidebar()
		r.Settle()
		var got []string
		for _, x := range r.Engine.Live() {
			for _, d := range x.Did {
				if strings.HasPrefix(d, "slide") {
					got = append(got, d)
				}
			}
		}
		if len(got) == 0 || got[len(got)-1] != want {
			t.Errorf("%v, wanted %q last (of %d pages, %v)", got, want, len(r.Engine.Live()), p.Did)
		}
	}
}
