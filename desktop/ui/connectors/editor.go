package connectors

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

const (
	guide     = "https://github.com/guptap504/agentyard/blob/main/docs/connectors.md"
	sidePref  = "connector-side"
	sideWidth = 400
	// scripts is what these files are called where files are named by their
	// agent (App.Unsaved, recovery): no agent's name has a space.
	scripts = "connector scripts"
	// checkAfter is how long the user stopped typing for a text to be read.
	checkAfter = 250 * time.Millisecond
)

// draft is a plugin's script in the editor, and how trying it went. It's checked as
// it's typed; only saving gives it to agents.
type draft struct {
	v    *view
	name string

	st      *editor.State // nil until it's read
	ready   *ui.Signal[bool]
	loading *app.Call
	file    *ui.Signal[core.ConnectorText] // as it's saved
	theirs  *ui.Signal[*string]            // it was changed elsewhere, under changes of the user's
	save    *app.Call
	copy    *recovery.Draft

	edits   int
	checked *ui.Signal[core.CheckedConnector]
	trouble *ui.Signal[string] // why it couldn't be checked

	tab   *ui.Signal[int]
	tool  *ui.Signal[string]
	as    *ui.Signal[string]            // the ID of the connector whose sign-in it's tried with
	input map[string]*ui.Signal[string] // by tool and name; they stay as the script changes
	try   *app.Call
	tried *ui.Signal[*core.ConnectorTried]
	el    ui.Element
}

// edit puts one in the editor.
func (v *view) edit(name string) {
	v.a.Show(app.View{Kind: app.Connectors})
	v.editing.Set(name)
}

func (v *view) draft(name string) *draft {
	d := v.drafts[name]
	if d == nil {
		d = &draft{v: v, name: name, ready: ui.NewSignal(false), loading: v.a.NewCall(), file: ui.NewSignal(core.ConnectorText{}), theirs: ui.NewSignal[*string](nil), save: v.a.NewCall(), copy: v.a.Recovery.Draft(),
			checked: ui.NewSignalFunc(core.CheckedConnector{}, nil), trouble: ui.NewSignal(""), tab: ui.NewSignal(0), tool: ui.NewSignal(""), as: ui.NewSignal(""), input: map[string]*ui.Signal[string]{}, try: v.a.NewCall(), tried: ui.NewSignal[*core.ConnectorTried](nil)}
		v.drafts[name] = d
	}
	return d
}

// forget drops what isn't saved, and the editor if it shows that.
func (v *view) forget(name string) {
	if d := v.drafts[name]; d != nil {
		d.copy.Drop()
		delete(v.drafts, name)
	}
	v.unsaved.Delete(name)
	if v.editing.Peek() == name {
		v.editing.Set("")
	}
}

func (v *view) unsavedFiles() map[string][]string {
	var out []string
	for _, name := range v.unsaved.PeekKeys() {
		out = append(out, name+".lua")
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return map[string][]string{scripts: out}
}

func (v *view) quit(ending bool) {
	for _, d := range v.drafts {
		if ending {
			d.copy.Flush()
		} else {
			d.copy.Drop()
		}
	}
}

// current is the draft on screen, or nil.
func (v *view) current() *draft {
	if v.a.View.Peek().Kind != app.Connectors {
		return nil
	}
	return v.drafts[v.editing.Peek()]
}

func (v *view) keys() map[keys.Action]func() bool {
	back := func() bool {
		if v.current() == nil {
			return false
		}
		v.editing.Set("")
		return true
	}
	return map[keys.Action]func() bool{
		keys.Back: back, keys.CloseWindow: back,
		keys.Find: func() bool {
			d := v.current()
			if d == nil || d.st == nil {
				return false
			}
			d.st.Run(editor.FindReplace)
			return true
		},
	}
}

func (d *draft) text() string {
	var b strings.Builder
	_, _ = d.st.Buffer.Snapshot().WriteTo(&b)
	return b.String()
}

// load reads the script, once.
func (d *draft) load() {
	if d.st != nil || d.loading.Busy.Peek() {
		return
	}
	var t core.ConnectorText
	d.loading.Run(func() (err error) { t, err = d.v.a.Core.ConnectorText(d.name); return err }, func() {
		_, lang := code.LanguageOf("a.lua", t.Source)
		b := editor.NewBuffer(t.Source)
		b.SetLanguage(lang)
		d.st = code.Look(&editor.State{Buffer: b, Bindings: code.Bindings(d.v.a.Keys), ChangeColumn: true, Label: d.name + ".lua", OnInput: func(ev editor.InputEvent) bool {
			if ev.Kind == editor.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyS {
				d.write()
				return true
			}
			if ev.Kind == editor.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyEnter {
				d.run()
				return true
			}
			return false
		}}, d.v.a.Dark.Peek())
		d.st.Font = code.FontAt(d.v.a.TermSize.Peek())
		code.IndentOf(b).Set(d.st)
		d.file.Set(t)
		b.OnEdit(func(editor.Snapshot, editor.Snapshot, []editor.Change) { d.edited() })
		d.marks()
		d.check()
		d.ready.Set(true)
	})
}

// marks shows characters that hide: a script may be somebody else's.
func (d *draft) marks() {
	rs, _ := code.Marks(d.st.Buffer.Snapshot())
	d.st.SetReplacements(rs)
}

func (d *draft) edited() {
	d.follow()
	d.marks()
	d.edits++
	n := d.edits
	time.AfterFunc(checkAfter, func() {
		d.v.a.Post(func() {
			if n == d.edits {
				d.check()
			}
		})
	})
}

// follow notes whether the text is what's saved.
func (d *draft) follow() {
	text, saved := d.text(), d.file.Peek().Source
	if text == saved {
		d.v.unsaved.Delete(d.name)
		d.theirs.Set(nil)
		d.copy.Drop()
		return
	}
	d.v.unsaved.Add(d.name)
	d.copy.Put(func() recovery.Copy {
		return recovery.Copy{Agent: scripts, Path: d.name + ".lua", Base: recovery.Hash(saved), Text: []byte(text)}
	})
}

// who is the connector to try it with: the chosen one, else the first. It
// follows both.
func (d *draft) who() string {
	users := d.v.users(d.name)
	if as := d.as.Get(); slices.ContainsFunc(users, func(x core.Connector) bool { return x.ID == as }) {
		return as
	}
	if len(users) > 0 {
		return users[0].ID
	}
	return ""
}

// check reads the text as it is now: what it declares, or its mistake, which
// is underlined.
func (d *draft) check() {
	at, text := d.st.Buffer.Version(), d.text()
	as := ui.Untrack(d.who)
	app.Go(d.v.a, func() (core.CheckedConnector, error) { return d.v.a.Core.CheckConnector(d.name, as, text) }, func(c core.CheckedConnector, err error) {
		if at != d.st.Buffer.Version() {
			return // it was edited since: another check comes
		}
		if err != nil {
			d.trouble.Set(err.Error())
			return
		}
		d.trouble.Set("")
		var ds []editor.Diagnostic
		if p := c.Problem; p != nil && p.Line > 0 {
			start, end := span(d.st.Buffer, p.Line-1, p.Col-1)
			ds = append(ds, editor.Diagnostic{Start: start, End: end, Severity: editor.SeverityError, Message: kit.Visible(p.Text)})
		}
		d.st.SetDiagnostics(at, ds)
		d.st.Refresh()
		if c.Script == nil {
			c.Script = d.checked.Peek().Script // what it had stays to be tried once it's right
		} else if !slices.ContainsFunc(c.Script.Tools, func(t lua.Tool) bool { return t.Name == d.tool.Peek() }) {
			d.tool.Set(c.Script.Tools[0].Name)
		}
		d.checked.Set(c)
	})
}

// span is what to underline for a mistake: the rest of its line, from the
// column if that's known.
func span(b *editor.Buffer, line, col int) (start, end int) {
	line = min(max(line, 0), b.LineCount()-1)
	text := b.Line(line)
	if col < 0 || col >= len(strings.TrimRight(text, " \t")) {
		col = len(text) - len(strings.TrimLeft(text, " \t"))
	}
	for col > 0 && col < len(text) && !utf8.RuneStart(text[col]) {
		col--
	}
	start = b.Offset(editor.Pos{Line: line, Col: col})
	return start, start + len(strings.TrimRight(text[min(col, len(text)):], " \t"))
}

// goTo shows a line, from 1.
func (d *draft) goTo(line int) {
	d.st.GoTo(editor.Pos{Line: min(line, d.st.Buffer.LineCount()) - 1})
	if d.el.Valid() {
		d.el.Focus()
	}
}

func (d *draft) write() {
	if d.save.Busy.Peek() {
		return
	}
	text := d.text()
	var t core.ConnectorText
	d.save.Run(func() (err error) { t, err = d.v.a.Core.SaveConnector(d.name, text); return err }, func() {
		d.file.Set(t)
		d.theirs.Set(nil)
		d.follow()
		d.v.all.Reload()
	})
}

// found is the script as it is after a change that isn't this editor's.
func (d *draft) found(t core.ConnectorText) {
	if d.st == nil || d.save.Busy.Peek() || t.Source == d.file.Peek().Source {
		return
	}
	mine := d.v.unsaved.PeekHas(d.name)
	d.v.all.Reload()
	if !mine {
		d.file.Set(t)
		d.put(t.Source)
		return
	}
	d.file.Set(t)
	d.follow()
	if d.v.unsaved.PeekHas(d.name) {
		d.theirs.Set(&t.Source)
	}
}

// put makes the text another one, changing as little as it can: the caret
// and what's on screen stay.
func (d *draft) put(text string) {
	b := d.st.Buffer
	from, to := b.String(), editor.NewBuffer(text).String()
	head := 0
	for head < len(from) && head < len(to) && from[head] == to[head] {
		head++
	}
	for head > 0 && (head < len(from) && !utf8.RuneStart(from[head]) || head < len(to) && !utf8.RuneStart(to[head])) {
		head--
	}
	tail := 0
	for tail < len(from)-head && tail < len(to)-head && from[len(from)-1-tail] == to[len(to)-1-tail] {
		tail++
	}
	for tail > 0 && !utf8.RuneStart(to[len(to)-tail]) {
		tail--
	}
	b.EndGroup()
	b.Edit(editor.Edit{Start: head, End: len(from) - tail, Text: to[head : len(to)-tail]})
	if d.text() != text { // the line endings are others
		b.Reset(text)
	}
	d.edited()
}

// ---- its header and the view

func (v *view) editHeader(name string) {
	d := v.draft(name)
	kit.IconButton(kit.SM, icon.ArrowLeft, "All connectors", v.a.Keys.Label(keys.CloseWindow), func() { v.editing.Set("") })
	ui.Text(name+".lua").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), kit.One)
	ui.Show(func() bool { return v.unsaved.Has(name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
	ui.Text(func() string {
		var l []string
		for _, x := range v.users(name) {
			l = append(l, x.Called)
		}
		switch len(l) {
		case 0:
			return "it has no account"
		case 1:
			return "account: " + l[0]
		}
		return "accounts: " + names(l)
	}).Style(kit.One, kit.Grow, kit.Small).TooltipTruncated()
	kit.IconButton(kit.SM, icon.MoreHorizontal, "More", "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
		f := d.file.Peek()
		out := []kit.MenuItem{
			{Text: "How to write one", Run: func() { v.a.OpenLink(guide) }},
			{Text: "Show the file in its folder", Disabled: f.Path == "", Run: func() { v.a.Act("Showing the file", func() error { return v.a.Sys.Reveal(f.Path) }) }},
			{Text: "Sign-in and agents", Run: func() { v.show(ui.Untrack(d.who)); v.editing.Set("") }},
		}
		if v.unsaved.PeekHas(name) {
			out = append(out, kit.MenuItem{Text: "Undo what isn't saved", Run: func() { d.put(f.Source) }})
		}
		out = append(out, kit.MenuItem{Text: "Share it: how to", Run: func() { v.a.OpenLink(lua.PluginsRepo + "#readme") }}, kit.MenuItem{})
		x := v.peekPlugin(name)
		if x.Changed {
			out = append(out, kit.MenuItem{Text: "Go back to the shared version…", Danger: true, Run: func() { v.goBack(x) }})
		}
		return append(out, kit.MenuItem{Text: "Remove the connector…", Danger: true, Run: func() { v.removePlugin(x) }})
	}))
	kit.Tip(kit.BusyButton(kit.Default, kit.SM, nil, "Save", d.save.Busy, d.write).Disabled(func() bool { return d.save.Busy.Get() || !d.ready.Get() || !v.unsaved.Has(name) }), "Save: agents use it at once", saveKey(v.a.Keys))
}

func saveKey(m keys.Map) string {
	if m.Mac {
		return "⌘S"
	}
	return "Ctrl+S"
}

func runKey(m keys.Map) string {
	if m.Mac {
		return "⌘⏎"
	}
	return "Ctrl+Enter"
}

func (v *view) editor(name string) {
	d := v.draft(name)
	d.v.a.Post(d.load)
	// The file is followed while it's on screen: the user may write it in
	// another editor, or have an agent do it.
	ui.Watch(func() bool { return v.onScreen() && d.ready.Get() }, func(on, _ bool) {
		if on {
			ui.OnCleanup(v.a.Core.FollowConnector(name, func(t core.ConnectorText) { v.a.Post(func() { d.found(t) }) }))
		}
	})
	ui.Watch(v.a.Dark.Get, func(dark, _ bool) {
		if d.st != nil {
			d.st.Theme = code.Theme(dark)
			d.st.Refresh()
		}
	})
	ui.Watch(v.a.TermSize.Get, func(n, _ float32) {
		if d.st != nil {
			d.st.Font = code.FontAt(n)
			d.st.Refresh()
		}
	})
	ui.Watch(v.side.Get, func(w, was float32) {
		if was != 0 && w != was {
			core.SetPref(v.a.Core, sidePref, w)
		}
	})
	ui.DynamicOn(d.ready.Get, func(ready bool) {
		if !ready {
			ui.Column().Style(kit.Fill, s.Padding(24), s.Gap(12)).Children(func() {
				kit.ErrorBox(d.loading.Err.Get)
				ui.Show(d.loading.Busy.Get, func() { kit.Spinner(18) })
				ui.Show(func() bool { return d.loading.Err.Get() != "" }, func() {
					kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Try again", d.load)
				})
			})
			return
		}
		ui.Split(v.side, d.textSide, d.sidePanel).Second().Reset(sideWidth).Handle(8).Limits(ui.SplitLimits{FirstMin: 230, SecondMin: 240, SecondMax: 760}).Style(kit.Fill)
	})
}

func (d *draft) textSide() {
	v := d.v
	ui.Column().Style(kit.Fill).Children(func() {
		type strip struct{ plugin, changed, theirs bool }
		ui.DynamicOn(func() strip { f := d.file.Get(); return strip{f.Plugin, f.Changed, d.theirs.Get() != nil} }, func(x strip) {
			switch {
			case x.theirs:
				kit.Strip(kit.Warn, func() {
					ui.Text("The file was changed outside this editor, and you have changes here too.").Style(kit.Grow)
					kit.Button(kit.Outline, kit.XS, nil, "Take the file's", func() {
						if t := d.theirs.Peek(); t != nil {
							d.put(*t)
						}
					})
					kit.Button(kit.Outline, kit.XS, nil, "Keep mine", func() { d.theirs.Set(nil) })
				})
			case x.plugin && !x.changed:
				kit.Strip(kit.Info, func() {
					ui.Text("This is the shared version. Saving a change makes it your version; you can go back at any time.").Style(kit.Grow)
				})
			case x.changed:
				kit.Strip(kit.Info, func() {
					ui.Text("This is your version of it. Updates of the shared one don't reach it.").Style(kit.Grow)
					kit.Button(kit.Outline, kit.XS, nil, "Go back…", func() { v.goBack(v.peekPlugin(d.name)) })
				})
			}
		})
		d.el = editor.View(d.st).Style(kit.Grow, kit.Wide, s.MinHeight(0))
		el := d.el
		ui.OnCleanup(func() {
			if d.el == el {
				d.el = ui.Element{} // it would keep the window, once closed
			}
		})
		d.el.Focus()
		// What's wrong with it, or that nothing is.
		foot := ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.MinHeight(32), s.Gap(8), s.Padding(6, 12), s.FontSize(12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline)).Children(func() {
			ui.Dynamic(func() {
				p, trouble := d.checked.Get().Problem, d.trouble.Get()
				if e := d.save.Err.Get(); e != "" {
					trouble = "It wasn't saved: " + e
				}
				switch {
				case trouble != "":
					ui.Icon(icon.AlertCircle).Style(kit.I14, s.TextColor(kit.Red))
					ui.Text(trouble).Role(ui.RoleStatus).Style(kit.Grow, s.MaxLines(3), s.TextColor(kit.Red)).TooltipTruncated()
				case p != nil:
					ui.Icon(icon.AlertCircle).Style(kit.I14, s.TextColor(kit.Red))
					ui.Text(where1(p)+kit.Visible(p.Text)).Role(ui.RoleStatus).Style(kit.Grow, s.MaxLines(3), s.TextColor(kit.Red)).TooltipTruncated()
					if p.Line > 0 {
						kit.Button(kit.Ghost, kit.XS, nil, "Go there", func() { d.goTo(p.Line) })
					}
				default:
					ui.Icon(icon.Check).Style(kit.I14, s.TextColor(kit.Green))
					ui.Text("No mistakes found").Role(ui.RoleStatus).Style(kit.Muted)
				}
			})
		})
		kit.Foot(foot, v.onScreen)
	})
}

func where1(p *core.ConnectorProblem) string {
	if p.Line == 0 {
		return ""
	}
	return "Line " + strconv.Itoa(p.Line) + ": "
}

// ---- trying it

func (d *draft) current() (lua.Tool, bool) {
	c := d.checked.Get().Script
	if c == nil {
		return lua.Tool{}, false
	}
	return c.Tool(d.tool.Get())
}

func (d *draft) field(tool, name string) *ui.Signal[string] {
	k := tool + "/" + name
	if d.input[k] == nil {
		d.input[k] = ui.NewSignal("")
	}
	return d.input[k]
}

// given is the input as the tool takes it. What's left empty isn't given.
func (d *draft) given(t lua.Tool) (map[string]any, error) {
	in := map[string]any{}
	for _, p := range t.Input {
		text := d.field(t.Name, p.Name).Peek()
		if strings.TrimSpace(text) == "" {
			continue
		}
		switch p.Type {
		case "integer", "number":
			n := json.Number(strings.TrimSpace(text))
			if _, err := n.Float64(); err != nil {
				return nil, errors.New(p.Name + " must be a number")
			}
			in[p.Name] = n
		case "boolean":
			in[p.Name] = text == "true"
		case "json":
			var x any
			if json.Unmarshal([]byte(text), &x) != nil {
				return nil, errors.New(p.Name + ` must be JSON, such as {"a": 1} or "a text"`)
			}
			in[p.Name] = x
		case "list":
			var l []string
			for line := range strings.Lines(text) {
				if line = strings.TrimSpace(line); line != "" {
					l = append(l, line)
				}
			}
			in[p.Name] = l
		default:
			in[p.Name] = text
		}
	}
	return in, nil
}

// run tries the tool with the text as it's now, saved or not.
func (d *draft) run() {
	c := d.checked.Peek()
	if c.Script == nil || c.Problem != nil {
		return
	}
	t, ok := c.Script.Tool(d.tool.Peek())
	if !ok || d.try.Busy.Peek() {
		return
	}
	text := d.text()
	as := ui.Untrack(d.who)
	in, err := d.given(t)
	var got *core.ConnectorTried
	d.tried.Set(nil)
	d.try.Run(func() error {
		if err != nil {
			return err
		}
		var err error
		got, err = d.v.a.Core.TryConnector(d.name, as, text, t.Name, in)
		return err
	}, func() { d.tried.Set(got) })
}

// sidePanel is what the script comes to: its tools, to try, and its setup as
// the user will read it.
func (d *draft) sidePanel() {
	ui.Column().Style(kit.Fill, s.Padding(10, 0, 0, 16)).Children(func() {
		kit.Tabs(d.tab, "Beside the script", []kit.Tab{{Label: "Try it", View: d.trySide}, {Label: "Setup", View: func() {
			kit.Page(func() {
				ui.Column().Style(kit.Wide, s.Gap(12), s.Padding(0, 16, 16, 0)).Children(func() {
					text := func() string {
						if c := d.checked.Get().Script; c != nil {
							return c.Setup
						}
						return ""
					}
					ui.Text("What the user reads as they set it up: setup = [[ … ]], in Markdown.").Style(kit.Small)
					ui.Show(func() bool { return text() != "" }, func() { d.v.setup(text) })
				})
			})
		}}}).Style(kit.Fill)
	})
}

func (d *draft) trySide() {
	v := d.v
	kit.Page(func() {
		ui.Column().Style(kit.Wide, s.Gap(14), s.Padding(0, 16, 16, 0)).Children(func() {
			ui.Text("Runs the script as it is here, saved or not.").Style(kit.Small)
			ui.DynamicOn(func() string { // the tools, and what the chosen one takes
				c := d.checked.Get().Script
				t, _ := d.current()
				b, _ := json.Marshal([]any{c, t.Name})
				return string(b)
			}, func(string) {
				c := d.checked.Peek().Script
				if c == nil {
					ui.Text("Its tools show here once the script has no mistakes.").Style(kit.Small)
					return
				}
				if len(c.Tools) == 0 { // an MCP server's
					ui.Text("Its tools show here once you're signed in and its server gave them: look in its account.").Style(kit.Small)
					return
				}
				kit.Select(d.tool, "Tool", func() []kit.Option {
					var out []kit.Option
					for _, t := range c.Tools {
						out = append(out, kit.Option{Value: t.Name, Label: t.Name, Detail: map[bool]string{true: "Changes something", false: "Reads"}[t.Write]})
					}
					return out
				})
				t, ok := c.Tool(d.tool.Peek())
				if !ok {
					return
				}
				ui.Text(kit.Visible(t.About)).Style(kit.Small)
				for _, p := range t.Input {
					d.inputField(t, p)
				}
				if t.Write {
					kit.Note(kit.Warn, icon.AlertTriangle, "", "This is for real: what it changes is changed at "+c.Title+".")
				}
			})
			// With more than one connector it matters whose sign-in that is.
			who := kit.Bind(d.who, d.as.Set)
			ui.Watch(d.who, func(_, _ string) { d.check() })
			ui.Show(func() bool { return len(v.users(d.name)) > 1 }, func() {
				kit.Field{Label: "With the sign-in of"}.Show(func() {
					kit.Select(who, "With the sign-in of", func() []kit.Option {
						var out []kit.Option
						for _, x := range v.users(d.name) {
							out = append(out, kit.Option{Value: x.ID, Label: x.Called})
						}
						return out
					})
				})
			})
			type is struct{ out, none bool }
			ui.DynamicOn(func() is {
				c := d.checked.Get()
				return is{c.Script != nil && c.Problem == nil && !c.Signed, d.who() == ""}
			}, func(x is) {
				switch {
				case x.out && x.none:
					kit.Note(kit.Info, icon.Plug, "", "It needs a sign-in, and has no account yet.", func() {
						kit.Button(kit.Outline, kit.XS, nil, "Add an account…", func() { v.another(d.name, d.checked.Peek().Script.Title) })
					})
				case x.out:
					kit.Note(kit.Info, icon.Lock, "", "You aren't signed in to it. If you changed its hosts or how it signs in, save it first.", func() {
						kit.Button(kit.Outline, kit.XS, nil, "Sign in…", func() { v.show(ui.Untrack(d.who)); v.editing.Set("") })
					})
				}
			})
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				kit.Tip(kit.BusyButton(kit.Default, kit.MD, icon.Play, "Run", d.try.Busy, d.run).Disabled(func() bool {
					c := d.checked.Get()
					return d.try.Busy.Get() || c.Script == nil || c.Problem != nil
				}), "Run the tool", runKey(v.a.Keys))
			})
			kit.ErrorBox(d.try.Err.Get, 6)
			ui.DynamicOn(d.tried.Get, func(t *core.ConnectorTried) {
				if t != nil {
					d.outcome(t)
				}
			})
		})
	})
}

func (d *draft) inputField(t lua.Tool, p lua.Input) {
	at := d.field(t.Name, p.Name)
	ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
		ui.Row().Style(kit.Row, s.Gap(6)).Children(func() {
			ui.Text(p.Name).Style(kit.Mono, s.FontSize(12))
			kind := map[string]string{"list": "list, one on each line", "string": "", "boolean": "", "json": "JSON"}
			k, ok := kind[p.Type]
			if !ok {
				k = p.Type
			}
			if p.Optional {
				k = strings.TrimPrefix(k+", optional", ", ")
			}
			ui.Text(k).Style(kit.Small)
		})
		switch p.Type {
		case "boolean":
			kit.Select(at, p.Name, func() []kit.Option {
				return []kit.Option{{Value: "", Label: "Not given"}, {Value: "true", Label: "true"}, {Value: "false", Label: "false"}}
			})
		case "list", "json":
			kit.TextArea(at, p.Name, "", 3)
		case "string":
			kit.GrowingField(at, p.Name, 10).OnSubmit(d.run)
		default:
			kit.TextField(at, p.Name, "").OnSubmit(d.run)
		}
		if p.About != "" {
			ui.Text(kit.Visible(p.About)).Style(kit.Small)
		}
	})
}

// mostShown is how much of a text shows here; an agent gets all of it.
const mostShown = 20_000

func block(text string) {
	if len(text) > mostShown {
		text = strings.ToValidUTF8(text[:mostShown], "") + "\n… and more"
	}
	ui.ScrollView().Style(kit.Wide, s.MaxHeight(360), s.NoShrink(true), s.Radius(8), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.Background(s.Palette.Background)).Children(func() {
		ui.Text(code.Text(text)).Style(kit.Wide, kit.Mono, s.FontSize(12), s.Padding(8, 10)).Selectable()
	})
}

// pretty is JSON on several lines, and any other text as it is.
func pretty(text string) string {
	var v json.RawMessage
	if t := strings.TrimSpace(text); t == "" || t[0] != '{' && t[0] != '[' || json.Unmarshal([]byte(text), &v) != nil {
		return text
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return text
	}
	return string(b)
}

func (d *draft) outcome(t *core.ConnectorTried) {
	part := func(title string, fn func()) {
		ui.Column().Role(ui.RoleGroup).Label(title).Style(kit.Wide, s.Gap(6)).Children(func() {
			ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Medium))
			fn()
		})
	}
	if p := t.Problem; p != nil {
		kit.Note(kit.Bad, icon.AlertCircle, "It failed", where1(p)+kit.Visible(p.Text), func() {
			if p.Line > 0 {
				kit.Button(kit.Outline, kit.XS, nil, "Go there", func() { d.goTo(p.Line) })
			}
		})
	} else {
		part("What the agent gets", func() { block(pretty(t.Text)) })
	}
	if len(t.Printed) > 0 {
		part("Printed", func() { block(strings.Join(t.Printed, "\n")) })
	}
	if len(t.Requests) > 0 {
		part(kit.Plural(len(t.Requests), "request"), func() {
			for _, r := range t.Requests {
				request(r)
			}
		})
	}
}

// request is a line, and the start of the answer once it's opened.
func request(r core.ConnectorRequest) {
	open := ui.NewSignal(false)
	co := ui.CollapsibleBase(open)
	co.Trigger.Label(fmt.Sprintf("%s %s", r.Method, r.Address)).Style(kit.Row, kit.Wide, s.Gap(8), s.Radius(6), s.Padding(4, 6), s.FontSize(12), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
		ui.DynamicOn(open.Get, func(on bool) {
			ui.Icon(map[bool]*ui.SVG{true: icon.ChevronDown, false: icon.ChevronRight}[on]).Style(kit.I12, kit.Muted)
		})
		st, colour := strconv.Itoa(r.Status), kit.Green
		if r.Status == 0 {
			st = "failed"
		}
		if r.Status < 200 || r.Status >= 300 {
			colour = kit.Red
		}
		ui.Text(st).Style(kit.Mono, s.TextColor(colour), s.NoShrink(true))
		ui.Text(r.Method+" "+code.Text(r.Address)).Style(kit.Mono, kit.One, kit.Grow).TooltipTruncated()
		ui.Text(fmt.Sprintf("%d ms", r.Millis)).Style(kit.Small, s.NoShrink(true))
	})
	co.Panel(func(p ui.Element) {
		p.Style(kit.Wide, s.Gap(6), s.Padding(0, 0, 6, 0))
		ui.Text(code.Text(r.Address)).Style(kit.Mono, kit.Wide, s.FontSize(12), kit.Muted).Selectable()
		if r.Error != "" {
			ui.Text(r.Error).Style(s.FontSize(12), s.TextColor(kit.Red)).Selectable()
			return
		}
		block(pretty(r.Answer))
	})
}
