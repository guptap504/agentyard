package browser

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// address is the field with the page's address, until the user types in it.
// What's typed goes on with the rest of an address of the history, marked so
// that typing goes over it, and a list has more of them. With nothing there
// that fits, it's a field alone.
func (t *tabs) address() {
	text := ui.NewSignal("")
	focused := false
	shown := func() string {
		if x := t.shown.Get(); x != nil {
			return x.at.Get().URL
		}
		return ""
	}
	at := func() app.PageState {
		if x := t.shown.Get(); x != nil {
			return x.at.Get()
		}
		return app.PageState{}
	}
	ui.Row().Style(kit.Row, kit.Grow, s.Height(28), s.Gap(6), s.Margin(0, 4), s.Padding(0, 8), s.Radius(8), s.Background(kit.AccentHalf), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.FocusWithin(s.BorderColor(kit.InputRing))).Children(func() {
		ui.DynamicOn(func() string {
			switch x := at(); {
			case x.URL == "" || x.Error != "":
				return ""
			case x.Secure:
				return "lock"
			case open(x.URL):
				return "open"
			}
			return ""
		}, func(what string) {
			switch what {
			case "lock":
				ui.Icon(icon.Lock).Style(kit.I12, kit.Muted).Tooltip("Encrypted on its way, and from the site it says it is")
			case "open":
				ui.Icon(icon.TriangleAlert).Style(kit.I12, s.TextColor(kit.Amber)).Tooltip("Not encrypted: others on the way can read this page and what you type in it")
			default:
				ui.Icon(icon.Globe).Style(kit.I12, kit.Muted)
			}
		})
		cb := ui.ComboboxBase(text)
		in := cb.Input
		in.Label("Address or search").Placeholder("Address or search").Style(kit.BareInput, s.FontSize(13))
		in.AutoComplete(ui.AutoCompleteBoth)
		g := &guess{t: t, cb: cb, text: text, typed: ui.NewSignal(""), on: ui.NewSignal(completion{}), all: ui.NewSignal(false)}
		in.OnClick(func() {}) // a click only puts the cursor somewhere
		back := func() { g.put(ui.Untrack(shown)) }
		all := func() { in.SetTextSelection(0, len([]rune(text.Peek()))) }
		in.OnFocus(func(on bool) {
			if focused = on; !on {
				cb.Close()
				t.b.a.Post(func() { // not while the focus moves
					if !focused {
						back()
					}
				})
				return
			}
			kit.NextFrame(func() { // after the click that did it, which would put the cursor somewhere
				if focused && in.Valid() {
					all()
				}
			})
		})
		in.OnSubmit(func() {
			typed := strings.TrimSpace(text.Peek())
			x := t.shown.Peek()
			if x != nil && typed == x.at.Peek().URL {
				t.reload(x, false)
				t.focus(toPage)
			} else {
				g.enter(typed)
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			g.erased = k.Mods&^ui.Shift != 0 || k.Key == ui.KeyBackspace || k.Key == ui.KeyDelete
			switch {
			case k.Key == ui.KeyDelete && k.Mods == ui.Shift:
				return g.forget()
			case k.Mods != 0:
			case k.Key == ui.KeyTab:
				return g.take()
			case k.Key == ui.KeyDown || k.Key == ui.KeyUp: // with the list closed
				g.all.Set(true)
			case k.Key == ui.KeyEscape:
				if text.Peek() == ui.Untrack(shown) {
					t.focus(toPage)
				} else {
					back()
					kit.NextFrame(func() { // with the text there
						if focused && in.Valid() {
							all()
						}
					})
				}
				return true
			}
			return false
		})
		was := t.shown.Peek()
		ui.Watch(func() string { t.shown.Get(); return shown() }, func(now, _ string) {
			if x := t.shown.Peek(); x != was || !focused {
				was = x
				g.put(now)
			}
		})
		g.follow()
		cb.Popup(g.list, ui.Placement{Offset: 8})
		ui.DynamicOn(t.take.Get, func(p place) {
			if p == nowhere || p == toSearch {
				return
			}
			done := func(ok bool) bool {
				if ok {
					t.take.Set(nowhere)
				}
				return ok
			}
			t.b.a.TakeFocus(func() bool { return in.Valid() && t.take.Peek() == p }, func() bool {
				if t.b.onScreen() != t {
					return done(true)
				}
				x := t.shown.Peek()
				if p == toPage && x != nil && !(x.empty() && x.live.Peek() == nil) {
					if live := x.live.Peek(); live != nil && x.at.Peek().Error == "" {
						live.Focus()
					}
					return done(true)
				}
				in.Focus()
				all()
				return done(true)
			})
		})
	})
}

// guess is what the address field makes of what's typed.
type guess struct {
	t      *tabs
	cb     *ui.ComboboxParts
	text   *ui.Signal[string]     // all that's in the field
	typed  *ui.Signal[string]     // what the user typed of it
	on     *ui.Signal[completion] // how it goes on
	all    *ui.Signal[bool]       // the arrows asked for the list: it has the pages of most use
	erased bool                   // the last key took something away
	taken  completion             // a whole address, that Tab took
}

// put has the field be a text that nobody typed.
func (g *guess) put(text string) {
	g.text.Set(text)
	g.cb.Close()
	g.typed.Set(text)
	g.on.Set(completion{})
	g.all.Set(false)
	g.taken = completion{}
}

// follow completes what the user types: at its end, and never what they took
// away or pasted.
func (g *guess) follow() {
	ui.Watch(g.text.Get, func(now, _ string) {
		was, on := g.typed.Peek(), g.on.Peek()
		if now == was+on.rest || !ui.Untrack(g.cb.Filtering) {
			return
		}
		erased := g.erased
		g.erased = false
		g.typed.Set(now)
		g.on.Set(completion{})
		g.all.Set(false)
		n := len([]rune(now))
		if a, b := g.cb.Input.TextSelection(); erased || a != n || b != n || len(now) > maxVisited || strings.HasPrefix(was, now) && len(now) > 1 {
			return
		}
		next := g.t.past().complete(now)
		if next.rest == "" {
			return
		}
		g.on.Set(next)
		g.cb.Input.ReplaceText(n, n, next.rest)
		g.cb.Input.SetTextSelection(n, n+len([]rune(next.rest)))
	})
	// Esc closes the list first, and takes back what nobody typed.
	ui.Watch(g.cb.Open, func(on, _ bool) {
		if !on && g.adds() {
			g.put(g.typed.Peek())
		}
	})
}

// adds says that the field ends with what nobody typed, still marked. Someone
// who typed all of it changed nothing.
func (g *guess) adds() bool {
	typed, rest := g.typed.Peek(), g.on.Peek().rest
	a, b := g.cb.Input.TextSelection()
	n := len([]rune(typed))
	return rest != "" && g.text.Peek() == typed+rest && a == n && b == n+len([]rune(rest))
}

// enter goes to what's typed.
func (g *guess) enter(typed string) {
	switch to := address(typed); {
	case typed != "" && typed == g.taken.rest:
		g.visit(g.taken.to)
	case to != "":
		g.visit(to)
	}
}

func (g *guess) visit(to string) {
	g.on.Set(completion{})
	g.t.goTo(to)
	if x := g.t.shown.Peek(); x != nil {
		x.typed = !searches(to)
	}
}

// take has the field be the row that Enter would take, to go on typing.
func (g *guess) take() bool {
	to, ok := "", false
	ui.Untrack(func() bool { to, ok = g.cb.Highlighted(); return ok })
	if !ok || !ui.Untrack(g.cb.Open) {
		return false
	}
	text := to
	if on := g.on.Peek(); on.rest != "" && on.to == to {
		text = g.text.Peek()
	} else if to == address(g.typed.Peek()) {
		text = g.typed.Peek()
	}
	g.cb.Input.ReplaceText(0, math.MaxInt, text)
	g.put(text)
	g.taken = completion{text, to}
	n := len([]rune(text))
	g.cb.Input.SetTextSelection(n, n)
	return true
}

// forget takes the row that the keys are on out of the history.
func (g *guess) forget() bool {
	to, ok := "", false
	ui.Untrack(func() bool { to, ok = g.cb.Highlighted(); return ok })
	if !ok || !ui.Untrack(g.cb.Open) || g.t.past().pages[to] == nil {
		return false
	}
	g.drop(to)
	return true
}

func (g *guess) drop(to string) {
	h := g.t.past()
	h.remove(to)
	if on := g.on.Peek(); on.rest != "" && h.complete(g.typed.Peek()) != on {
		if !g.adds() { // it's typed whole
			g.typed.Set(g.text.Peek())
		}
		g.on.Set(completion{})
		g.text.Set(g.typed.Peek())
	}
	g.cb.Suggest()
}

// row is one of the list.
type guessed struct {
	to, title, addr string
	icon            string // "page", "site" or "search"
	kept            bool   // it's in the history, and can be taken out
}

// rows are what Enter goes to with what's typed, and the pages of the history
// that have it in them; none without such a page.
func (g *guess) rows() []guessed {
	h := g.t.past()
	h.changed.Get()
	typed, on := g.typed.Get(), g.on.Get()
	page := func(v *visited) guessed {
		x := guessed{v.URL, title(app.PageState{Title: v.Title, URL: v.URL}), cut(short(v.URL), 300), "page", true}
		if x.title == x.addr || v.Title == v.URL {
			x.title, x.addr = x.addr, ""
		}
		return x
	}
	if g.all.Get() || !g.cb.Filtering() {
		if !g.all.Get() {
			return nil
		}
		typed = ""
	}
	if typed != "" && strings.TrimSpace(typed) == "" || len(typed) > maxVisited {
		return nil
	}
	found := h.find(typed)
	var out []guessed
	first := on.to
	if typed != "" {
		if len(found) == 0 && first == "" {
			return nil
		}
		if first == "" {
			first = address(typed)
		}
		switch v := h.pages[first]; {
		case v != nil:
			out = append(out, page(v))
		case searches(first):
			out = append(out, guessed{first, "Search the web for “" + cut(kit.Calm(strings.TrimSpace(typed)), 60) + "”", "", "search", false})
		default:
			out = append(out, guessed{first, cut(short(first), 300), "", "site", false})
		}
	}
	for _, v := range found {
		if len(out) == maxSuggests {
			break
		}
		if v.URL != first && v.URL != first+"/" {
			out = append(out, page(v))
		}
	}
	return out
}

func (g *guess) list(panel ui.Element) {
	panel.Label("Suggestions").Style(kit.Suggestions, s.Width(480))
	ui.For(g.rows, func(r guessed) string { return r.icon + "\x1f" + r.to + "\x1f" + r.title }, func(r guessed) {
		name := r.title
		if r.addr != "" {
			name += ", " + r.addr
		}
		g.cb.Item(r.to).Label(name).Group().OnClick(func() { g.visit(r.to) }).
			Style(kit.Row, kit.Wide, s.Height(32), s.NoShrink(true), s.Gap(8), s.Padding(0, 6, 0, 8), s.Radius(6), s.FontSize(13), s.Checked(s.Background(kit.Accent))).Children(func() {
			ui.Icon(map[string]*ui.SVG{"page": icon.Clock, "site": icon.Globe, "search": icon.Search}[r.icon]).Style(kit.I14, kit.Muted)
			ui.Text(r.title).Style(kit.One, s.MaxWidth(s.Percent(65)))
			ui.Text(r.addr).Style(kit.Grow, kit.One, kit.Small)
			if r.kept {
				kit.Tip(ui.ButtonBase().Label("Forget "+cut(name, 80)).KeepFocus().TabStop(false).OnClick(func() { g.drop(r.to) }).
					Style(kit.Row, s.Justify(s.Center), s.Size(22, 22), s.NoShrink(true), s.Radius(6), kit.Muted, s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint), s.TextColor(s.Palette.Text))).
					Children(func() { ui.Icon(icon.X).Style(kit.I12) }), "Take it out of the history", "Shift+Delete")
			}
		})
	})
}

// forget clears the history, after asking.
func (s *tabs) forget() {
	whose := "in every agent's browser"
	if a := s.b.a; a.BrowserProfile(s.agent) != "" {
		whose = "in " + s.agent + "'s browser, which has a profile of its own,"
	} else if len(a.BrowserProfiles()) > 0 {
		whose = "in the agents' browsers, but for those with a profile of their own,"
	}
	s.b.a.Confirm(app.Confirm{Title: "Clear the browser's history?", Body: "The addresses you visited " + whose + " are no longer suggested as you type. Tabs, cookies and sign-ins stay, and so does Chromium's own record of pages, which agentyard never shows.",
		Action: "Clear", Danger: true, Run: s.past().clear})
}
