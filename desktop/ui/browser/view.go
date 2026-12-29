package browser

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/wire"
)

// place is something of the pane that takes the keyboard.
type place int

const (
	nowhere   place = iota
	toPage          // the page, or the address of an empty tab
	toAddress       // the address, all of it marked
	toSearch        // the search of the tabs
)

func (s *tabs) focus(p place) { s.take.Set(p) }

// focus is the shell's, as the pane comes on screen; what brought it there
// may have asked for a place of it already.
func (b *browser) focus(agent string) {
	if s := b.of(agent); s.take.Peek() == nowhere {
		s.focus(toPage)
	}
}

func (b *browser) view(agent string) {
	a := b.a
	t := b.of(agent)
	b.views[agent]++
	ui.OnCleanup(func() {
		b.views[agent]--
		a.Post(b.update) // not from here: it changes what others show
	})
	on := func() bool {
		v := a.View.Get()
		return v.Kind == app.Agent && v.Agent == agent && a.Tabs(agent).Pane == app.Browser
	}
	ui.Watch(on, func(bool, bool) { b.update() })
	ui.Show(on, func() {
		a.Keys.EachPage(func(act keys.Action, mods ui.Modifiers, key ui.Key) { ui.Shortcut(mods, key, func() { t.do(act) }) })
	})
	ui.Watch(t.width.Get, func(w, was float32) {
		if was != 0 && w != was {
			t.save()
		}
	})
	was := b.a.Sidebar.Peek()
	ui.Watch(b.a.Sidebar.Get, func(on, _ bool) {
		if on == was { // it runs once as it's made
			return
		}
		was = on
		by := app.SidebarWidth + 1
		if on {
			by = -by
		}
		if x := t.shown.Peek(); x != nil && x.live.Peek() != nil {
			x.live.Peek().Slide(by)
		}
	})
	ui.Column().Style(kit.Fill).Children(func() {
		ui.DynamicOn(func() string { return b.ready.Get() }, func(why string) {
			if why != "" {
				b.missing(why, t)
				return
			}
			ui.Split(t.width, func() { t.main() }, func() { t.side() }).Second().Collapsed(t.hidden).Reset(usualWidth).Handle(8).
				Limits(ui.SplitLimits{FirstMin: 320, SecondMin: minWidth, SecondMax: maxWidth}).Style(kit.Fill)
		})
	})
}

// missing is the pane without an engine.
func (b *browser) missing(why string, t *tabs) {
	elsewhere := func() { // what was to be opened isn't lost
		ui.DynamicOn(func() string {
			if x := t.shown.Get(); x != nil {
				return x.at.Get().URL
			}
			return ""
		}, func(url string) {
			if url != "" {
				kit.Button(kit.Outline, kit.MD, icon.ExternalLink, "Open the page in your browser", func() { b.a.OpenLink(url) })
			}
		})
	}
	switch why {
	case noBrowser:
		kit.Empty("", "There's no browser here yet", "agentyard's browser isn't made for this kind of computer yet. Links open in your own browser.", elsewhere)
	case noEngine:
		b.installer(elsewhere)
	default:
		kit.Empty("", "The browser can't start", kit.Calm(cut(why, 500)), func() {
			kit.Button(kit.Outline, kit.MD, icon.RefreshCw, "Try again", b.update)
		}, elsewhere)
	}
}

// onDisk and toDownload are how large Chromium is, in megabytes.
var onDisk = map[string]string{"darwin": "350", "windows": "450", "linux": "450"}[runtime.GOOS]

func toDownload() string {
	switch {
	case runtime.GOOS == "windows":
		return "145"
	case runtime.GOOS == "linux" && runtime.GOARCH == "arm64":
		return "320"
	case runtime.GOOS == "linux":
		return "260"
	}
	return "105"
}

func (b *browser) installer(elsewhere func()) {
	kit.Scroll(func() {
		ui.Column().Style(s.MinHeight(s.Fill), kit.Wide, s.Align(s.Center), s.Justify(s.Center), s.Gap(16), s.Padding(24)).Children(func() {
			ui.Icon(icon.Globe).Style(kit.Square(40), kit.Muted)
			ui.Column().Style(s.Align(s.Center), s.Gap(8), s.MaxWidth(440)).Children(func() {
				ui.Text("Web pages beside your agent").Style(s.FontSize(16), s.FontWeight(s.Medium))
				ui.Text("The browser is Chromium, the open source part of Chrome. It isn't part of agentyard's own download: it's about "+toDownload()+" MB to download, and takes about "+onDisk+" MB on disk.").
					Style(s.FontSize(14), kit.Muted, s.LineHeight(1.6), s.TextAlign(s.Center))
				ui.Text("agentyard keeps it up to date by itself. You can choose its version in Machines.").Style(s.FontSize(14), kit.Muted, s.LineHeight(1.6), s.TextAlign(s.Center))
			})
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				kit.BusyButton(kit.Default, kit.MD, icon.Download, "Install", b.install.Busy, b.setUp)
				ui.Show(b.install.Busy, func() {
					kit.Button(kit.Outline, kit.MD, nil, "Cancel", func() {
						if b.cancel != nil {
							b.cancel()
						}
					})
				}, elsewhere)
			})
			ui.Show(b.install.Busy, func() {
				ui.Text(b.step).Role(ui.RoleStatus).Style(s.FontSize(13), kit.Muted, s.MaxWidth(440), s.TextAlign(s.Center))
			})
			kit.ErrorBox(b.install.Err.Get, 6)
		})
	})
}

// setUp installs the engine.
func (b *browser) setUp() {
	if b.install.Busy.Peek() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.step.Set("Starting…")
	b.install.Run(func() error {
		defer cancel()
		err := b.a.Engine().Install(ctx, func(step string) { b.a.Post(func() { b.step.Set(kit.Calm(cut(step, 300))) }) })
		if errors.Is(ctx.Err(), context.Canceled) && err != nil {
			return nil // the user did it
		}
		return err
	}, b.update)
}

// ---- the page

func (t *tabs) main() {
	b := t.b
	ui.Column().Style(kit.Fill).Children(func() {
		t.toolbar()
		ui.Column().Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Children(func() {
			type shows struct {
				t    *tab
				x    *page
				what string // "page", "start", "gone", "error"
			}
			ui.DynamicOn(func() shows {
				x := t.shown.Get()
				if x == nil {
					return shows{what: "start"}
				}
				at, live := x.at.Get(), x.live.Get()
				switch {
				case x.gone.Get() != "":
					return shows{x, nil, "gone"}
				case at.Error != "" && !at.Loading:
					return shows{x, live, "error"}
				case live != nil:
					return shows{x, live, "page"}
				case at.URL == "":
					return shows{x, nil, "start"}
				}
				return shows{x, nil, ""}
			}, func(at shows) {
				switch at.what {
				case "start":
					t.start()
				case "page":
					at.x.View()
				case "gone":
					t.sorry("This page stopped", at.t.gone.Get, "Load it again", at.t)
				case "error":
					t.sorry("This page didn't load", func() string { return at.t.at.Get().Error }, "Try again", at.t)
				}
			})
			ui.Show(t.finding, func() {
				live := func() *page {
					if x := t.shown.Peek(); x != nil {
						return x.live.Peek()
					}
					return nil
				}
				step := func(back bool) func() {
					return func() {
						if x := live(); x != nil && t.find.Peek() != "" {
							x.Find(t.find.Peek(), back)
						}
					}
				}
				b.a.FindBar(app.FindBar{Label: "Find on the page", Text: t.find, Again: t.again, Found: t.found.Get,
					Search: func(q string) {
						if x := live(); x != nil {
							x.Find(q, false)
						}
					},
					Next: step(false), Previous: step(true), Close: func() { t.stopFind(); t.focus(toPage) }})
			})
			app.LinkNote(s.Of(s.Bottom(8), s.Left(8)), t.link.Get)
		})
	})
}

// sorry stands where a page can't.
func (t *tabs) sorry(title string, why func() string, again string, x *tab) {
	kit.Scroll(func() {
		ui.Column().Style(s.MinHeight(s.Fill), kit.Wide, s.Align(s.Center), s.Justify(s.Center), s.Gap(16), s.Padding(24)).Children(func() {
			ui.Column().Style(s.Align(s.Center), s.Gap(8), s.MaxWidth(440)).Children(func() {
				ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
				ui.Text(why).Role(ui.RoleAlert).Style(s.FontSize(14), kit.Muted, s.LineHeight(1.6), s.TextAlign(s.Center)).Selectable()
				ui.Text(func() string { return cut(short(x.at.Get().URL), 200) }).Style(kit.Small, s.MaxWidth(440), s.TextAlign(s.Center))
			})
			ui.Row().Style(kit.Row, s.Gap(8), s.Wrap(true), s.Justify(s.Center)).Children(func() {
				kit.Button(kit.Default, kit.MD, icon.RotateCw, again, func() { t.reload(x, false); t.focus(toPage) })
				kit.Button(kit.Outline, kit.MD, icon.ExternalLink, "Open in your browser", func() { t.b.a.OpenLink(x.at.Peek().URL) })
			})
		})
	})
}

// start is an empty tab: what the agent serves is a click away.
func (t *tabs) start() {
	a := t.b.a
	ports := func() []wire.Port {
		var out []wire.Port
		for _, p := range a.Tabs(t.agent).State.Ports {
			if p.URL != "" && (p.Forward == nil || p.Forward.Error == "") {
				out = append(out, p)
			}
		}
		return out
	}
	kit.Scroll(func() {
		ui.Column().Style(s.MinHeight(s.Fill), kit.Wide, s.Align(s.Center), s.Justify(s.Center), s.Gap(20), s.Padding(24)).Children(func() {
			ui.Icon(icon.Globe).Style(kit.Square(32), s.TextColor(kit.Muted70))
			ui.Text("Type an address above, or what to search the web for.").Style(s.FontSize(14), kit.Muted, s.TextAlign(s.Center))
			ui.Show(func() bool { return len(ports()) > 0 }, func() {
				ui.Column().Role(ui.RoleGroup).Label("What the agent's programs serve").Style(kit.Wide, s.MaxWidth(360), s.Gap(6)).Children(func() {
					ui.Text("What the agent's programs serve").Style(kit.Small, s.Padding(0, 0, 2, 0))
					ui.For(ports, func(p wire.Port) string { return fmt.Sprint(p.URL, " ", p.Process, " ", p.Port) }, func(p wire.Port) {
						ui.ButtonBase().Label("Open "+short(p.URL)).OnClick(func() { t.goTo(p.URL) }).
							Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Height(36), s.Gap(8), s.Padding(0, 10), s.Radius(8), s.FontSize(13), s.BorderWidth(1), s.BorderColor(kit.Input), s.Hover(s.Background(kit.Accent))).Children(func() {
							ui.Icon(icon.Network).Style(kit.I14, kit.Muted)
							ui.Text(short(p.URL)).Style(kit.One, s.FontWeight(s.Medium))
							if p.Process != "" {
								ui.Text(p.Process).Style(kit.Small, kit.One)
							}
						})
					})
				})
			})
		})
	})
}

// ---- the toolbar

func (t *tabs) toolbar() {
	b := t.b
	key := b.a.Keys.PageLabel
	at := func() app.PageState {
		if x := t.shown.Get(); x != nil {
			return x.at.Get()
		}
		return app.PageState{}
	}
	none := func() bool { return at().URL == "" }
	ui.Row().Role(ui.RoleToolbar).Label("Browser").Style(kit.Row, kit.Wide, s.Height(40), s.NoShrink(true), s.Gap(2), s.Padding(0, 6), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		kit.IconButton(kit.SM, icon.ArrowLeft, "Back", key(keys.PageBack), func() { t.do(keys.PageBack) }).Disabled(func() bool { return !at().Back })
		kit.IconButton(kit.SM, icon.ArrowRight, "Forward", key(keys.PageForward), func() { t.do(keys.PageForward) }).Disabled(func() bool { return !at().Forward })
		ui.DynamicOn(func() bool { return at().Loading }, func(on bool) {
			if on {
				kit.IconButton(kit.SM, icon.X, "Stop loading", "", func() {
					if x := t.shown.Peek(); x != nil && x.live.Peek() != nil {
						x.live.Peek().Stop()
					}
				})
				return
			}
			kit.IconButton(kit.SM, icon.RotateCw, "Load the page again", key(keys.PageReload), func() { t.do(keys.PageReload) }).Disabled(none)
		})
		t.address()
		ui.DynamicOn(func() float64 {
			if x := t.shown.Get(); x != nil {
				return x.zoom.Get()
			}
			return 1
		}, func(z float64) {
			if z == 1 {
				return
			}
			what := fmt.Sprintf("%.0f%%", z*100)
			kit.Tip(ui.ButtonBase().Label("Size "+what+", back to the usual").OnClick(func() { t.do(keys.PageUsual) }).
				Style(kit.Row, s.Height(24), s.Padding(0, 6), s.Radius(8), s.FontSize(12), s.NoShrink(true), kit.Muted, s.Hover(s.Background(kit.Accent))).
				Children(func() { ui.Text(what) }), "Back to the usual size", key(keys.PageUsual))
		})
		ui.Show(func() bool { return len(b.downs.Get()) > 0 || t.downs.Get() }, func() { t.downloads() })
		kit.IconButton(kit.SM, icon.ExternalLink, "Open the page in your browser", "", func() { b.a.OpenLink(at().URL) }).Disabled(none)
		more := kit.IconButton(kit.SM, icon.MoreHorizontal, "More", "", func() {})
		more.Menu(kit.Menu(t.more))
		ui.Show(t.hidden, func() {
			n := func() string { return kit.Plural(len(t.all.Get()), "tab") }
			show := ui.ButtonBase().Label("Show the tabs").OnClick(func() { t.hide(false) }).
				Style(kit.Row, s.Height(28), s.Gap(4), s.Padding(0, 6), s.Radius(8), s.FontSize(12), s.NoShrink(true), kit.Muted, s.Hover(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
				ui.Text(func() string { return fmt.Sprint(len(t.all.Get())) })
				ui.Icon(icon.PanelRight).Style(kit.I16)
			})
			show.Tooltip(func() string { return "Show the tabs: " + n() })
		}, func() {
			kit.IconButton(kit.SM, icon.PanelRight, "Hide the tabs", "", func() { t.hide(true) })
		})
	})
}

// downloads is the button of a list with something in it.
func (t *tabs) downloads() {
	b := t.b
	el := ui.ButtonBase().Label("Downloads").HasPopup(ui.PopupDialog).OnClick(func() { t.downs.Set(!t.downs.Peek()) }).
		Style(kit.Row, s.Height(28), s.Gap(4), s.Padding(0, 6), s.Radius(8), s.FontSize(12), s.NoShrink(true), kit.Muted, s.Hover(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
		ui.Icon(icon.Download).Style(kit.I16)
		ui.Show(func() bool { return b.running() > 0 }, func() { ui.Text(func() string { return fmt.Sprint(b.running()) }) })
	})
	el.Tooltip(func() string {
		if n := b.running(); n > 0 {
			return kit.Plural(n, "download") + " under way"
		}
		return "Downloads"
	})
	kit.Popup(el, t.downs, 340, b.list)
}

// more is the toolbar's menu.
func (t *tabs) more() []kit.MenuItem {
	x := t.shown.Peek()
	none := x == nil || x.live.Peek() == nil
	item := func(text string, act keys.Action, off bool) kit.MenuItem {
		mods, key := t.b.a.Keys.OfPage(act)
		return kit.MenuItem{Text: text, Mods: mods, Key: key, Disabled: off, Run: func() { t.do(act) }}
	}
	return []kit.MenuItem{
		item("Find on the page…", keys.PageFind, none),
		{},
		item("Larger", keys.PageLarger, none), item("Smaller", keys.PageSmaller, none), item("Usual size", keys.PageUsual, none || x.zoom.Peek() == 1),
		{},
		{Text: "Copy the address", Disabled: x == nil || x.empty(), Run: func() { t.b.copy(x.at.Peek().URL) }},
		item("Load again with nothing kept", keys.PageReloadAll, x == nil || x.empty()),
		{},
		{Text: "Downloads", Run: func() { t.downs.Set(true) }},
		item("Developer tools", keys.PageTools, none),
	}
}

func (b *browser) copy(text string) {
	if w := b.a.Window(); w != nil {
		w.WriteClipboard(text)
	}
}

// address is the field with the page's address, until the user types in it.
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
		in := ui.TextInput(text)
		in.Label("Address or search").Placeholder("Address or search").Style(kit.Grow, s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(13), s.PlaceholderColor(s.Palette.TextMuted), s.Padding(0))
		back := func() { text.Set(ui.Untrack(shown)) }
		all := func() { in.SetTextSelection(0, len([]rune(text.Peek()))) }
		in.OnFocus(func(on bool) {
			if focused = on; !on {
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
			} else if to := address(typed); to != "" {
				t.goTo(to)
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape || k.Mods != 0 {
				return false
			}
			if text.Peek() == ui.Untrack(shown) {
				t.focus(toPage)
			} else {
				back()
				all()
			}
			return true
		})
		was := t.shown.Peek()
		ui.Watch(func() string { t.shown.Get(); return shown() }, func(now, _ string) {
			if x := t.shown.Peek(); x != was || !focused {
				was = x
				text.Set(now)
			}
		})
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

// menu is what a right click on a page offers.
func (x *page) menu(c app.PageClick) []kit.MenuItem {
	t := x.t
	s := t.s
	b := s.b
	var out []kit.MenuItem
	group := func(items ...kit.MenuItem) {
		if len(out) > 0 {
			out = append(out, kit.MenuItem{})
		}
		out = append(out, items...)
	}
	beside := func(url string, show bool) func() {
		return func() {
			n := s.newTab(app.PageState{URL: url}, t.folder.Peek())
			s.insert(n, t)
			if show {
				s.choose(n)
			} else {
				s.save()
			}
		}
	}
	if web(c.Link) {
		group(kit.MenuItem{Text: "Open the link in a new tab", Run: beside(c.Link, true)},
			kit.MenuItem{Text: "Add the link to the tabs", Run: beside(c.Link, false)},
			kit.MenuItem{Text: "Open the link in your browser", Run: func() { b.a.OpenLink(c.Link) }},
			kit.MenuItem{Text: "Copy the link", Run: func() { b.copy(c.Link) }})
	} else if c.Link != "" {
		group(kit.MenuItem{Text: "Copy the link", Run: func() { b.copy(c.Link) }})
	}
	if web(c.Image) {
		group(kit.MenuItem{Text: "Open the picture in a new tab", Run: beside(c.Image, true)}, kit.MenuItem{Text: "Copy the picture's address", Run: func() { b.copy(c.Image) }})
	}
	edit := func(text string, what app.PageEdit, can bool) kit.MenuItem {
		return kit.MenuItem{Text: text, Disabled: !can, Run: func() {
			if !x.over {
				x.Edit(what)
			}
		}}
	}
	if c.Editable {
		group(edit("Undo", app.Undo, c.CanUndo), edit("Redo", app.Redo, c.CanRedo), kit.MenuItem{},
			edit("Cut", app.Cut, c.CanCut), edit("Copy", app.Copy, c.CanCopy), edit("Paste", app.Paste, c.CanPaste), edit("Paste without its look", app.PastePlain, c.CanPaste), edit("Select all", app.SelectAll, true))
	} else if c.Selection != "" {
		group(edit("Copy", app.Copy, true))
	}
	if q := strings.Join(strings.Fields(c.Selection), " "); q != "" {
		group(kit.MenuItem{Text: "Search the web for “" + cut(kit.Calm(q), 30) + "”", Run: beside(search(cut(q, 1000)), true)})
	}
	if len(out) == 0 {
		at := t.at.Peek()
		group(kit.MenuItem{Text: "Back", Disabled: !at.Back, Run: func() { s.do(keys.PageBack) }}, kit.MenuItem{Text: "Forward", Disabled: !at.Forward, Run: func() { s.do(keys.PageForward) }},
			kit.MenuItem{Text: "Load again", Run: func() { s.do(keys.PageReload) }})
		group(kit.MenuItem{Text: "Copy the address", Run: func() { b.copy(at.URL) }}, kit.MenuItem{Text: "Select all", Run: edit("", app.SelectAll, true).Run})
	}
	group(kit.MenuItem{Text: "Developer tools", Run: func() { s.do(keys.PageTools) }})
	return out
}
