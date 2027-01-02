package forms

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/harness"
)

// IsolationIcon is an isolation level's icon.
func IsolationIcon(id string) *ui.SVG {
	switch id {
	case "vm":
		return icon.MicroVM
	case "gvisor":
		return icon.GVisor
	case "devcontainer":
		return icon.DevContainer
	case "none":
		return icon.Unisolated
	}
	return icon.Isolation
}

// Isolation chooses what contains the agent: Automatic (the machine's best),
// or one of its sandboxes. Those it doesn't have say why, with the
// administrator's step that would give them. folder says what a sandbox gets
// in place of "its project folder", for an agent that has none; contained
// leaves out running without a sandbox.
func (f *Form) isolation(folder string, contained bool) {
	m := f.Machine
	m.Stale()
	ui.Show(m.Loaded, func() {
		ui.Dynamic(func() {
			v := m.Get()
			last := ", else no isolation"
			if contained {
				last = ""
			}
			ui.RadioGroup(func() {
				card{icon: icon.Wand2, label: "Automatic", badge: IsolationName(v, v.Default),
					detail: automatic(v, last)}.show(f.Isolation)
				for _, b := range v.Sandboxes {
					if contained && !b.Isolated {
						continue
					}
					sandboxCard(b, folder).show(f.Isolation)
				}
			}).Label("Isolation").Style(twoColumns)
		})
		ui.Dynamic(func() {
			v, iso := m.Get(), f.Isolation.Get()
			at := IsolationOf(v, iso)
			if at == "none" && !contained {
				NoIsolation(v, f.Harness.Get(), iso == "")
			}
			for _, b := range v.Sandboxes {
				if b.ID == at && b.Available && b.Warning != "" {
					kit.Note(kit.Warn, icon.AlertTriangle, b.Label+" here works a little differently", b.Warning)
				}
			}
			if why := CantRun(v, f.Harness.Get(), iso); why != "" {
				kit.Note(kit.Warn, icon.AlertTriangle, "It can't start like this", why+" Choose another isolation, or another agent on the first tab.")
			}
		})
		AdminSteps(f.a, m, false)
	}, func() { f.waiting() })
}

// automatic says what an agent gets whose settings don't say. last is what's
// left with no sandbox there.
func automatic(v core.Machine, last string) string {
	if v.Chose != "" {
		return "The default you chose for " + Where(v.Host) + ", on its page."
	}
	return "The strongest " + Where(v.Host) + " has: a smolvm microVM, else a gVisor sandbox" + last + ". You can choose another default on its page."
}

// waiting is a machine that hasn't answered, or couldn't.
func (f *Form) waiting() {
	ui.Show(func() bool { return f.Machine.Err() == "" }, func() { loading(f.Machine) }, func() {
		kit.ErrorBox(func() string {
			return "What " + Where(f.Machine.Host()) + " offers couldn't be read: " + f.Machine.Err()
		})
		kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Ask again", f.Machine.Reload)
	})
}

func sandboxCard(b core.Sandbox, folder string) card {
	c := card{value: b.ID, icon: IsolationIcon(b.ID), label: b.Label, detail: b.Detail, off: !b.Available, warn: !b.Isolated}
	c.detail = Upper(c.detail)
	if folder != "" {
		c.detail = strings.ReplaceAll(c.detail, "its project folder", folder)
	}
	if !b.Available {
		c.detail = "Unavailable: " + cmpOr(strings.TrimSuffix(b.Why, "."), "not on this machine") + "."
		if b.Upgrade != nil {
			c.detail += " One administrator's command makes it available: see below."
		}
	} else if b.Warning != "" {
		c.warning = "Differs here: choose it to see how."
	}
	return c
}

// NoIsolation says what an agent with no sandbox can do. automatic: nobody
// chose that, the machine has no sandbox.
func NoIsolation(m core.Machine, harness string, automatic bool) {
	title := "No isolation"
	if automatic {
		title = "Automatic means no isolation here"
	}
	kit.Note(kit.Warn, icon.AlertTriangle, title,
		"The agent runs as you: it can read and change everything your account can, on that machine and anywhere your account reaches.",
		func() {
			asks := strings.TrimSuffix(cmpOr(AsksOf(m, harness), "It works without asking, and stops at what looks risky"), ".")
			ui.Text(asks + ". You can change that in its settings, under Tools.").Style(s.Opacity(0.9))
			if automatic && m.Chose == "" && len(Upgrades(m, false)) > 0 {
				ui.Text("An administrator's command below would isolate it.").Style(s.FontWeight(s.Medium))
			}
		})
}

// AdminSteps says, for each sandbox that an administrator could make
// available on the machine, the command for them to run and what follows.
// agentyard never runs it. defaults leaves out what Automatic never picks.
func AdminSteps(a *app.App, m *Machine, defaults bool) {
	ui.Dynamic(func() {
		v := m.Get()
		all := Upgrades(v, defaults)
		for i, b := range all {
			title := "How to get " + b.Label + " on " + Where(v.Host)
			if i == 0 {
				if len(all) > 1 {
					title += " (the strongest)"
				}
				kit.Note(kit.Info, icon.CircleHelp, title, "", func() { adminStep(a, v, b) })
				continue
			}
			open := ui.NewSignal(false)
			co := ui.CollapsibleBase(open)
			co.Trigger.Label("Or: "+title).Style(box, kit.Row, s.Gap(8), s.Padding(10), s.FontSize(14), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
				ui.Icon(icon.CircleHelp).Style(kit.I16, s.TextColor(kit.Sky))
				ui.Text("Or: "+title).Style(kit.Grow, s.FontWeight(s.Medium))
				ui.Text(func() string {
					if open.Get() {
						return "hide"
					}
					return "show the command"
				}).Style(kit.Small)
			})
			co.Panel(func(p ui.Element) {
				p.Style(kit.Wide, s.Gap(4), s.Padding(0, 10, 4, 34), s.FontSize(12))
				adminStep(a, v, b)
			})
		}
	})
	// The answer outlives the steps: once they worked there are none.
	ui.Show(func() bool { return m.Host() == "" }, func() { CheckAgainStatus(a) })
}

// adminStep is one: why, the command, and what comes after.
func adminStep(a *app.App, m core.Machine, b core.Sandbox) {
	u, n, win := b.Upgrade, 0, m.OS == "windows"
	step := func(text string) {
		n++
		ui.Text(string(rune('0'+n)) + ". " + text).Style(s.FontWeight(s.Medium))
	}
	why := ""
	if b.Why != "" {
		why = Upper(strings.TrimSuffix(b.Why, ".")) + ". "
	}
	if u.Gives != "" {
		why += "This gives " + strings.TrimSuffix(u.Gives, ".") + "."
	}
	if why != "" {
		ui.Text(why).Style(s.Opacity(0.9)).Selectable()
	}
	prompt := ""
	if win {
		prompt = ", in a Command Prompt opened with Run as administrator"
	}
	step("Someone with administrator rights runs this once on " + Where(m.Host) + prompt + ":")
	kit.CodeBox(u.Command)
	if u.Relogin {
		again := ""
		if m.Host != "" {
			again = " (a new ssh session to " + m.Host + ")"
		}
		step("Log out and back in" + again + ": the group only applies from the next login.")
	}
	if u.Restart {
		step("Restart " + Where(m.Host) + ": it takes effect after a restart.")
	}
	if m.Host != "" {
		prompt = ""
		if win {
			prompt = " (a Command Prompt, not as administrator)"
		}
		step("Then, on " + m.Host + prompt + ", set it up again and restart its daemon:")
		kit.CodeBox(SetupCommand(m))
	} else {
		step("Then set " + Here() + " up again. It restarts the daemon; running agents keep going.")
		CheckAgain(a)
	}
	ui.Text("agentyard never runs an administrator's command itself.").Style(s.Opacity(0.75))
}

// SetupCommand sets another machine up again, typed there.
func SetupCommand(m core.Machine) string {
	dir := strings.TrimPrefix(cmpOr(m.Space, "~/.agentyard"), "~/")
	bin := "~/" + dir + "/bin/agentyard"
	if m.OS == "windows" {
		bin = `%USERPROFILE%\` + dir + `\bin\agentyard.exe`
	}
	return bin + " setup && " + bin + " daemon restart"
}

// CheckAgain is the button that sets this computer up again.
func CheckAgain(a *app.App) ui.Element {
	return kit.BusyButton(kit.Outline, kit.XS, icon.RefreshCw, "Check again", a.Setup.Busy, a.CheckAgain).Style(s.AlignSelf(s.Start))
}

// CheckAgainStatus is how that goes, and what it said.
func CheckAgainStatus(a *app.App) {
	ui.Dynamic(func() {
		switch {
		case a.Setup.Busy.Get():
			ui.Column().Style(box, s.Gap(8), s.Padding(10)).Children(func() {
				ui.Text("Setting "+Here()+" up again").Role(ui.RoleStatus).Style(s.FontSize(14), s.FontWeight(s.Medium))
				ui.Dynamic(func() { SetupSteps(a).Show(true) })
				ui.Text("You can close this: it goes on while agentyard runs.").Style(kit.Small)
			})
		case a.Setup.Err.Get() != "":
			kit.ErrorBox(func() string { return "Couldn't set " + Here() + " up again: " + a.Setup.Err.Get() })
		case a.SetUp.Get().Said != "":
			kit.Note(kit.Info, icon.Info, "", Upper(a.SetUp.Get().Said))
		}
	})
}

// ---- login

// login chooses how the agent signs in to its model. key offers an API key's
// place too.
func (f *Form) login(key bool) {
	m := f.Machine
	// The cards: "" and reuse are one, and none is chosen while it asks. In a
	// space (core.Machine.Space) "" is forward: the login there is its
	// owner's, which has to be chosen.
	choice := ui.NewSignal("")
	usual := func() string {
		if m.Get().Space != "" {
			return "forward"
		}
		return "reuse"
	}
	asks := func() bool { return NeedsLogin(m.Get(), f.Harness.Get(), f.Model.Get(), f.Auth.Get(), m.Loaded()) }
	ui.Watch(func() string {
		switch v := f.Auth.Get(); {
		case asks():
			return ""
		case v == "":
			return usual()
		default:
			return v
		}
	}, func(v, _ string) { choice.Set(v) })
	ui.Watch(choice.Get, func(v, _ string) {
		if v == "" || v == ui.Untrack(usual) && f.Auth.Peek() == "" && !ui.Untrack(asks) {
			return // Default stays unset
		}
		f.Auth.Set(v)
	})
	ui.Show(m.Loaded, func() {
		ui.Dynamic(func() {
			LoginStatus(m.Get(), f.Harness.Get())
			if l := LoginOf(m.Get(), f.Harness.Get()); l != nil && l.Known && !l.Here && !l.Forwarding {
				if host := m.Host(); host != "" && l.CanForward {
					f.allow(host, cmpOr(l.ForwardFrom, Here()))
				}
				on := signInAt(m.Get())
				if on == m.Host() || !l.CanForward { // else this computer has one
					kit.Button(kit.Outline, kit.SM, icon.Login, "Sign in on "+Where(on)+"…", func() { m.a.SignInTo(l.Harness, on, m.Reload) }).Style(s.AlignSelf(s.Start))
				}
			}
		})
		ui.Show(asks, func() {
			ui.Row().Style(kit.Row, s.Gap(6), s.TextColor(kit.Amber)).Children(func() {
				ui.Icon(icon.AlertTriangle).Style(kit.I16)
				ui.Text(func() string {
					if v := m.Get(); v.Space != "" {
						return "Agents on " + v.Host + " don't use " + cmpOr(v.ForwardFrom, Here()) + "'s logins: turn that on, or choose how this agent logs in."
					}
					return "No login to reuse was found on " + Where(m.Host()) + ": sign in there, or choose how this agent logs in."
				}).Style(kit.Grow, s.FontSize(14), s.FontWeight(s.Medium))
			})
		})
		sandboxed := ui.NewMemo(func() bool { return IsolationOf(m.Get(), f.Isolation.Get()) != "none" })
		ui.Dynamic(func() {
			first := false
			cards := loginCards(m.Get(), f.Harness.Get(), sandboxed.Get(), key)
			ui.RadioGroup(func() {
				for _, c := range cards {
					if l := LoginOf(m.Get(), f.Harness.Get()); c.value == "forward" && m.Get().Space == "" && l != nil && l.Forwarding && ui.Untrack(f.Auth.Get) != c.value {
						continue // the first card is that already
					}
					c.off = c.off && ui.Untrack(f.Auth.Get) != c.value
					if el := c.show(choice); !c.off && !first {
						first = true
						f.spot(f.Auth, el)
					}
				}
			}).Label("Login").Style(kit.Wide, s.Gap(6))
		})
		if key {
			ui.Show(func() bool { return f.Auth.Get() == "api_key" }, f.apiKey)
		}
	}, func() { f.waiting() })
}

// signInAt is where a login is made that the machine's agents use by
// themselves: on it, or for a space on this computer.
func signInAt(m core.Machine) string {
	if m.Space != "" {
		return ""
	}
	return m.Host
}

// allow is one step for every agent on a machine that has no login of its
// own: it uses this computer's.
func (f *Form) allow(host, self string) {
	call := f.Machine.a.NewCall()
	kit.Button(kit.Outline, kit.SM, icon.Send, "Use "+self+"'s logins on "+host, func() {
		call.Run(func() error { return f.Machine.a.Core.ForwardLogin(host, true) }, f.Machine.Reload)
	}).Disabled(call.Busy.Get).Style(s.AlignSelf(s.Start))
	kit.ErrorBox(func() string { return call.Err.Get() })
}

func loginCards(m core.Machine, harness string, sandboxed, key bool) []card {
	l := LoginOf(m, harness)
	from := Here()
	if l != nil && l.ForwardFrom != "" {
		from = l.ForwardFrom
	}
	its := "this machine's"
	if m.Host != "" {
		its = "its"
	}
	reuse := card{row: true, value: "reuse", icon: icon.Repeat, label: "Reuse " + its + " login", badge: "default",
		detail: "The login already on the machine it runs on. Nothing is copied."}
	if l != nil && l.Known && !l.Here {
		if l.Forwarding {
			reuse.label = "Use " + from + "'s login"
			reuse.detail = Where(m.Host) + " has none of its own, so there's nothing to sign in to. It keeps a copy of the access token or key, never a refresh token, and gets a new one while " + from + " is connected."
		} else if len(l.Optional) > 0 {
			reuse.detail = "There's none to reuse yet, and it starts at once on a model that needs none. For any other, a start asks you to sign in there first."
		} else {
			reuse.badge, reuse.detail = "", "There's none to reuse yet: a start asks you to sign in there first, then every agent that reuses it has it."
		}
	}
	forward := card{row: true, value: "forward", icon: icon.Send, label: "Login of " + from,
		detail: "The access token or key " + from + " uses, never a refresh token. That machine keeps a copy, and gets a new one while " + from + " is connected."}
	if l == nil || !l.CanForward {
		forward.off = true
		forward.warning = "Not needed here: " + Here() + " is where forwarded logins come from."
		switch {
		case m.Host == "":
		case l == nil || l.ForwardFrom == "":
			forward.warning = "Not available: " + HarnessName(m, harness) + "'s login can't be forwarded. Sign in on " + Where(m.Host) + " and reuse that, or use an API key."
		case m.Forwards && !l.CanForward && !l.Here && l.Detail != "":
			forward.warning = "Not available: " + l.Detail + "."
		case l.Here:
			forward.warning = "Not needed: " + Where(m.Host) + " has a login of its own, which agents there reuse."
		default:
			forward.warning = "Not available: " + from + " has no " + HarnessName(m, harness) + " login to forward."
		}
	} else if m.Host != "" && !l.Forwarding {
		forward.warning = from + " doesn't forward to " + m.Host + " yet, so the agent can't start with it: turn that on above, or for " + m.Host + " in Machines, under Logins."
	}
	if m.Space != "" {
		// The machine's own login is its owner's: never what an agent gets
		// unasked.
		forward.label, forward.badge = "Use "+from+"'s login", "default"
		forward.detail = Where(m.Host) + " keeps a copy of the access token or key, never a refresh token, and gets a new one while " + from + " is connected."
		reuse = card{row: true, value: "reuse", icon: icon.Repeat, label: "Use the login that's on " + m.Host,
			detail: "It's the account's owner's: what this agent does is done and billed as them. Choose it only if they agreed, or if that's you."}
		if l != nil && l.Known && !l.Theirs {
			reuse.off, reuse.warning = true, "Not available: "+m.Host+" isn't signed in to "+HarnessName(m, harness)+"."
		}
		if l != nil && !l.CanForward && l.ForwardFrom != "" {
			forward.warning = "Not available yet: " + from + " has no " + HarnessName(m, harness) + " login. Sign in here, above."
		}
	}
	own := card{row: true, value: "login", icon: icon.Login, label: "Log in once in its window",
		detail: "It asks you to sign in the first time; that login stays with this agent for later starts, and no other agent gets it."}
	if sandboxed && !m.SandboxLogin[HarnessOf(m, harness)] {
		own.off = true
		own.warning = "Not yet in a sandbox: " + HarnessName(m, harness) + "'s own login is kept only without isolation. Reuse a login, forward one, or use an API key."
	}
	instead := "Sign in on " + Where(m.Host) + ", reuse its login, or use an API key."
	if m.Space != "" {
		instead = "Use " + from + "'s login, or an API key."
	}
	if why := m.SharedLogin[HarnessOf(m, harness)]; !sandboxed && why != "" {
		own.off = true
		own.warning = strings.TrimSuffix(why, ".") + ". " + instead
	}
	out := []card{reuse, forward, own}
	if m.Space != "" {
		out = []card{forward, own, reuse}
	}
	if key {
		out = append(out, card{row: true, value: "api_key", icon: icon.Credentials, label: "API key",
			detail: "Billed to an API key of its model's provider, read from where you keep it each start."})
	}
	return out
}

// apiKey is where the API key is kept: never the key. One typed or pasted is
// taken out at once.
func (f *Form) apiKey() {
	ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
		ui.Dynamic(func() {
			m := f.Machine.Get()
			if m.Host == "" {
				return
			}
			where := func() string {
				if f.keptHere() {
					return keyHere
				}
				return keyThere
			}
			at := ui.NewSignal(ui.Untrack(where))
			ui.Watch(where, func(v, _ string) { at.Set(v) })
			ui.Watch(at.Get, func(v, _ string) {
				if v != ui.Untrack(where) {
					f.KeyAt.Set(v)
				}
			})
			ui.RadioGroup(func() {
				RadioCard(at, keyHere, icon.Machine, "Kept on "+cmpOr(m.ForwardFrom, Here()), "Read here each time it's asked for, and forwarded to "+m.Host+", which keeps a copy.", func() bool { return !m.Forwards })
				RadioCard(at, keyThere, icon.Credentials, "Kept on "+m.Host, "Read on "+m.Host+" at each start.", func() bool { return false })
			}).Label("Where the API key is kept").Style(kit.Wide, s.Gap(6))
		})
		in := kit.TextField(f.APIKey, "Where the API key is kept", "keychain:my-api-key")
		f.spot(f.APIKey, in.Element)
		in.Style(kit.Mono, s.FontSize(12)).Invalid(func() bool { return f.keyProblem() != "" })
		ui.Watch(f.APIKey.Get, func(v, _ string) {
			if RawKey(v) {
				f.APIKey.Set("")
				f.tookKey.Set(true)
			} else if v != "" {
				f.tookKey.Set(false)
			}
		})
		ui.Dynamic(func() {
			why := f.keyProblem()
			switch {
			case f.tookKey.Get():
				ui.Text("That looked like the key itself, so it wasn't kept. Store it in your keychain, an environment variable or a file, and write here where that is.").Role(ui.RoleAlert).
					Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			case why != "":
				ui.Text(why).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			default:
				ui.Text("Where the key is kept on " + f.keyOn() + ": keychain:<service>, env:<VAR> or file:<path>. The key itself never goes here or in mesh.yaml.").Style(kit.Small)
			}
		})
	})
}

// Where another machine's agent's API key is kept (Form.KeyAt).
const keyHere, keyThere = "here", "there"

// keptHere: the key of an agent on another machine is on this computer, which
// that machine may use, or was when the form opened.
func (f *Form) keptHere() bool {
	m := f.Machine.Get()
	return m.Host != "" && f.KeyAt.Get() == keyHere && (m.Forwards || f.from.KeyHere)
}

func (f *Form) keyOn() string {
	if f.keptHere() {
		return cmpOr(f.Machine.Get().ForwardFrom, Here())
	}
	return Where(f.Machine.Host())
}

func (f *Form) keyProblem() string {
	if f.Auth.Get() != "api_key" {
		return ""
	}
	return KeyProblem(f.APIKey.Get())
}

// LoginStatus is a harness's login on the machine, in a line.
func LoginStatus(m core.Machine, harness string) {
	l := LoginOf(m, harness)
	name := HarnessName(m, harness)
	if l == nil {
		line(icon.CircleHelp, s.Palette.TextMuted, "agentyard doesn't check "+name+"'s login on "+Where(m.Host)+".")
		return
	}
	text := cmpOr(l.Detail, "no login yet")
	if l.Here {
		text = cmpOr(l.Detail, "a login agents reuse")
	}
	text = name + ": " + text
	note := ui.Column().Style(kit.Wide)
	note.Children(func() {
		switch {
		case l.Here:
			kit.Note(kit.Good, icon.CheckCircle2, "", text)
		case !l.Known:
			kit.Note(kit.Neutral, icon.CircleHelp, "", text)
		case l.Forwarding:
			kit.Note(kit.Info, icon.Send, "", text)
		case len(l.Optional) > 0:
			kit.Note(kit.Neutral, icon.CircleHelp, "", text)
		default:
			kit.Note(kit.Warn, icon.AlertTriangle, "", text)
		}
	})
	if l.More != "" {
		kit.Tip(note, l.More, "")
	}
}

// ---- the harness and its model

func (f *Form) harness() {
	kit.Field{Label: "Agent", Icon: icon.Harness, HintOf: f.otherHarness, Error: func() string {
		if !f.Machine.Loaded() {
			return ""
		}
		if f.comes(f.Harness.Get()) {
			return ""
		}
		return CantRun(f.Machine.Get(), f.Harness.Get(), f.Isolation.Get())
	}}.Show(func() {
		pick := ui.NewSignal(f.Harness.Peek())
		ui.Watch(f.Harness.Get, func(now, _ string) { pick.Set(now) })
		ui.Watch(pick.Get, func(now, _ string) {
			if now != more {
				f.Harness.Set(now)
				return
			}
			f.a.Post(func() { pick.Set(f.Harness.Peek()) })
			f.a.MoreAgents.Set(&app.MoreAgents{Host: f.Machine.Host(), Then: func(name string) {
				f.Harness.Set(name)
				f.Machine.Reload()
			}})
		})
		// Agents that say nothing are agentyard's default. Where the user
		// doesn't have that, a new one says what it is.
		ui.Watch(func() string {
			if f.agent.Get() != "" || f.main != nil || !f.Machine.Loaded() || !harness.Shelved(f.Machine.Get().DefaultHarness) {
				return ""
			}
			return SignedIn(f.Machine.Get())
		}, func(h, _ string) {
			if h != "" && f.Harness.Peek() == "" {
				f.Suggest(h)
			}
		})
		kit.Select(pick, "Agent", func() []kit.Option {
			m := f.Machine.Get()
			says := "the project or your defaults say"
			if f.folderless {
				says = "your defaults say"
			}
			out := []kit.Option{{Label: "Default", Detail: HarnessName(m, "") + ", unless " + says + " otherwise", Icon: icon.Sparkles}}
			if f.main != nil {
				out[0].Label, out[0].Detail = "The same as "+f.main.Address, HarnessName(m, f.main.Harness)
			} else if harness.Shelved(m.DefaultHarness) && f.Harness.Get() != "" {
				out = nil
			}
			for _, h := range m.Harnesses {
				o := kit.Option{Value: h.ID, Label: h.Label, Detail: h.Detail, Icon: icon.Harness}
				if !h.Available && h.ID != f.Harness.Get() {
					o.Disabled = cmpOr(h.Why, "not on this machine")
				}
				out = append(out, o)
			}
			for _, h := range core.HarnessChoices() {
				if f.comes(h.ID) {
					out = append(out, kit.Option{Value: h.ID, Label: h.Label, Detail: h.Detail, Icon: icon.Harness})
				}
			}
			return append(out, kit.Option{Value: more, Label: "More coding agents…", Detail: "add one that isn't here", Icon: icon.Plus})
		})
	})
}

// more is the choice that opens those to add.
const more = "\x00more"

// comes says that the user has the coding agent name, and that the machine,
// another one, gets it with the first agent there that is one.
func (f *Form) comes(name string) bool {
	m := f.Machine.Get()
	is := func(h core.Choice) bool { return h.ID == name }
	return m.Host != "" && name != "" && !slices.ContainsFunc(m.Harnesses, is) && slices.ContainsFunc(core.HarnessChoices(), is)
}

// model takes any ID. Its harness says which it may use only when told to:
// that takes a moment, where the agent runs and with the login there.
func (f *Form) model() {
	name := func() string { return HarnessName(f.Machine.Get(), f.harnessNow(f.Machine.Get(), f.Harness.Get())) }
	listed := func() bool { return f.models.Ready.Get() && f.models.Err.Get() == "" && f.asked() }
	kit.Field{Label: "Model", Icon: icon.Brain, Error: func() string {
		if strings.ContainsAny(strings.TrimSpace(f.Model.Get()), " \t") {
			return "A model ID has no spaces."
		}
		if e := f.models.Err.Get(); e != "" && f.asked() {
			return "Couldn't ask " + name() + ": " + e
		}
		return ""
	}, HintOf: func() string {
		if id := strings.TrimSpace(f.Model.Get()); listed() && id != "" && !slices.ContainsFunc(f.models.Value.Get(), func(c core.Choice) bool { return c.ID == id }) {
			return name() + " doesn't list " + id + " on " + Where(f.Machine.Host()) + ". Check how it's written: some coding agents use another model without a word if they don't know one."
		}
		if listed() {
			return kit.Plural(len(f.models.Value.Get()), "model") + " listed by " + name() + " on " + Where(f.Machine.Host()) + ", with its login there. You can type another ID too."
		}
		first := "Its own default"
		if f.main != nil {
			first = Upper(f.modelDefault())
		}
		return first + ", unless you type a model ID. Ask " + name() + " which it can use with its login on " + Where(f.Machine.Host()) + "."
	}}.Show(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Column().Style(kit.Grow).Children(func() {
				f.spot(f.Model, kit.Combo(f.Model, "Model", "Its own default", func() []kit.Option {
					out := []kit.Option{{Label: "Default", Detail: f.modelDefault(), Icon: icon.Sparkles}}
					if f.asked() {
						for _, c := range f.models.Value.Get() {
							out = append(out, kit.Option{Value: c.ID, Label: c.Label, Detail: c.Detail})
						}
					}
					return out
				}).Element)
			})
			ui.DynamicOn(func() string {
				switch {
				case f.models.Busy.Get():
					return "Asking…"
				case listed():
					return "Ask again"
				}
				return "Ask it"
			}, func(label string) {
				ic := icon.ListPlus
				if label == "Ask again" {
					ic = icon.RotateCw
				}
				kit.BusyButton(kit.Outline, kit.MD, ic, label, f.models.Busy, func() {
					host, h := f.Machine.host.Peek(), f.harnessNow(ui.Untrack(f.Machine.Get), f.Harness.Peek())
					f.modelsOf.Set([2]string{host, h})
					f.models.Fetch(func() ([]core.Choice, error) { return f.a.Core.Models(host, h) })
				})
			})
		})
	})
}

// asked says that the models listed are those of the machine and the harness
// chosen now.
func (f *Form) asked() bool {
	return f.modelsOf.Get() == [2]string{f.Machine.Host(), f.harnessNow(f.Machine.Get(), f.Harness.Get())}
}
