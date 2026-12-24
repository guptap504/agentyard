package agent

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// loginPicker chooses how the agent logs in, apart from its isolation: reuse
// the machine's login, a short-lived token forwarded from the machine the
// user works on, its own login made once in its window, or, with apiKey, a
// reference to an API key. sandboxed says whether it runs isolated.
func loginPicker(m *setup, harness, v, apiKey *ui.Signal[string], sandboxed func() bool) {
	type about struct {
		harness, machine string
		sandboxed, asks  bool
		reuse            string // what reusing writes
	}
	const asking = "?"
	ui.DynamicOn(m.ready, func(ready bool) {
		if !ready {
			waiting(m)
			return
		}
		// "" and reuse are one card; none is chosen while it asks.
		radio := follow(func() string {
			switch x := v.Get(); {
			case m.asksForLogin(harness.Get(), x):
				return asking
			case x == "reuse":
				return ""
			default:
				return x
			}
		}, func(x string) {
			if x == asking {
				return
			}
			if x == "" {
				if l := ui.Untrack(func() *core.Login { return m.login(harness.Get()) }); l != nil && l.Known && !l.Here {
					x = "reuse"
				}
			}
			v.Set(x)
		})
		ui.DynamicOn(func() about {
			h := harness.Get()
			return about{harness: h, machine: m.key(), sandboxed: sandboxed(), asks: m.asksForLogin(h, v.Get())}
		}, func(at about) {
			mc := m.load.Value.Peek()
			l := ui.Untrack(func() *core.Login { return m.login(at.harness) })
			name := ui.Untrack(func() string { return m.harnessName(at.harness, m.harness(at.harness)) })
			loginStatus(m, l, name)
			if at.asks {
				ui.Row().Role(ui.RoleStatus).Style(kit.Row, s.Gap(6), s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(kit.Amber)).Children(func() {
					ui.Icon(icon.AlertTriangle).Style(kit.I16)
					ui.Text("No login to reuse was found on " + m.here() + ": choose how this agent logs in.").Style(kit.Grow)
				})
			}
			none := l != nil && l.Known && !l.Here
			reuse := card{icon: icon.Repeat, label: "Reuse this machine's login", detail: "The login already on the machine it runs on. Nothing is copied.", badge: "default"}
			if m.host != "" {
				reuse.label = "Reuse its login"
			}
			if none {
				if l.Forwarding {
					reuse.detail = "The short-lived token " + l.ForwardFrom + " forwards to " + m.here() + ", as every agent there gets it."
				} else {
					reuse.badge, reuse.detail = "", "There's none to reuse yet: it would fail until you log in on this machine."
				}
			}
			from := thisComputer(m.a)
			if l != nil && l.ForwardFrom != "" {
				from = l.ForwardFrom
			}
			chosen := v.Peek()
			forward := card{value: "forward", icon: icon.Send, label: "Short-lived token from " + from,
				detail: "Only the access token, never the refresh token. Stored on that machine, it works while " + from + " is connected and expires within hours."}
			if l == nil || !l.CanForward {
				forward.off = chosen != "forward"
				forward.note = "Not needed here: " + from + " is where forwarded tokens come from."
				if m.host != "" {
					forward.note = "Not available: " + from + " has no login to forward."
				}
			}
			own := card{value: "login", icon: icon.Login, label: "Log in once in its window",
				detail: "It shows the harness's own login the first time; that login stays with the agent for later starts."}
			// Some harnesses keep their own login only without isolation, so far.
			if at.sandboxed && !mc.SandboxLogin[ui.Untrack(func() string { return m.harness(at.harness) })] {
				own.off = chosen != "login"
				own.note = "Not yet in a sandbox: " + name + "'s own login is kept only without isolation. Reuse a login, forward one, or use an API key."
			}
			cards := []card{reuse, forward, own}
			if apiKey != nil {
				cards = append(cards, card{value: "api_key", icon: icon.Credentials, label: "API key", detail: "Billed to an API key of its model's provider, read from where you keep it each start."})
			}
			ui.RadioGroup(func() {
				for _, c := range cards {
					c.show(radio).Style(kit.Wide)
				}
			}).Label("Login").Style(kit.Wide, s.Direction(s.Vertical), s.Gap(6))
		})
		if apiKey == nil {
			return
		}
		ui.Show(func() bool { return v.Get() == "api_key" }, func() {
			bad := func() string { return keyRefProblem(apiKey.Get()) }
			ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
				in := kit.TextField(apiKey, "Where the API key is kept", "keychain:anthropic-key")
				in.Style(kit.Mono, s.FontSize(12))
				in.Invalid(func() bool { return bad() != "" })
				ui.Text(func() string {
					if t := bad(); t != "" {
						return t
					}
					return "Where the key is kept: keychain:<service>, env:<VAR> or file:<path>. The key itself never goes here or in mesh.yaml."
				}).Style(s.FontSize(12), s.Dynamic(func() s.Attr {
					if bad() != "" {
						return s.TextColor(s.Palette.Danger)
					}
					return kit.Muted
				}))
			})
		})
	})
}

// loginStatus is what the machine has for the harness now.
func loginStatus(m *setup, l *core.Login, name string) {
	if l == nil {
		ui.Row().Style(kit.Row, s.Gap(8), kit.Small).Children(func() {
			ui.Icon(icon.CircleHelp).Style(kit.I16)
			ui.Text("agentyard doesn't check " + name + "'s login on " + m.here() + ".").Style(kit.Grow)
		})
		return
	}
	tone, ic, say := kit.Warn, icon.AlertTriangle, l.Detail
	switch {
	case l.Here:
		tone, ic = kit.Good, icon.CheckCircle2
	case !l.Known:
		tone, ic = kit.Neutral, icon.CircleHelp
	}
	switch {
	case say != "":
	case l.Here:
		say = "a login agents reuse"
	default:
		say = "no login yet"
	}
	kit.Note(tone, ic, "", name+": "+say)
}
