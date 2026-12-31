package agent

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/wire"
)

// ports is the header's button for the ports the agent's programs listen on:
// open one in the browser, forward it here, stop that, or add it to the
// agent's settings. It shows only while something listens.
func (v *view) ports(agent string) {
	a := v.a
	st := func() wire.TabState { return a.Tabs(agent).State }
	count := func(of func(wire.Port) bool) (n int) {
		for _, p := range st().Ports {
			if of(p) {
				n++
			}
		}
		return n
	}
	all := func() int { return count(func(wire.Port) bool { return true }) }
	ui.Show(func() bool { x := a.Agent(agent); return x != nil && x.Running && st().Running && all() > 0 }, func() {
		open := ui.NewSignal(false)
		b := ui.ButtonBase().Label("Ports").HasPopup(ui.PopupDialog).OnClick(func() { open.Set(!open.Peek()) }).
			Style(kit.Row, s.Height(28), s.Gap(4), s.Padding(0, 8), s.Radius(8), s.FontSize(12), s.Hover(s.Background(kit.Accent)), s.Dynamic(func() s.Attr {
				if count(func(p wire.Port) bool { return p.Forward != nil && p.Forward.Error != "" }) > 0 {
					return s.TextColor(kit.Red)
				}
				return kit.Muted
			})).Children(func() {
			ui.Icon(icon.Network).Style(kit.I14)
			ui.Text(func() string { return fmt.Sprint(all()) })
		})
		b.Tooltip(func() string {
			t := kit.Plural(all(), "port") + " its programs listen on"
			if n := count(func(p wire.Port) bool { return p.Forward != nil && p.Forward.Error == "" }); n > 0 {
				t += fmt.Sprintf(", %d forwarded here", n)
			}
			return t
		})
		kit.Popup(b, open, 392, func() {
			ui.Text("Ports "+nameOf(a.PeekAgent(agent), agent)+"'s programs listen on").Style(s.FontSize(12), s.FontWeight(s.Medium))
			ui.ScrollView().Style(kit.Wide, s.MaxHeight(320), s.Shrink(1)).Children(func() {
				ui.For(func() []wire.Port { return st().Ports }, portKey, func(p wire.Port) {
					v.port(agent, p, st, func() { open.Set(false) })
				})
			})
			ui.Box().Style(kit.Wide, s.Height(1), s.Background(kit.Hairline))
			v.autoForward(agent, st)
		})
	})
}

func portKey(p wire.Port) string {
	f := ""
	if p.Forward != nil {
		f = fmt.Sprintf("%+v", *p.Forward)
	}
	p.Forward = nil
	return fmt.Sprintf("%+v%s", p, f)
}

func (v *view) port(agent string, p wire.Port, st func() wire.TabState, close func()) {
	a, f := v.a, p.Forward
	forward := func(what string, call func(string, int) (wire.TabState, error)) func() {
		return func() {
			var ts wire.TabState
			a.Act(fmt.Sprintf("%s port %d", what, p.Port), func() (err error) {
				ts, err = call(agent, p.Port)
				return err
			}, func() { a.SetTabState(agent, ts) })
		}
	}
	ui.Row().Role(ui.RoleGroup).Label(fmt.Sprintf("Port %d", p.Port)).Style(kit.Row, kit.Wide, s.Gap(4), s.Padding(6, 0)).Children(func() {
		ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
				ui.Text(fmt.Sprint(p.Port)).Style(kit.Mono, s.FontSize(14), s.NoShrink(true))
				if p.Process != "" {
					ui.Text(p.Process).Style(kit.Small, kit.One)
				}
				ui.Text(func() string { t := st(); return where(p, t.Isolation, t.Host) }).Style(kit.One, s.FontSize(11), s.TextColor(kit.Muted70))
			})
			look := kit.Muted
			if f != nil && f.Error != "" {
				look = s.TextColor(kit.Red)
			}
			ui.Text(portStatus(p)).Style(s.FontSize(11), look).Selectable()
		})
		if p.URL != "" && (f == nil || f.Error == "") {
			kit.IconButton(kit.SM, icon.ExternalLink, "Open "+p.URL+" in your browser", "", func() {
				a.Act("Opening "+p.URL, func() error { return a.Core.OpenPort(p.URL) })
			})
			if a.CanBrowse(agent) {
				kit.IconButton(kit.SM, icon.Globe, "Open "+p.URL+" in agentyard's browser", "", func() {
					close()
					a.Browse(agent, p.URL)
				})
			}
		}
		if f != nil {
			kit.IconButton(kit.SM, icon.Unplug, "Stop forwarding it here", "", forward("Closing the forward of", a.Core.Unforward))
		}
		if (f == nil || f.Error != "") && p.Reach == "forward" {
			word, tip := "Forward", "Forward it to localhost here, now: no restart"
			if f != nil {
				word = "Retry"
			}
			if p.Sandbox && p.Published == 0 {
				tip += ", nothing in its settings changes"
			}
			kit.Button(kit.Outline, kit.XS, nil, word, forward("Forwarding", a.Core.Forward)).Tooltip(tip)
		}
		if p.Sandbox && p.Published == 0 {
			kit.IconButton(kit.SM, icon.Plus, "Add it to the agent's ports setting: published for good after a restart", "", func() {
				close()
				a.AgentSettings.Set(&app.AgentSettings{Agent: app.MainOf(agent), Port: p.Port})
			})
		}
	})
}

// where is where a port listens, for people.
func where(p wire.Port, isolation, host string) string {
	box := "its VM"
	switch isolation {
	case "devcontainer":
		box = "its container"
	case "gvisor":
		box = "its sandbox"
	}
	switch {
	case p.Sandbox && host != "":
		return "in " + box + " on " + host
	case p.Sandbox:
		return "in " + box
	case host != "":
		return "on " + host
	}
	return "on this computer"
}

func portStatus(p wire.Port) string {
	f := p.Forward
	switch {
	case f != nil && f.Error != "":
		return "forward failed: " + f.Error
	case f != nil && f.Local == 0:
		return "forwarding…"
	case f != nil && f.Auto:
		return fmt.Sprintf("forwarded to localhost:%d, by itself", f.Local)
	case f != nil:
		return fmt.Sprintf("forwarded to localhost:%d", f.Local)
	case p.Reach == "local" && p.URL != "":
		return "on " + strings.TrimPrefix(strings.TrimPrefix(p.URL, "https://"), "http://")
	case p.Reach == "local":
		return "on localhost"
	case p.Reach == "forward" && p.Sandbox && p.Published == 0:
		return "only inside: forward it, or add it to its ports"
	case p.Reach == "forward":
		return "not forwarded here"
	}
	return "bound to " + p.Address + ": a forward can't reach it"
}

// autoForward is the mesh's own setting, shown where it matters.
func (v *view) autoForward(agent string, st func() wire.TabState) {
	a := v.a
	on := ui.NewSignal(ui.Untrack(st).AutoForward)
	ui.Watch(func() bool { return st().AutoForward }, func(now, _ bool) { on.Set(now) })
	ui.Watch(on.Get, func(now, _ bool) {
		if now == a.PeekTabs(agent).State.AutoForward {
			return
		}
		app.Go(a, func() (wire.TabState, error) {
			if err := a.Core.SetAutoForward(now); err != nil {
				return wire.TabState{}, err
			}
			return a.Core.TabState(agent)
		}, func(ts wire.TabState, err error) {
			if err != nil {
				a.Fail("Changing how ports are forwarded", err)
				on.Set(a.PeekTabs(agent).State.AutoForward)
				return
			}
			a.SetTabState(agent, ts)
		})
	})
	kit.Switch(on, "Forward ports by themselves", "An agent on another machine: a port that machine can already reach comes to this computer's localhost when it opens. "+
		"A port only inside a sandbox always waits for your click. For every agent (mesh.yaml defaults.forward_ports).")
}
