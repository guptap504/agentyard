package connectors

// Adding an MCP server on the web by its address, and what a connector can do.

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

// serverDialog asks for a server's address. What's there is then looked at as
// every plugin is, before it's added.
func (v *view) serverDialog() {
	ui.Watch(v.serving.Get, func(on, _ bool) {
		if !on {
			v.url.Set("")
			v.how.Set("")
			v.serve.Err.Set("")
		}
	})
	find := func() {
		at, how := strings.TrimSpace(v.url.Peek()), v.how.Peek()
		if at == "" || v.serve.Busy.Peek() {
			return
		}
		var x *core.ConnectorScript
		v.serve.Run(func() (err error) { x, err = v.a.Core.ReadServer(v.host, at, how); return err }, func() {
			if !v.serving.Peek() {
				return // closed meanwhile
			}
			v.serving.Set(false)
			if x.Replaces && how == "" { // it's here: this is for another login
				v.another(x.Name, x.Title)
				return
			}
			v.ask(x)
		})
	}
	kit.Dialog{Title: "Add an MCP server", Icon: icon.Globe, Width: 520,
		Description: "One on the web, at an address. You sign in to it once, and choose which agents may use it. One that's a program goes in an agent's settings, under MCP servers.",
		Body: func() {
			kit.Field{Label: "Address", Hint: "As the service gives it, such as https://mcp.linear.app/mcp."}.Show(func() {
				kit.TextField(v.url, "Address", "https://mcp.example.com/mcp").OnSubmit(find).AutoFocus()
			})
			kit.Field{Label: "How you sign in"}.Show(func() {
				kit.Select(v.how, "How you sign in", func() []kit.Option {
					return []kit.Option{{Value: "", Label: "Ask the server", Detail: "Most say how, and you sign in with your browser."},
						{Value: lua.ServerKey, Label: "With a key or token", Detail: "One you made at the service. You're asked for it next."}}
				})
			})
		},
		Pinned: func() { kit.ErrorBox(v.serve.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { v.serving.Set(false) })
			kit.BusyButton(kit.Default, kit.MD, nil, "Continue", v.serve.Busy, find).Disabled(func() bool { return v.serve.Busy.Get() || strings.TrimSpace(v.url.Get()) == "" })
		},
	}.Show(v.serving)
}

// fewTools is how many show until the user asks for all.
const fewTools = 8

// does is what a connector can do, and where. One without an ID isn't added
// yet.
func (v *view) does(x core.Connector) {
	kit.Section(nil, "What it can do", "", func() {
		tool := func(t lua.Tool) {
			ui.Row().Style(s.Align(s.Start), kit.Wide, s.Gap(12)).Children(func() {
				ui.Column().Style(s.Width(76), s.NoShrink(true), s.Align(s.Start)).Children(func() {
					if t.Write {
						kit.Badge(kit.Warn, "Changes")
					} else {
						kit.Badge(kit.Neutral, "Reads")
					}
				})
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(t.Name).Style(kit.Mono, s.FontSize(12))
					about, _, _ := strings.Cut(kit.Visible(t.About), "\n\n")
					if t.Posts && !t.Write {
						about += " (Its script says that it only reads, though it sends with POST.)"
					}
					ui.Text(about).Style(kit.Small, s.MaxLines(4)).TooltipTruncated()
				})
			})
		}
		few, more := x.Tools, []lua.Tool(nil)
		if len(few) > fewTools+2 {
			few, more = few[:fewTools], few[fewTools:]
		}
		for _, t := range few {
			tool(t)
		}
		if len(more) > 0 {
			all := ui.NewSignal(false)
			ui.Show(all.Get, func() {
				for _, t := range more {
					tool(t)
				}
			})
			kit.TurnButton(kit.Outline, kit.XS, func() string {
				if all.Get() {
					return "Show fewer"
				}
				return "Show all " + kit.Plural(len(x.Tools), "tool")
			}, func() { all.Set(!all.Peek()) }).Style(s.AlignSelf(s.Start))
		}
		if x.MCP != "" {
			v.server(x)
		}
		if l := x.Sign.Scopes; len(l) > 0 && x.ID == "" {
			ui.Column().Style(kit.Wide, s.Gap(2)).Children(func() {
				ui.Text("Signing in asks for:").Style(kit.Small)
				for _, t := range l {
					ui.Text(kit.Visible(t)).Style(kit.Mono, s.FontSize(12), kit.Muted)
				}
				ui.Text("To ask for less, edit the connector once it's added, before you sign in.").Style(kit.Small)
			})
		}
		if x.Chat != "" {
			ui.Text("You can chat with your agents through it. What you write and approve there passes through this script, so use one you trust.").Style(kit.Small)
		}
		ui.Text("It calls " + strings.Join(x.Hosts, ", ") + where(x.Sign, x.Hosts) + ".").Style(kit.Small).Selectable()
	})
}

// server is how the tools of an MCP server got here.
func (v *view) server(x core.Connector) {
	if x.ID == "" {
		ui.Text("Its server says which tools it has, once you're signed in. You see them here then, before any agent can use one.").Style(kit.Small)
		return
	}
	trouble := of(v, x.ID, func(x core.Connector) string { return x.Trouble })
	in := of(v, x.ID, func(x core.Connector) bool { return x.Signed })
	look := v.sign(x.ID).look
	ui.Watch(look.Busy.Get, func(busy, was bool) {
		if was && !busy {
			v.all.Reload()
		}
	})
	kit.ErrorBox(func() string {
		if t := trouble(); t != "" && in() {
			return "Its tools couldn't be got: " + t
		}
		return ""
	}, 4)
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Text(func() string {
			if !in() && len(x.Tools) == 0 {
				return "Its server says which tools it has, once you're signed in."
			}
			return "Which it has, and which only read, is what its server says."
		}).Style(kit.Small, kit.Grow)
		ui.Show(in, func() {
			kit.BusyButton(kit.Outline, kit.XS, icon.RefreshCw, "Look again", v.sign(x.ID).look.Busy, func() {
				// How it went is in what the list says of it.
				v.sign(x.ID).look.Run(func() error { return v.a.Core.LookAgain(v.host, x.ID) }, nil)
			})
		})
	})
}
