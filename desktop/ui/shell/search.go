package shell

import (
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// texts is the search of a project's files for a text: the last agent's,
// whose text, options and answer stay for the next time it's opened.
type texts struct {
	at                 app.Place
	query              string
	exact, word, regex bool              // the options: capitals count, whole words, a regular expression
	asked              control.FileQuery // what found answers
	found              control.FileFound
	err                string
	busy               bool // an answer is on its way
	seq                int  // counts the searches asked for: an answer to an earlier one is dropped
	answers            int  // counts those that came
	// For the goroutine that searches: the search that's still wanted, and
	// whether the project's files are to be listed anew for it.
	latest atomic.Int64
	fresh  atomic.Bool
}

// typingPause is how long a key waits for the next one before its search is
// asked for: fewer are begun only to be ended.
var typingPause = 80 * time.Millisecond

// findInFiles is ⌘⇧F: a text in the files of the project of the agent on
// screen, found as it's typed, and the line chosen opened in the editor.
func (sh *Shell) findInFiles() {
	a := sh.a
	if sh.text == nil {
		sh.text = &texts{}
	}
	x := sh.text
	turn := ui.NewSignal(0) // x changed
	changed := func() { turn.Set(turn.Peek() + 1) }
	answers := ui.NewSignal(x.answers)
	q := ui.NewSignal(x.query)
	exact, word, regex := ui.NewSignal(x.exact), ui.NewSignal(x.word), ui.NewSignal(x.regex)

	// end lets go of the search under way; tell does so where it runs too,
	// which the next search does by itself.
	end := func(tell bool) {
		x.seq++
		x.latest.Store(int64(x.seq))
		was := x.busy
		x.busy = false
		if at, seq := x.at, x.seq; was && tell {
			app.Go(a, func() (struct{}, error) {
				if x.latest.Load() == int64(seq) { // none was asked for since
					_, _ = a.Core.FileSearch(at.Agent, at.Look, control.FileQuery{}, false)
				}
				return struct{}{}, nil
			}, func(struct{}, error) {})
		}
	}
	ask := func() {
		query := control.FileQuery{Text: x.query, Case: x.exact, Word: x.word, Regexp: x.regex}
		end(query.Short())
		if query.Short() {
			x.asked, x.found, x.err = query, control.FileFound{}, ""
			changed()
			return
		}
		x.busy = true
		changed()
		at, seq := x.at, x.seq
		app.Go(a, func() (control.FileFound, error) {
			time.Sleep(typingPause)
			if x.latest.Load() != int64(seq) {
				return control.FileFound{}, nil // another key came
			}
			fresh := x.fresh.Swap(false)
			f, err := a.Core.FileSearch(at.Agent, at.Look, query, fresh)
			if err != nil && fresh {
				x.fresh.Store(true)
			}
			return f, err
		}, func(f control.FileFound, err error) {
			if seq != x.seq {
				return
			}
			x.busy, x.asked, x.found, x.err = false, query, f, ""
			if err != nil {
				x.found, x.err = control.FileFound{}, err.Error()
			}
			x.answers++
			answers.Set(x.answers)
			changed()
		})
	}
	ui.Watch(a.FindInFiles.Get, func(open, _ bool) {
		if !open {
			end(true)
			changed()
			return
		}
		if at := a.PeekPlace(app.MainOf(a.View.Peek().Agent)); x.at != at {
			end(true)
			x.at, x.query, x.asked, x.found, x.err = at, "", control.FileQuery{}, control.FileFound{}, ""
			q.Set("")
		}
		// What was found the last time shows at once, and is looked for
		// again: the files may have changed.
		x.fresh.Store(true)
		ask()
	})
	// The agent it's about has gone from the screen, by no key of ours.
	ui.Watch(func() string { return app.MainOf(a.View.Get().Agent) }, func(now, _ string) {
		if now != x.at.Agent && a.FindInFiles.Peek() {
			a.FindInFiles.Set(false)
		}
	})
	ui.Watch(q.Get, func(text, _ string) {
		if strings.ContainsRune(text, 0) { // a row's own value, as it's chosen (kit.Pick)
			return
		}
		if x.query = text; a.FindInFiles.Peek() {
			ask()
		}
	})
	option := func(v *ui.Signal[bool], to *bool) {
		ui.Watch(v.Get, func(on, _ bool) {
			if *to = on; a.FindInFiles.Peek() {
				ask()
			}
		})
	}
	option(exact, &x.exact)
	option(word, &x.word)
	option(regex, &x.regex)
	options := []struct {
		on           *ui.Signal[bool]
		key          ui.Key
		letter, name string
		label        string
	}{
		{exact, ui.KeyC, "C", "Aa", "Match case: capitals count though the text has none"},
		{word, ui.KeyW, "W", "Word", "Whole words only"},
		{regex, ui.KeyR, "R", ".*", "A regular expression (Go's)"},
	}
	optionMods, optionKeys := ui.Alt, "Alt+"
	if a.Keys.Mac {
		optionMods, optionKeys = ui.Alt|ui.Super, "⌥⌘"
	}

	var was struct {
		turn int
		out  []kit.PickGroup
	}
	pick := kit.Pick{Label: "Find in files", PlaceholderOf: func() string {
		return "Find text in the files of " + a.Place(app.MainOf(a.View.Get().Agent)).Title() + "…"
	},
		Search: q, Width: 760, Fresh: answers.Get,
		Key: func(mods ui.Modifiers, key ui.Key) bool {
			for _, o := range options {
				if mods == optionMods && key == o.key {
					o.on.Set(!o.on.Peek())
					return true
				}
			}
			return sh.pickKey(mods, key)
		},
		Tools: func(field func()) {
			for _, o := range options {
				t := ui.ToggleBase(o.on).Label(o.label).Style(kit.Row, s.Justify(s.Center), s.Height(24), s.MinWidth(28), s.Padding(0, 6), s.Radius(6), s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true),
					kit.Muted, s.Hover(s.Background(kit.Accent)), s.Checked(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).
					OnClick(func() { o.on.Set(!o.on.Peek()); field() }).Children(func() { ui.Text(o.name) })
				kit.Tip(t, o.label, optionKeys+o.letter)
			}
		},
		Groups: func(string) []kit.PickGroup {
			if n := turn.Get(); was.turn != n || was.out == nil {
				was.turn, was.out = n, sh.textGroups(x)
			}
			return was.out
		},
		EmptyOf: func() string {
			turn.Get()
			now := control.FileQuery{Text: q.Get(), Case: exact.Get(), Word: word.Get(), Regexp: regex.Get()}
			switch {
			case strings.TrimSpace(now.Text) == "":
				return "Type a text to find in the files of this project."
			case now.Short():
				return "Type another letter: one alone is found only as a whole word (" + optionKeys + "W)."
			case x.busy:
				return "Searching…"
			case x.err != "":
				return code.Text(x.err)
			case x.found.Bad != "":
				return code.Text(x.found.Bad)
			case x.found.Part:
				return "No matches in the " + fileCount(x.found.Files) + " searched in time, of " + kit.Thousands(x.found.Of) + "."
			}
			return "No matches."
		},
		Footer: func() {
			ui.Text("↵ open")
			ui.Text(optionKeys + "C case · " + optionKeys + "W word · " + optionKeys + "R regular expression")
			ui.Spacer()
			ui.Text(func() string {
				turn.Get()
				f := x.found
				switch n := len(f.Matches); {
				case x.busy:
					return "searching…"
				case f.More:
					return "more than " + kit.Thousands(n) + " matches: keep typing"
				case n == 0:
					return ""
				case f.Part:
					return matches(n) + " in the " + fileCount(f.Files) + " searched in time, of " + kit.Thousands(f.Of)
				case f.Large > 0:
					return matches(n) + " · " + fileCount(f.Large) + " too large to search"
				default:
					return matches(n)
				}
			}).Style(kit.One)
		}}
	pick.Dialog(a.FindInFiles)
}

func matches(n int) string {
	if n == 1 {
		return "1 match"
	}
	return kit.Thousands(n) + " matches"
}

func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return kit.Thousands(n) + " files"
}

// foundLook is the look of what was found, in its line.
var foundLook = s.Of(s.TextColor(s.Palette.Text), s.Background(s.Palette.Selection), s.Radius(2))

// textGroups are the lines found, each a row: the file's name and the line's
// number, the line with what was found marked, and the file's folder.
func (sh *Shell) textGroups(x *texts) []kit.PickGroup {
	g := kit.PickGroup{}
	for _, m := range x.found.Matches {
		start, end := min(max(m.Start, 0), len(m.Text)), min(max(m.End, 0), len(m.Text))
		before, hit, after := strings.TrimLeft(m.Text[:start], " "), m.Text[start:max(start, end)], m.Text[max(start, end):]
		spans := []ui.Span{{Text: code.Text(before)}}
		if hit != "" {
			spans = append(spans, ui.Span{Text: code.Text(hit), Style: foundLook})
		}
		spans = append(spans, ui.Span{Text: code.Text(after)})
		dir := path.Dir(m.Path)
		if dir == "." {
			dir = ""
		}
		line := strconv.Itoa(m.Line)
		g.Items = append(g.Items, kit.PickItem{
			ID: "line:" + line + ":" + m.Path, Title: code.Name(path.Base(m.Path)) + ":" + line, Hint: code.Name(dir),
			Detail: before + hit + after, Spans: spans, DotKey: strconv.Itoa(len(before)) + "+" + strconv.Itoa(len(hit)),
			Dot: func() { kit.FileIcon(m.Path) }, Run: func() { sh.openMatch(x, m) },
		})
	}
	if len(g.Items) == 0 {
		return []kit.PickGroup{}
	}
	return []kit.PickGroup{g}
}

// openMatch shows a line found in the editor, what was found selected.
func (sh *Shell) openMatch(x *texts, m control.FileMatch) {
	if sh.a.PeekAgent(x.at.Agent) == nil {
		return
	}
	sh.a.ShowPane(x.at.Agent, app.Editor)
	sh.a.OpenFile.Set(&app.OpenFile{Agent: x.at.Agent, In: x.at, Path: m.Path, Line: m.Line, Col: m.Col, Len: m.Len})
}
