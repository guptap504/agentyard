package browser

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// question is one of a page's. Those of a page that isn't on screen wait, and
// its row says so.
type question struct {
	app.PageQuestion
	x            *page
	reply        func(ok bool, text, secret string)
	text, secret *ui.Signal[string]
	quiet        *ui.Signal[bool] // no more of them; offered from the second on
	more         bool
	done         bool
}

func (b *browser) asks(x *page, q app.PageQuestion, reply func(bool, string, string)) {
	if x.t == nil || x.over || b.ended || x.quiet && q.Kind != "leave" && q.Kind != "login" {
		reply(false, "", "")
		return
	}
	if x.visit != nil {
		x.visit.asked(q, reply)
		return
	}
	q.From = cut(kit.Visible(q.From), 200)
	n := &question{PageQuestion: q, x: x, reply: reply, text: ui.NewSignal(q.First), secret: ui.NewSignal(""), quiet: ui.NewSignal(false), more: x.asked > 0}
	if q.Kind != "leave" && q.Kind != "login" {
		x.asked++
	}
	x.questions = append(x.questions, n)
	x.t.asks.Set(true)
	b.ask()
}

// ask shows the first question of the page on screen, if it has one.
func (b *browser) ask() {
	var q *question
	if b.on != nil {
		if x := b.on.live.Peek(); x != nil && len(x.questions) > 0 {
			q = x.questions[0]
		}
	}
	if q != b.asking.Peek() {
		b.asking.Set(q)
	}
}

// answer answers it, once.
func (q *question) answer(ok bool) {
	if q.done {
		return
	}
	q.done = true
	x := q.x
	x.questions = slices.DeleteFunc(slices.Clone(x.questions), func(y *question) bool { return y == q })
	if q.more && q.quiet.Peek() {
		x.quiet = true
	}
	text, secret := "", ""
	if ok {
		text, secret = q.text.Peek(), q.secret.Peek()
	}
	q.secret.Set("")
	q.reply(ok, text, secret)
	if x.t == nil {
		return
	}
	x.t.asks.Set(len(x.questions) > 0)
	b := x.t.s.b
	b.ask()
	b.tidy()
	if b.on == x.t && b.asking.Peek() == nil {
		x.t.s.focus(toPage)
	}
}

func (q *question) title() string {
	from := cmp.Or(q.From, "This page")
	switch q.Kind {
	case "leave":
		return "Leave " + from + "?"
	case "login":
		return from + " asks for a name and password"
	case "allow":
		return from + " wants to " + q.Text
	}
	return from + " says"
}

// dialogs are the pane's: a page's question, and a folder's name.
func (b *browser) dialogs() {
	ui.Watch(b.a.OpenPage.Get, func(r, _ *app.OpenPage) {
		if r == nil {
			return
		}
		b.a.OpenPage.Set(nil)
		if web(r.URL) && len(r.URL) <= maxURL {
			s := b.of(r.Agent)
			s.open(r.URL, nil)
			s.focus(toPage)
		}
	})

	now := ui.NewSignal[*question](nil) // kept as it closes, for its way out
	ui.Watch(b.asking.Get, func(q, _ *question) {
		if q != nil {
			now.Set(q)
		}
	})
	end := func(ok bool) {
		if q := b.asking.Peek(); q != nil {
			q.answer(ok || q.Kind == "alert")
		}
	}
	with := func(fn func(*question)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(q *question) {
				if q != nil {
					fn(q)
				}
			})
		}
	}
	kit.Dialog{Title: "A question of the page's", Icon: icon.Globe, Width: 460,
		TitleOf: func() string {
			if q := now.Get(); q != nil {
				return q.title()
			}
			return ""
		},
		Body:   with(func(q *question) { q.body(b.a, func() { end(true) }) }),
		Footer: with(func(q *question) { q.buttons(end) }),
	}.Show(kit.Bind(func() bool { return b.asking.Get() != nil }, func(on bool) {
		if !on {
			end(false)
		}
	}))

	kit.Dialog{Title: "A folder's name", Icon: icon.Folder, Width: 380,
		TitleOf: func() string {
			if n := b.naming.Get(); n != nil && n.f != nil {
				return "Rename the folder"
			}
			return "New folder"
		},
		Body: func() {
			ui.DynamicOn(b.naming.Get, func(n *naming) {
				if n == nil {
					return
				}
				in := kit.TextField(n.name, "Folder name", "Folder name").OnSubmit(b.named)
				in.AutoFocus()
			})
		},
		Footer: func() {
			kit.Button(kit.Outline, kit.MD, nil, "Cancel", func() { b.naming.Set(nil) })
			ui.DynamicOn(b.naming.Get, func(n *naming) {
				if n == nil {
					return
				}
				word := "Make folder"
				if n.f != nil {
					word = "Rename"
				}
				kit.Button(kit.Default, kit.MD, nil, word, b.named).Disabled(func() bool { return blank(n.name.Get()) })
			})
		},
	}.Show(kit.Bind(func() bool { return b.naming.Get() != nil }, func(on bool) {
		if !on {
			b.naming.Set(nil)
		}
	}))
}

func (q *question) body(a *app.App, send func()) {
	text := q.Text
	switch q.Kind {
	case "leave":
		text = "What you typed there may be lost."
	case "allow": // the title says it
		text = "The browser asks each time."
	}
	if text != "" {
		kit.Long(kit.Calm(cut(text, 10_000)), kit.Wide)
	}
	switch q.Kind {
	case "prompt":
		in := kit.TextField(q.text, "Your answer", "").OnSubmit(send)
		in.AutoFocus()
	case "login":
		name := kit.TextField(q.text, "Name", "Name")
		name.AutoFocus()
		secret := kit.TextField(q.secret, "Password", "Password").Password(true).OnSubmit(send)
		name.OnSubmit(func() { secret.Focus() })
		if from := q.x.t; from != nil && open(from.at.Peek().URL) {
			ui.Text("This site isn't encrypted: others on the way can read the password.").Style(kit.Wide, s.FontSize(12), s.TextColor(kit.Amber))
		}
	}
	if q.more {
		kit.Checkbox(q.quiet, "No more questions from this page", "Until you load it again.")
	}
}

func (q *question) buttons(end func(bool)) {
	no, yes := "Cancel", "OK"
	switch q.Kind {
	case "alert":
		no = ""
	case "leave":
		no, yes = "Stay", "Leave"
	case "login":
		yes = "Sign in"
	case "allow":
		no, yes = "Don't allow", "Allow"
	}
	if no != "" {
		b := kit.Button(kit.Outline, kit.MD, nil, no, func() { end(false) })
		if q.Kind == "leave" || q.Kind == "allow" {
			b.AutoFocus()
		}
	}
	b := kit.Button(kit.Default, kit.MD, nil, yes, func() { end(true) })
	if q.Kind == "alert" || q.Kind == "confirm" {
		b.AutoFocus()
	}
}

// naming is a folder that gets its name: a new one, with tabs for it, or one
// that's there.
type naming struct {
	s    *tabs
	f    *folder
	tabs []*tab
	name *ui.Signal[string]
}

func (s *tabs) askName(f *folder, ts ...*tab) {
	n := &naming{s: s, f: f, tabs: ts, name: ui.NewSignal("")}
	if f != nil {
		n.name.Set(f.name.Peek())
	}
	s.b.naming.Set(n)
}

func (b *browser) named() {
	n := b.naming.Peek()
	if n == nil || blank(n.name.Peek()) {
		return
	}
	b.naming.Set(nil)
	if n.f != nil {
		n.s.rename(n.f, n.name.Peek())
		return
	}
	n.s.addFolder(n.name.Peek(), slices.DeleteFunc(n.tabs, func(t *tab) bool { return !slices.Contains(n.s.all.Peek(), t) })...)
}

func blank(text string) bool { return strings.TrimSpace(text) == "" }
