package shell

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// general is the group of the app's own commands.
const general = "agentyard"

// palette is ⌘K: every command, the agent's on screen first.
func (sh *Shell) palette() {
	kit.Pick{Label: "Commands", Placeholder: "Type a command…", Empty: "No command matches.", Groups: sh.found,
		Footer: func() {
			ui.Text("↵ run")
			ui.Spacer()
			ui.Text(sh.a.Keys.Label(keys.Agents) + " agents and windows")
		}, Key: sh.pickKey}.Dialog(sh.a.Palette)
}

// pickKey has the palette's and the switcher's keys work in each other.
func (sh *Shell) pickKey(mods ui.Modifiers, key ui.Key) bool {
	act := sh.a.Keys.ActionOf(mods, key)
	return (act == keys.Palette || act == keys.Agents || act == keys.GoFile || act == keys.FindInFiles) && sh.a.Key(mods, key)
}

func (sh *Shell) found(q string) []kit.PickGroup {
	sh.a.Snap.Get() // the commands follow the agents
	hits := kit.Ranked(sh.commands(), q, func(c app.Command) string { return c.Title + " " + c.Words })
	var out []kit.PickGroup
	for _, c := range hits {
		i := slices.IndexFunc(out, func(g kit.PickGroup) bool { return g.Title == c.Group })
		if i < 0 {
			i = len(out)
			out = append(out, kit.PickGroup{Title: c.Group})
		}
		out[i].Items = append(out[i].Items, kit.PickItem{ID: c.ID, Title: c.Title, Icon: c.Icon, Hint: sh.a.Keys.Label(c.Action), Run: c.Run})
	}
	return out
}

func (sh *Shell) commands() []app.Command {
	a := sh.a
	var out []app.Command
	add := func(id, title, words string, ic *ui.SVG, act keys.Action, run func()) {
		if run == nil {
			run = func() { a.Do(act) }
		}
		out = append(out, app.Command{ID: id, Group: general, Title: title, Words: words, Icon: ic, Action: act, Run: run})
	}
	// The agent on screen first: its features' commands, and its panes.
	if v := a.View.Peek(); v.Kind == app.Agent {
		if app.CanEdit(a.PeekAgent(v.Agent)) {
			out = append(out, app.Command{ID: "go-file", Group: v.Agent, Title: "Find a file…", Words: "go to open search name editor", Icon: icon.FileText, Action: keys.GoFile, Run: func() { a.Do(keys.GoFile) }})
			out = append(out, app.Command{ID: "find-in-files", Group: v.Agent, Title: "Find in files…", Words: "search text grep lines project regular expression", Icon: icon.Search, Action: keys.FindInFiles, Run: func() { a.Do(keys.FindInFiles) }})
		}
		for _, p := range sh.panes(v.Agent) {
			title := p.Title + ": show"
			if p.open {
				title = p.Title + ": hide"
			}
			out = append(out, app.Command{ID: "pane:" + string(p.pane), Group: v.Agent, Title: title, Words: p.Words, Icon: p.Icon, Run: p.toggle})
		}
	}
	for _, f := range a.Features {
		if f.Commands != nil {
			out = append(out, app.Guard(f.Commands)...)
		}
	}
	add("shortcuts", "Keyboard shortcuts", "keys help", icon.Keyboard, keys.Shortcuts, nil)
	add("notices", "Go to the messages in the corner", "toast notification dismiss keyboard", icon.Messages, keys.Notices, nil)
	add("controls", "Keyboard to the sidebar and header", "focus tab leave terminal editor buttons", icon.Keyboard, keys.Controls, func() { kit.NextFrame(sh.toControls) }) // once this has closed
	add("agents", "Go to an agent…", "switch window list", icon.Agent, keys.Agents, nil)
	add("home", "Home", "overview start agents needs problems news", icon.Home, keys.ViewHome, func() { a.Show(app.View{Kind: app.Home}) })
	add("results", "Results", "reports documents pages pictures files published output", icon.Result, keys.ViewResults, func() { a.Show(app.View{Kind: app.Results}) })
	add("messages", "Messages", "tasks approvals inbox a2a", icon.Messages, keys.ViewMessages, func() { a.Show(app.View{Kind: app.Messages}) })
	add("scheduled", "Scheduled", "tasks repeat recurring cron daily weekly every timer automation", icon.Repeat, "", func() { a.Show(app.View{Kind: app.Scheduled}) })
	add("activity", "Activity", "events log progress audit network", icon.Activity, "", func() { a.Show(app.View{Kind: app.Activity}) })
	add("machines", "Machines", "hosts ssh remote computers servers list", icon.Machine, "", func() { a.Show(app.View{Kind: app.Machines}) })
	side := "Show the sidebar"
	if a.Sidebar.Peek() {
		side = "Hide the sidebar"
	}
	add("sidebar", side, "toggle agents list panel", icon.PanelLeft, keys.ToggleSidebar, nil)
	add("settings", "Settings…", "preferences options", icon.SlidersHorizontal, keys.Settings, nil)
	for _, v := range app.SettingViews {
		add(string(v.Kind), "Settings: "+v.Title, v.Words, v.Icon, "", func() { a.Show(app.View{Kind: v.Kind}) })
	}
	for _, t := range []struct {
		v, name string
		icon    *ui.SVG
	}{{"system", "Theme: follow the system", icon.Monitor}, {"light", "Theme: light", icon.Sun}, {"dark", "Theme: dark", icon.Moon}} {
		if a.Theme.Peek() == t.v {
			t.name += " (current)"
		}
		add("theme:"+t.v, t.name, "appearance mode colors colours auto", t.icon, "", func() { a.SetTheme(t.v) })
	}
	if a.TermDark.Peek() {
		add("term-dark", "Terminal: follow the theme", "appearance dark light colors colours", icon.SquareTerminal, "", func() { a.SetTermDark(false) })
	} else {
		add("term-dark", "Terminal: keep dark in light mode", "appearance theme colors colours follow", icon.SquareTerminal, "", func() { a.SetTermDark(true) })
	}
	for _, m := range AwakeModes {
		title := "Keep this computer awake: " + m.Name
		if a.Awake.Peek().Mode == m.Mode {
			title += " (current)"
		}
		add("awake:"+string(m.Mode), title, "sleep power caffeine", icon.Coffee, "", func() { a.Core.SetKeepAwake(m.Mode) })
	}
	up, do := a.NextUpdate()
	add("update", up, "update upgrade version new release install", icon.Update, "", do)
	return out
}

// AwakeModes are the choices of the keep-awake setting, in words.
var AwakeModes = []struct {
	Mode core.KeepAwake
	Name string
}{
	{core.AwakeOff, "off"},
	{core.AwakeWorking, "while agents are working"},
	{core.AwakeAlways, "always while agentyard is open"},
}
