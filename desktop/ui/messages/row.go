package messages

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/wire"
)

// whatTrace says what the word is for, where it's met.
const whatTrace = "A trace is a task and every task that came of it."

var heldWords = map[string]string{
	"approval": "needs your approval",
	"accept":   "waits for you to accept it",
	"deferred": "deferred",
	"paused":   "paused",
}

var statusTone = map[string]kit.Tone{"submitted": kit.Info, "awaiting_approval": kit.Warn, "working": kit.Good, "failed": kit.Bad}

// checks is how the combined check went, in words.
var checks = map[string]struct {
	word string
	tone kit.Tone
}{
	wire.CheckRunning: {"checking", kit.Info},
	wire.CheckPassed:  {"checks passed", kit.Good},
	wire.CheckFixing:  {"checks failed, being fixed", kit.Warn},
	wire.CheckFailed:  {"checks failed", kit.Bad},
	wire.CheckNotRun:  {"not checked", kit.Neutral},
}

func count(n int) string { return strconv.Itoa(n) }

func status(t core.Task) string { return strings.ReplaceAll(t.Status, "_", " ") }

func name(who string) string {
	if who == you {
		return "You"
	}
	return who
}

func at(stamp string) time.Time { t, _ := time.Parse(time.RFC3339, stamp); return t }

// of is a binding of a task's, which keeps its zero value once it's gone.
func of[T any](v *view, id string, fn func(core.Task) T) func() T {
	return func() T { return fn(v.tasks.Get().by[id]) }
}

// row is a task: a line, which opens to its whole message and reply.
func (v *view) row(id string) {
	on := func() bool { return v.isOpen(id) }
	paused := func() bool {
		x := v.tasks.Get()
		t := x.by[id]
		return t.Trace != "" && x.paused[t.Trace] && section(t) != finished
	}
	asks := of(v, id, func(t core.Task) bool { return t.Held == "approval" || t.Held == "accept" })
	ui.Column().Role(ui.RoleGroup).Label("Task "+id).Style(kit.Wide, s.Radius(10), s.BorderWidth(1), s.Background(kit.InputFill), s.Dynamic(func() s.Attr {
		if asks() {
			return s.BorderColor(s.Hex("#f59e0b66"))
		}
		return s.BorderColor(kit.Hairline)
	})).Children(func() {
		ui.ButtonBase().Label("Details of "+id).Expanded(on).OnClick(func() {
			v.list.HoldPlace() // the line stays under the pointer
			v.set(id, !ui.Untrack(on))
		}).Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(8), s.Padding(8, 12), s.MinHeight(38), s.Radius(10), s.FontSize(14)).Children(func() {
			ui.Icon(icon.ChevronRight).Style(kit.I14, kit.Muted, s.Dynamic(func() s.Attr {
				if on() {
					return s.Rotate(90)
				}
				return s.Attr{}
			}))
			t := v.tasks.Peek().by[id] // who it's from and to never changes
			v.who(t.From, func() string { return t.From })
			ui.Icon(icon.ArrowRight).Style(kit.I14, kit.Muted)
			v.who(t.To, func() string { // the instance that has it, while that runs
				if at := config.InstanceAt(t.To, v.tasks.Peek().by[id].Instance); v.a.PeekAgent(at) != nil {
					return at
				}
				return t.To
			})
			ui.DynamicOn(of(v, id, func(t core.Task) [2]string { return [2]string{t.Status, t.Held} }), func(x [2]string) {
				ui.Row().Style(kit.Row, s.Gap(6), s.NoShrink(true)).Children(func() {
					kit.Badge(statusTone[x[0]], strings.ReplaceAll(x[0], "_", " "))
					if x[1] != "" {
						kit.Badge(kit.Neutral, cmp.Or(heldWords[x[1]], x[1])).Style(s.Background(kit.Pill), s.TextColor(kit.Black))
					}
				})
			})
			ui.Show(of(v, id, func(t core.Task) bool { return t.Queued == "reply" }), func() {
				kit.Badge(kit.Neutral, "reply waits").Tooltip("It's typed into " + name(t.From) + " once that agent can take it.")
			})
			ui.DynamicOn(of(v, id, func(t core.Task) [2]string { return [2]string{t.Check, t.CheckNote} }), func(x [2]string) {
				if c, ok := checks[x[0]]; ok {
					kit.Badge(c.tone, c.word).Style(s.NoShrink(true)).Tooltip(cmp.Or(kit.Calm(x[1]), "agentyard runs the checks of what changed, and of "+name(t.From)+"."))
				}
			})
			ui.Show(paused, func() {
				kit.Badge(kit.Neutral, "trace paused").Style(s.Background(s.Transparent), s.BorderColor(s.Palette.Border)).Tooltip(whatTrace + " Nothing more is delivered in it until it's resumed.")
			})
			ui.Text(func() string {
				if on() {
					return ""
				}
				return kit.Calm(v.tasks.Get().by[id].Message)
			}).Style(kit.One, kit.Grow, kit.Muted)
			ui.Row().Style(kit.Row, s.Gap(4), s.NoShrink(true), kit.Small).Tooltip(of(v, id, func(t core.Task) string {
				tip := "Sent " + kit.FullTime(at(t.Created))
				if t.Updated != "" && t.Updated != t.Created {
					tip += ", last change " + kit.FullTime(at(t.Updated))
				}
				return tip
			})).Children(func() {
				ui.Icon(icon.Clock).Style(kit.I12)
				ui.Text(func() string {
					t := v.tasks.Get().by[id]
					when := t.Created
					if section(t) == finished {
						when = cmp.Or(t.Updated, t.Created)
					}
					text := kit.Ago(at(when), v.now())
					if t.ElapsedS > 0 {
						text += " · " + kit.Span(time.Duration(t.ElapsedS)*time.Second)
					}
					return text
				}).Style(s.SingleLine(true))
			})
			ui.Show(of(v, id, func(t core.Task) bool { return t.Queued != "" }), func() { v.sendNow(id) })
			ui.Show(of(v, id, func(t core.Task) bool { return section(t) == finished }), func() {
				kit.IconButton(kit.XS, icon.X, "Remove from the list", "", func() { v.forget(id) })
			})
		})
		ui.Show(on, func() { v.detail(id) })
	})
}

// sendNow is the button that types a queued message, or reply, in at once.
func (v *view) sendNow(id string) {
	busy := ui.NewSignal(false)
	to := func() string {
		if t := v.tasks.Get().by[id]; t.Queued == "reply" {
			return t.From
		} else {
			return t.To
		}
	}
	kit.BusyButton(kit.Outline, kit.XS, icon.Send, "Send now", busy, func() {
		busy.Set(true)
		app.Go(v.a, func() (string, error) { return v.a.Core.SendNow(id) }, func(note string, err error) {
			busy.Set(false)
			switch {
			case err != nil:
				v.a.Fail("Sending "+id+" now", err)
			case note != "":
				v.a.Hint("Sent "+id, note)
			}
		})
	}).Label("Send " + id + " now").Style(s.NoShrink(true)).Tooltip(func() string {
		return "Types it into " + to() + " now, even while that agent is busy. What you've left typed there goes with it."
	})
}

// who is an agent's name, which goes to it.
func (v *view) who(address string, at func() string) {
	if address == you || v.a.PeekAgent(address) == nil {
		ui.Text(name(address)).Style(s.FontWeight(s.Medium), s.SingleLine(true), s.NoShrink(true))
		return
	}
	ui.ButtonBase().Label("Go to "+address).OnClick(func() { v.a.ShowAgent(at()) }).Style(s.Radius(4), s.NoShrink(true), s.Hover(s.Underline(true))).Children(func() {
		ui.Text(address).Style(s.FontWeight(s.Medium), s.SingleLine(true))
	})
}

// detail is an open row's: the whole message, the reply or what went wrong,
// and what can be done. The list has the message's start; the rest is read
// as it opens, and again as the task changes.
func (v *view) detail(id string) {
	a := v.a
	full := v.full[id]
	if full == nil {
		full = app.NewLoad(a, func() (core.Task, error) { return a.Core.Task(id) })
		v.full[id] = full
	}
	a.Post(full.Reload)
	ui.Watch(of(v, id, func(t core.Task) string { return t.Status + " " + t.Held + " " + t.Updated }), func(string, string) { a.Post(full.Reload) })

	type shown struct {
		core.Task
		whole bool // else its message may be cut
	}
	task := ui.NewMemoFunc(func() shown {
		t := v.tasks.Get().by[id]
		if !full.Ready.Get() {
			return shown{t, false}
		}
		f := full.Value.Get()
		// What it is now is the list's to say, which may be newer.
		f.Check, f.CheckNote = t.Check, t.CheckNote
		f.Status, f.Held, f.PeerState = t.Status, t.Held, cmp.Or(t.PeerState, f.PeerState)
		return shown{f, true}
	}, func(shown, shown) bool { return false })

	ui.Column().Style(kit.Wide, s.Gap(12), s.Padding(8, 12, 12, 12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline)).Children(func() {
		ui.Show(func() bool { return full.Err.Get() != "" }, func() {
			kit.ErrorBox(func() string { return "The whole message can't be read: " + full.Err.Get() })
			kit.BusyButton(kit.Outline, kit.XS, icon.RefreshCw, "Try again", full.Busy, full.Reload).Style(s.AlignSelf(s.Start))
		})
		type message struct {
			text, when   string
			plain, whole bool
		}
		ui.DynamicOn(func() message {
			t := task.Get()
			return message{t.Message, t.Created, t.Held != "" || t.From == you, t.whole}
		}, func(m message) {
			block("Message", m.when, kit.Neutral, func() {
				if m.plain {
					kit.Long(kit.Visible(m.text), kit.Wide, s.FontSize(14), s.FontFeatures("liga=0,calt=0"))
				} else {
					v.markdown(m.text, task.Peek().From, task.Peek().To)
				}
				if !m.whole {
					ui.Text(func() string {
						if full.Err.Get() != "" {
							return "This may be only its start."
						}
						return "Reading the rest…"
					}).Style(kit.Small)
				}
			})
		})
		type reply struct {
			on, bad                                  bool
			when, summary, breaking, deviations, err string
			facts                                    [3]string
			canceled                                 bool
		}
		ui.DynamicOn(func() reply {
			t := task.Get()
			r := reply{when: t.Updated, err: t.Error, bad: t.Error != "", canceled: t.Status == "canceled"}
			if section(t.Task) != finished || t.Summary == "" && t.Artifacts == nil {
				return r
			}
			r.on, r.summary = true, t.Summary
			if x := t.Artifacts; x != nil {
				r.breaking, r.deviations = x.Breaking, x.Deviations
				r.facts = [3]string{x.Commit, strings.Join(x.Files, ", "), x.Tests}
				if x.Branch != "" && x.Commit != "" {
					r.facts[0] += " on " + x.Branch
				} else if x.Branch != "" {
					r.facts[0] = "\x00" + x.Branch
				}
			}
			return r
		}, func(r reply) {
			if !r.on && !r.bad {
				return
			}
			ui.Column().Style(kit.Wide, s.Gap(12)).Children(func() {
				if r.on {
					block("Reply", r.when, kit.Good, func() {
						if r.summary != "" {
							v.markdown(r.summary, task.Peek().To, task.Peek().From)
						}
						if r.breaking != "" {
							kit.Long("Breaking: "+kit.Calm(r.breaking), s.FontSize(14), s.TextColor(kit.Red))
						}
						if r.deviations != "" {
							kit.Long("Done differently: "+kit.Calm(r.deviations), s.FontSize(14), s.TextColor(kit.Amber))
						}
						for i, label := range []string{"Commit", "Files", "Tests"} {
							text := r.facts[i]
							if text == "" {
								continue
							}
							if b, ok := strings.CutPrefix(text, "\x00"); ok {
								label, text = "Branch", b
							}
							ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(12), s.FontSize(12)).Children(func() {
								ui.Text(label).Style(kit.Muted, s.Width(72), s.NoShrink(true))
								ui.Column().Style(kit.Grow).Children(func() { kit.Long(kit.Visible(text), kit.Mono) })
							})
						}
					})
				}
				if r.bad {
					label := "Failed"
					if r.canceled {
						label = "Cancelled"
					}
					block(label, r.when, kit.Bad, func() {
						kit.Long(kit.Calm(r.err), s.FontSize(14), s.TextColor(kit.Red))
					})
				}
			})
		})
		ui.DynamicOn(func() [2]string { t := task.Get(); return [2]string{t.Check, t.CheckNote} }, func(x [2]string) {
			if c, ok := checks[x[0]]; ok && x[1] != "" {
				block("Checked by agentyard", "", c.tone, func() { kit.Long(kit.Visible(x[1]), s.FontSize(14)) })
			}
		})
		ui.Show(func() bool { return section(task.Get().Task) == open }, func() {
			ui.Text(func() string { return cmp.Or(task.Get().PeerState, "No reply yet.") }).Style(kit.Small)
		})
		v.actions(id, func() bool { return full.Ready.Get() && full.Err.Get() == "" })
	})
}

var look = &markdown.Theme{FontSize: 14, CodeFont: kit.MonoFamily, Link: kit.Sky, LinkUnderline: true}

// markdown is a text of an agent's, laid out; as it is, when that would hold
// the window up. Its links are of agents.
func (v *view) markdown(text string, agents ...string) {
	text = kit.Calm(text)
	if !heavy(text) {
		markdown.View(text, &markdown.Options{PreserveLineBreaks: true, Theme: look, LinkMenu: v.a.LinkMenu(agents...), OnLink: func(url string) bool {
			if strings.HasPrefix(url, "#") {
				return false // a heading or a footnote of its own
			}
			v.a.OpenLink(url)
			return true
		}})
		return
	}
	ui.Text("Shown as plain text: it's too large to lay out.").Style(kit.Small)
	kit.Long(text, kit.Wide, s.FontSize(14))
}

// heavy says that laying a Markdown text out would take seconds: a long one,
// a large table, or lists or quotes nested out of all reason.
func heavy(text string) bool {
	if len(text) > 256<<10 {
		return true
	}
	wide, rows := 0, 0 // a table has its widest row's cells in each
	for line := range strings.Lines(text) {
		if n := strings.Count(line, "|"); n > 0 {
			wide, rows = max(wide, n), rows+1
		}
		if rest := strings.TrimLeft(line, " \t>-+*"); len(line)-len(rest) > 200 && strings.TrimSpace(rest) != "" {
			return true
		}
	}
	return wide*rows > 5000
}

func block(label, when string, tone kit.Tone, fn func()) {
	bar := s.BorderColor(s.Palette.Border)
	switch tone {
	case kit.Good:
		bar = s.BorderColor(s.Hex("#10b98180"))
	case kit.Bad:
		bar = s.BorderColor(s.Hex("#ef444480"))
	}
	ui.Column().Role(ui.RoleGroup).Label(label).Style(kit.Wide, s.Gap(4), s.PaddingLeft(10), s.BorderWidth(0, 0, 0, 2), s.Radius(0), bar).Children(func() {
		ui.Row().Style(kit.Row, s.Gap(8), s.FontSize(11), kit.Muted).Children(func() {
			ui.Text(label).Style(s.FontWeight(s.Medium))
			if when != "" {
				ui.Text(kit.FullTime(at(when)))
			}
		})
		fn()
	})
}

// actions are what can be done with a task. One is only approved or accepted
// once all of its message is there to read.
func (v *view) actions(id string, read func() bool) {
	a, call := v.a, v.a.NewCall()
	do := func(fn func(string) error) func() {
		return func() { call.Run(func() error { return fn(id) }, nil) }
	}
	yes := func(label string, fn func(string) error) {
		kit.BusyButton(kit.Default, kit.XS, icon.Check, label, call.Busy, do(fn)).Disabled(func() bool { return call.Busy.Get() || !read() })
	}
	kit.ErrorBox(call.Err.Get)
	ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(6)).Children(func() {
		ui.DynamicOn(of(v, id, func(t core.Task) string { return t.Held }), func(held string) {
			if held != "approval" && held != "accept" && held != "deferred" {
				return
			}
			ui.Row().Style(kit.Row, s.Gap(6)).Children(func() {
				switch held {
				case "approval":
					yes("Approve", a.Core.Approve)
					kit.Button(kit.Outline, kit.XS, icon.X, "Deny", do(a.Core.Deny)).Disabled(call.Busy)
				case "accept":
					yes("Accept", a.Core.Accept)
					kit.Button(kit.Outline, kit.XS, nil, "Later", do(a.Core.Defer)).Disabled(call.Busy)
				case "deferred":
					yes("Accept", a.Core.Accept)
				}
			})
		})
		type trace struct {
			id     string
			paused bool
		}
		ui.DynamicOn(func() trace {
			x := v.tasks.Get()
			t := x.by[id]
			if section(t) == finished {
				return trace{}
			}
			return trace{t.Trace, x.paused[t.Trace]}
		}, func(tr trace) {
			if tr.id == "" {
				return
			}
			ui.Row().Style(kit.Row, s.Gap(6)).Children(func() {
				on := func(fn func(string) ([]string, error)) func() {
					return func() { call.Run(func() error { _, err := fn(tr.id); return err }, nil) }
				}
				if tr.paused {
					kit.Button(kit.Ghost, kit.XS, icon.Play, "Resume trace", on(a.Core.Resume)).Disabled(call.Busy)
				} else {
					kit.Button(kit.Ghost, kit.XS, icon.Pause, "Pause trace", on(a.Core.Pause)).Disabled(call.Busy).Tooltip(whatTrace + " Nothing more is delivered in it until it's resumed.")
				}
				kit.Button(kit.Ghost, kit.XS, icon.Zap, "Kill trace", func() {
					a.Confirm(app.Confirm{Title: "Kill this trace?", Body: whatTrace + " Those still open are cancelled. The agents keep running.", Action: "Kill", Danger: true, Run: on(a.Core.Kill)})
				}).Style(s.TextColor(kit.Red)).Disabled(call.Busy)
			})
		})
		ui.Spacer()
		ui.Text(of(v, id, func(t core.Task) string {
			if t.Trace != "" {
				return id + " · " + t.Trace
			}
			return id
		})).Selectable().Style(kit.Mono, s.FontSize(11), kit.Muted, s.SingleLine(true))
	})
}
