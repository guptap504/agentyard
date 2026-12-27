package agent

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/state"
)

func reasonOf(x *core.Agent) state.Reason {
	if x.StateReason == nil {
		return ""
	}
	return state.Reason(*x.StateReason)
}

// signIn is the question when an agent, or a machine's harness, has no login
// that can be used (App.SignIn).
func (v *view) signIn() {
	a := v.a
	now := ui.NewSignal[*app.SignIn](nil) // kept as it closes, for its way out
	open := follow(func() bool { return a.SignIn.Get() != nil }, func(on bool) {
		if q := a.SignIn.Peek(); !on && q != nil {
			q.Cancel()
		}
	})
	ui.Watch(a.SignIn.Get, func(q, _ *app.SignIn) {
		if q != nil {
			now.Set(q)
		}
	})
	with := func(fn func(*app.SignIn)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(q *app.SignIn) {
				if q != nil {
					fn(q)
				}
			})
		}
	}
	kit.Dialog{Title: "Sign in", Icon: icon.Login, Width: 680,
		// Esc and a click beside it are the terminal's while it's there.
		Keep: func() bool { q := a.SignIn.Peek(); return q != nil && q.Run.Peek() != nil && !q.Run.Peek().Exited },
		TitleOf: func() string {
			q := now.Get()
			if q == nil {
				return ""
			}
			n := q.Need.Get()
			if q.Run.Get() != nil {
				return "Sign in to " + n.Label + " on " + n.Where()
			}
			return n.Title()
		},
		DescriptionOf: func() string {
			q := now.Get()
			switch {
			case q == nil:
				return ""
			case q.Run.Get() != nil:
				return q.Run.Get().Then
			case q.Agent != "":
				return q.Agent + " is set to reuse that login, so it can't start yet. Sign in and it starts by itself."
			}
			return "Agents that reuse it can't start without it."
		},
		Body: with(func(q *app.SignIn) {
			ui.DynamicOn(func() bool { return q.Run.Get() != nil }, func(run bool) {
				if run {
					signInTerm(a, q)
				} else {
					signInChoice(q)
				}
			})
		}),
		Pinned: with(func(q *app.SignIn) {
			installing(a, q)
			ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
				ui.Show(func() bool { return q.Said.Get() != "" || q.Call.Err.Get() != "" }, func() {
					ui.Column().Style(kit.Wide, s.Gap(8), s.Padding(10, 16)).Children(func() {
						ui.DynamicOn(q.Said.Get, func(t string) {
							if t != "" {
								kit.Note(kit.Warn, icon.TriangleAlert, "", t)
							}
						})
						kit.ErrorBox(q.Call.Err.Get)
					})
				})
			})
		}),
		Footer: with(v.signInFooter),
	}.Show(open)
}

func signInChoice(q *app.SignIn) {
	ui.DynamicOn(func() string { n := q.Need.Get(); return n.Text("") + n.Command + n.Instead }, func(string) {
		n := q.Need.Peek()
		ui.Column().Style(kit.Wide, s.Gap(16)).Children(func() {
			if n.Detail != "" {
				ui.Text(forms.Upper(kit.Visible(n.Detail))).Style(kit.Wide, s.FontSize(14)).Selectable()
			}
			part := func(title, text string, more func()) {
				kit.Card(func() {
					ui.Column().Style(kit.Wide, s.Gap(6)).Children(func() {
						ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
						ui.Text(text).Style(kit.Wide, kit.Small)
						if more != nil {
							more()
						}
					})
				}).Style(kit.Wide)
			}
			if n.CanHere() {
				text := "Every agent that reuses this login gets it. It's " + n.Label + "'s own sign-in, run as you in a terminal here; agentyard only looks whether there's a login after."
				if n.NotInstalled {
					text += " " + n.Label + " isn't installed there yet, so agentyard installs it first, which takes about a minute."
				}
				part("Sign in on "+n.Where(), text, func() {
					if len(n.Pick) > 0 {
						kit.Field{Label: "Provider"}.Show(func() {
							kit.Select(q.Pick, "Provider", func() []kit.Option {
								var out []kit.Option
								for _, p := range n.Pick {
									out = append(out, kit.Option{Value: p.ID, Label: p.Label})
								}
								return out
							})
						})
					}
					if n.Command != "" && len(n.Pick) == 0 {
						ui.Text("Or in a terminal of yours, and this goes on by itself:").Style(kit.Small)
						kit.CodeBox(kit.Visible(n.Command))
					}
				})
			} else {
				part("It can't be signed in to from here", forms.Upper(kit.Visible(n.Instead))+".", nil)
			}
			switch {
			case q.Agent == "":
			case n.CanAgent():
				part("Or for this agent only", n.AgentHow+" "+q.Agent+" keeps that login over restarts and rebuilds; no other agent gets it. Its mesh.yaml entry says so (mode: login).", nil)
			case n.AgentWhy != "":
				part("Not for this agent only", forms.Upper(n.AgentWhy)+".", nil)
			}
			if g := signin.Group(n.Places, "", n.OS); len(g) > 0 {
				ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
					ui.Text("Looked for a login in").Style(kit.Small)
					ui.Column().Role(ui.RoleList).Label("Looked for a login in").Style(kit.Wide, s.Gap(2)).Children(func() {
						for _, p := range g {
							ui.Text(kit.Visible(p)).Role(ui.RoleListItem).Style(kit.Wide, kit.Mono, s.FontSize(12), kit.Muted).Selectable()
						}
					})
				})
			}
		})
	})
}

// installing says how far the harness's installation is that comes before its
// sign-in.
func installing(a *app.App, q *app.SignIn) {
	ui.DynamicOn(func() bool {
		return q.Call.Busy.Get() && !q.Began.Get().IsZero() && q.Need.Get().NotInstalled && q.Run.Get() == nil
	}, func(on bool) {
		if !on {
			return
		}
		n, began := q.Need.Peek(), q.Began.Peek()
		ui.Column().Style(kit.Wide, s.Gap(8), s.Padding(10, 16)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				kit.Spinner(16)
				ui.Text("Installing " + n.Label + " on " + n.Where() + ", then its sign-in opens here…").Role(ui.RoleStatus).Style(s.FontSize(14))
			})
			ui.Dynamic(func() {
				var steps forms.Steps
				for _, e := range a.Progress.Get() {
					if e.Agent == n.Label && e.Op == progress.OpSetup && !e.Time.Before(began) {
						steps = steps.With(e)
					}
				}
				if len(steps) > 0 {
					steps.Show(true)
				}
			})
		})
	})
}

func signInTerm(a *app.App, q *app.SignIn) {
	t := q.Term
	if t == nil {
		return
	}
	ui.Box().Label("Sign-in terminal").Style(kit.Wide, s.Height(380), s.Radius(8), s.BorderWidth(1), s.BorderColor(kit.Ring), s.Overflow(s.Clip)).Children(t.View)
	ui.Watch(func() bool { return a.Dark.Get() || a.TermDark.Get() }, func(on, _ bool) { t.SetDark(on) })
	ui.Watch(a.TermSize.Get, func(n, _ float32) { t.SetSize(n) })
	mods, key := a.Keys.Of(keys.CloseWindow) // with the keyboard on the button, too
	ui.Shortcut(mods, key, q.Again)
	t.SetShown(true)
	t.Focus()
}

func (v *view) signInFooter(q *app.SignIn) {
	ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8), s.Justify(s.End)).Children(func() {
		ui.DynamicOn(func() int {
			switch {
			case q.Failed():
				return 2
			case q.Run.Get() != nil:
				return 1
			}
			return 0
		}, func(at int) {
			switch at {
			case 1:
				kit.KeyButton(kit.Outline, kit.MD, icon.X, "Stop signing in", v.a.Keys.Label(keys.CloseWindow), q.Again)
			case 2:
				kit.Button(kit.Ghost, kit.MD, nil, "Cancel", q.Cancel)
				kit.Button(kit.Default, kit.MD, nil, "Back", q.Again).AutoFocus()
			default:
				ui.DynamicOn(func() [2]string { n := q.Need.Get(); return [2]string{n.Instead, n.AgentHow + n.AgentWhy} }, func([2]string) {
					n := q.Need.Peek()
					kit.Button(kit.Ghost, kit.MD, nil, "Cancel", q.Cancel)
					look := kit.Button(kit.Ghost, kit.MD, icon.RefreshCw, "Look again", q.LookAgain).Disabled(q.Call.Busy)
					if q.Agent != "" && n.CanAgent() {
						kit.Button(kit.Outline, kit.MD, nil, "Sign in for this agent only", q.ForAgent).Disabled(q.Call.Busy)
					}
					if n.CanHere() {
						kit.BusyButton(kit.Default, kit.MD, nil, "Sign in on "+n.Where(), q.Call.Busy, q.Here).AutoFocus()
					} else {
						look.AutoFocus()
					}
				})
			}
		})
	})
}

// loginNote is on the page of an agent whose start waits for a login, or
// ended because its login was refused.
func (v *view) loginNote(agent string) {
	ui.DynamicOn(app.OfAgent(v.a, agent, func(x *core.Agent) string {
		if x.State != state.Error || reasonOf(x) != state.ReasonLoginRefused {
			return ""
		}
		return x.StartError
	}), func(why string) {
		x := v.a.PeekAgent(agent)
		if why == "" || x == nil {
			return
		}
		ui.Column().Style(kit.Wide, s.Margin(0, 0, 16, 0)).Children(func() {
			kit.Note(kit.Warn, icon.Login, "The login "+x.Name+" reuses was refused", kit.Visible(forms.Upper(why)), func() {
				kit.Button(kit.Outline, kit.XS, nil, "Sign in again…", func() {
					v.a.SignInAgain(x.Harness, app.Host(x.Card), func() { v.a.Restart(agent) })
				}).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
			})
		})
	})
	ui.DynamicOn(app.OfAgent(v.a, agent, func(x *core.Agent) string {
		if x.State != state.Error || reasonOf(x) != state.ReasonNoLogin {
			return ""
		}
		return x.StartError
	}), func(why string) {
		if why == "" {
			return
		}
		title, rest, _ := strings.Cut(why, ". ")
		ui.Column().Style(kit.Wide, s.Margin(0, 0, 16, 0)).Children(func() {
			kit.Note(kit.Warn, icon.Login, kit.Visible(title), kit.Visible(rest), func() {
				ui.Text("It starts by itself once the login is there.").Style(kit.Wide)
				kit.Button(kit.Outline, kit.XS, nil, "Sign in…", func() { v.a.SignInFor(agent) }).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
			})
		})
	})
}

// loginStrip is under the header of an agent at its own sign-in screen, and
// of one that was signed in to there though it's set to reuse the machine's
// login.
func (v *view) loginStrip(agent string) {
	a := v.a
	hid := ui.NewSignal(core.Pref(a.Core, "own-login", map[string]bool{})[agent])
	hide := func(on bool) {
		m := core.Pref(a.Core, "own-login", map[string]bool{})
		if m[agent] == on {
			return
		}
		if m[agent] = on; !on {
			delete(m, agent)
		}
		core.SetPref(a.Core, "own-login", m)
		hid.Set(on)
	}
	type what struct {
		asks, refused, own bool
		signIn, ended      string
	}
	is := app.OfAgent(a, agent, func(x *core.Agent) what {
		return what{x.Running && reasonOf(x) == state.ReasonSignIn, x.Running && reasonOf(x) == state.ReasonLoginRefused, x.Running && x.OwnLogin,
			map[bool]string{true: x.SignIn}[x.State != state.Building && x.State != state.Starting], // it has no window till then
			map[bool]string{true: x.LoginEnded}[x.Running]}
	})
	ui.Watch(func() bool { return is().own }, func(own, _ bool) {
		if !own && a.PeekAgent(agent) != nil && a.PeekAgent(agent).Running {
			hide(false) // another one is asked about again
		}
	})
	ui.DynamicOn(func() what {
		w := is()
		w.own = w.own && !hid.Get()
		return w
	}, func(w what) {
		x := a.PeekAgent(agent)
		switch {
		case x == nil:
		case w.asks, x.Running && w.signIn != "":
			said := " waits for you to sign in, in its window below."
			if !w.asks {
				said = " isn't signed in yet: do that before you ask it anything."
			}
			kit.Strip(kit.Info, func() {
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(x.Name+said).Style(s.FontWeight(s.Medium), kit.Wide)
					if w.signIn != "" {
						ui.Text(w.signIn).Style(kit.Wide)
					}
					ui.Text("That login is for this agent alone: no other agent gets it.").Style(s.Opacity(0.8))
				})
			})
		case w.ended != "":
			whose := w.ended
			here := false
			for _, l := range a.Snap.Peek().Links {
				here = here || l.Self == w.ended
			}
			if here {
				whose = forms.Here()
			}
			kit.Strip(kit.Warn, func() {
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(x.Name+" uses "+whose+"'s login, and that has ended.").Style(s.FontWeight(s.Medium), kit.Wide)
					ui.Text("Sign in again on " + whose + ", not in the window below. " + x.Name + " has the new login within a minute; then ask it again.").Style(s.Opacity(0.8))
				})
				if here {
					kit.Button(kit.Outline, kit.XS, nil, "Sign in again…", func() { a.SignInAgain(x.Harness, "", func() {}) })
				}
			})
		case w.refused:
			kit.Strip(kit.Warn, func() {
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text("The login "+x.Name+" reuses was refused.").Style(s.FontWeight(s.Medium), kit.Wide)
					ui.Text("Sign in again on the machine that has it, for every agent that reuses it. One made in the window below is for this agent alone.").Style(s.Opacity(0.8))
				})
				kit.Button(kit.Outline, kit.XS, nil, "Sign in again…", func() { a.SignInAgain(x.Harness, app.Host(x.Card), func() { a.Restart(agent) }) })
			})
		case w.own:
			kit.Strip(kit.Info, func() {
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					ui.Text(x.Name+" was signed in to in its window. No other agent gets that login.").Style(s.FontWeight(s.Medium), kit.Wide)
					ui.Text("It's still set to reuse the login of the machine it runs on. Keep this one for it alone, or sign in on that machine too.").Style(s.Opacity(0.8))
				})
				kit.Button(kit.Outline, kit.XS, nil, "For this agent only", func() {
					a.Act("Keeping "+agent+"'s login", func() error { return a.Core.OwnLogin(agent, x.Harness) }, func() { hide(true) })
				})
				kit.Button(kit.Outline, kit.XS, nil, "Sign in there too…", func() { a.SignInTo(x.Harness, app.Host(x.Card), func() { hide(true) }) })
				kit.IconButton(kit.XS, icon.X, "Not now", "", func() { hide(true) })
			})
		}
	})
}

// ofLogin: what holds x is its login, which loginNote says.
func ofLogin(x *core.Agent) bool {
	r := reasonOf(x)
	return r == state.ReasonNoLogin || r == state.ReasonLoginRefused
}
