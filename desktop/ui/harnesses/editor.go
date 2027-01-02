package harnesses

import (
	"maps"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness/plugins"
)

const (
	guide = plugins.Repo + "/blob/main/HARNESSES.md"
	// checkAfter is how long the user stopped typing for a text to be read.
	checkAfter = 400 * time.Millisecond
)

// draft is a coding agent's script in the editor: its Lua file, and those it
// brings. It's checked as it's typed; only saving gives it to agents.
type draft struct {
	v       *machine
	name    string
	files   []*file // the Lua file first; nil until they're read
	at      *ui.Signal[int]
	ready   *ui.Signal[bool]
	loading *app.Call
	save    *app.Call
	edits   int
	problem *ui.Signal[string]
	checked *ui.Signal[bool]
}

// scripts is what a machine's are called where files are named by their agent
// (App.Unsaved, recovery): no agent's name has a space.
func (m *machine) scripts() string {
	if m.host == "" {
		return "coding agents' scripts"
	}
	return "coding agents' scripts on " + m.host
}

type file struct {
	name  string
	saved string
	st    *editor.State
	copy  *recovery.Draft
}

func (m *machine) edit(name string) {
	m.a.ShowMachine(m.host, app.CodingAgents)
	m.editing.Set(name)
}

func (m *machine) draft(name string) *draft {
	d := m.drafts[name]
	if d == nil {
		d = &draft{v: m, name: name, at: ui.NewSignal(0), ready: ui.NewSignal(false), loading: m.a.NewCall(), save: m.a.NewCall(), problem: ui.NewSignal(""), checked: ui.NewSignal(false)}
		m.drafts[name] = d
	}
	return d
}

// forget drops what isn't saved, and the editor if it shows that.
func (m *machine) forget(name string) {
	if d := m.drafts[name]; d != nil {
		for _, f := range d.files {
			f.copy.Drop()
		}
		delete(m.drafts, name)
	}
	m.unsaved.Delete(name)
	if m.editing.Peek() == name {
		m.editing.Set("")
	}
}

func (v *view) unsavedFiles() map[string][]string {
	all := map[string][]string{}
	for _, m := range v.machines() {
		for _, name := range slices.Sorted(slices.Values(m.unsaved.PeekKeys())) {
			for _, f := range m.drafts[name].files {
				if f.text() != f.saved {
					all[m.scripts()] = append(all[m.scripts()], name+"/"+f.name)
				}
			}
		}
	}
	return all
}

func (v *view) quit(ending bool) {
	for _, m := range v.machines() {
		for _, d := range m.drafts {
			for _, f := range d.files {
				if ending {
					f.copy.Flush()
				} else {
					f.copy.Drop()
				}
			}
		}
	}
}

// current is the draft on screen, or nil.
func (v *view) current() *draft {
	m := ui.Untrack(v.shown)
	if m == nil {
		return nil
	}
	return m.drafts[m.editing.Peek()]
}

func (v *view) keys() map[keys.Action]func() bool {
	back := func() bool {
		d := v.current()
		if d == nil {
			return false
		}
		d.v.editing.Set("")
		return true
	}
	return map[keys.Action]func() bool{
		keys.Back: back, keys.CloseWindow: back,
		keys.Find: func() bool {
			d := v.current()
			if d == nil || len(d.files) == 0 {
				return false
			}
			d.files[d.at.Peek()].st.Run(editor.FindReplace)
			return true
		},
	}
}

func (f *file) text() string { return code.TextOf(f.st.Buffer) }

// load reads the files, once.
func (d *draft) load() {
	if d.files != nil {
		return
	}
	var got map[string][]byte
	d.loading.Run(func() (err error) { got, err = d.v.a.Core.CodingAgentFiles(d.v.host, d.name); return err }, func() {
		for _, n := range slices.Sorted(maps.Keys(got)) {
			d.files = append(d.files, d.open(n, string(got[n])))
		}
		first := d.name + ".lua"
		slices.SortStableFunc(d.files, func(a, b *file) int {
			switch {
			case a.name == first && b.name != first:
				return -1
			case b.name == first && a.name != first:
				return 1
			}
			return 0
		})
		d.check()
		d.ready.Set(true)
	})
}

func (d *draft) open(name, text string) *file {
	_, lang := code.LanguageOf(name, text)
	b := editor.NewBuffer(text)
	b.SetLanguage(lang)
	f := &file{name: name, saved: text, copy: d.v.a.Recovery.Draft()}
	f.st = code.Look(&editor.State{Buffer: b, Bindings: code.Bindings(d.v.a.Keys), ChangeColumn: true, Label: name, OnInput: func(ev editor.InputEvent) bool {
		if ev.Kind == editor.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyS {
			d.write()
			return true
		}
		return false
	}}, d.v.a.Dark.Peek())
	f.st.Font = code.FontAt(d.v.a.TermSize.Peek())
	code.IndentOf(b).Set(f.st)
	f.marks()
	b.OnEdit(func(editor.Snapshot, editor.Snapshot, []editor.Change) { d.edited(f) })
	return f
}

// marks shows characters that hide: a script may be somebody else's.
func (f *file) marks() {
	rs, _ := code.Marks(f.st.Buffer.Snapshot())
	f.st.SetReplacements(rs)
}

func (d *draft) edited(f *file) {
	f.marks()
	d.follow(f)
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

// follow notes whether the texts are what's saved.
func (d *draft) follow(f *file) {
	if text, saved := f.text(), f.saved; text == saved {
		f.copy.Drop()
	} else {
		f.copy.Put(func() recovery.Copy {
			return recovery.Copy{Agent: d.v.scripts(), Path: d.name + "/" + f.name, Base: recovery.Hash(saved), Text: []byte(text)}
		})
	}
	if slices.ContainsFunc(d.files, func(f *file) bool { return f.text() != f.saved }) {
		d.v.unsaved.Add(d.name)
	} else {
		d.v.unsaved.Delete(d.name)
	}
}

func (d *draft) texts() map[string][]byte {
	out := map[string][]byte{}
	for _, f := range d.files {
		out[f.name] = []byte(f.text())
	}
	return out
}

// check says what's wrong with the texts as they are now.
func (d *draft) check() {
	n, files := d.edits, d.texts()
	app.Go(d.v.a, func() (*control.HarnessReview, error) { return d.v.a.Core.CheckCodingAgent(d.v.host, d.name, files) }, func(r *control.HarnessReview, err error) {
		if n != d.edits {
			return // another check comes
		}
		if err != nil {
			d.problem.Set(err.Error())
		} else {
			d.problem.Set(r.Problem)
		}
		d.checked.Set(true)
	})
}

func (d *draft) write() {
	files := d.texts()
	d.save.Run(func() error { return d.v.a.Core.SaveCodingAgent(d.v.host, d.name, files) }, func() {
		for _, f := range d.files {
			f.saved = string(files[f.name])
			d.follow(f)
		}
		d.v.all.Reload()
	})
}

// ---- its header and the view

func (m *machine) named(name string) core.CodingAgent {
	all := m.all.Value.Get()
	if i := slices.IndexFunc(all, func(x core.CodingAgent) bool { return x.Name == name }); i >= 0 {
		return all[i]
	}
	return core.CodingAgent{Name: name, Label: name}
}

func (m *machine) editBar(name string) {
	d := m.draft(name)
	kit.IconButton(kit.SM, icon.ArrowLeft, "All coding agents", m.a.Keys.Label(keys.CloseWindow), func() { m.editing.Set("") })
	ui.Text(func() string { return "The script of " + m.named(name).Label }).Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), kit.One)
	ui.Show(func() bool { return m.unsaved.Has(name) }, func() { kit.Badge(kit.Warn, "Unsaved") })
	ui.Row().Style(kit.Grow)
	kit.IconButton(kit.SM, icon.MoreHorizontal, "More", "", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
		out := []kit.MenuItem{{Text: "How to write one", Run: func() { m.a.OpenLink(guide) }}}
		if m.unsaved.PeekHas(name) {
			out = append(out, kit.MenuItem{Text: "Undo what isn't saved", Run: func() {
				for _, f := range d.files {
					code.Put(f.st.Buffer, f.saved)
				}
			}})
		}
		out = append(out, kit.MenuItem{Text: "Share it: how to", Run: func() { m.a.OpenLink(plugins.Repo + "#readme") }})
		if x := ui.Untrack(func() core.CodingAgent { return m.named(name) }); x.Own {
			out = append(out, kit.MenuItem{}, kit.MenuItem{Text: "Go back to the shared script…", Danger: true, Run: func() { m.restore(name, x.Label) }})
		}
		return out
	}))
	save := "Ctrl+S"
	if m.a.Keys.Mac {
		save = "⌘S"
	}
	kit.Tip(kit.BusyButton(kit.Default, kit.SM, nil, "Save", d.save.Busy, d.write).Disabled(func() bool { return d.save.Busy.Get() || !d.ready.Get() || !m.unsaved.Has(name) }), "Save: agents use it from their next start", save)
}

func (m *machine) editor(name string) {
	d := m.draft(name)
	m.a.Post(d.load)
	each := func(fn func(*editor.State)) {
		for _, f := range d.files {
			fn(f.st)
			f.st.Refresh()
		}
	}
	ui.Watch(m.a.Dark.Get, func(dark, _ bool) { each(func(st *editor.State) { st.Theme = code.Theme(dark) }) })
	ui.Watch(m.a.TermSize.Get, func(n, _ float32) { each(func(st *editor.State) { st.Font = code.FontAt(n) }) })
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
		ui.Column().Style(kit.Fill).Children(func() {
			kit.Bar(func() { m.editBar(name) })
			kit.Strip(kit.Info, func() {
				ui.Text(func() string {
					if m.named(name).Own {
						return "This is your version of it, on " + forms.Where(m.host) + ". Updates of the shared one don't reach it."
					}
					return "This is the shared version. Saving a change makes it your version; you can go back at any time."
				}).Style(kit.Grow)
				ui.Show(func() bool { return m.named(name).Own }, func() {
					kit.Button(kit.Outline, kit.XS, nil, "Go back…", func() { m.restore(name, ui.Untrack(func() string { return m.named(name).Label })) })
				})
			})
			if len(d.files) > 1 {
				var tabs []kit.Tab
				for _, f := range d.files {
					tabs = append(tabs, kit.Tab{Label: f.name, View: func() { show(f) }})
				}
				ui.Column().Style(kit.Grow, kit.Wide, s.MinHeight(0), s.Padding(10, 0, 0, 12)).Children(func() { kit.Tabs(d.at, "The files of its script", tabs) })
			} else {
				show(d.files[0])
			}
			foot := ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.MinHeight(32), s.Gap(8), s.Padding(6, 12), s.FontSize(12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline)).Children(func() {
				ui.Dynamic(func() {
					text := d.problem.Get()
					if e := d.save.Err.Get(); e != "" {
						text = "It wasn't saved: " + e
					}
					switch {
					case text != "":
						ui.Icon(icon.AlertCircle).Style(kit.I14, s.TextColor(kit.Red))
						ui.Text(kit.Calm(strings.TrimSpace(text))).Role(ui.RoleStatus).Style(kit.Grow, s.MaxLines(3), s.TextColor(kit.Red)).TooltipTruncated()
					case d.checked.Get():
						ui.Icon(icon.Check).Style(kit.I14, s.TextColor(kit.Green))
						ui.Text("No mistakes found").Role(ui.RoleStatus).Style(kit.Muted)
					}
				})
			})
			kit.Foot(foot, m.onScreen)
		})
	})
}

func show(f *file) {
	editor.View(f.st).Style(kit.Grow, kit.Wide, s.MinHeight(0)).Focus()
}
