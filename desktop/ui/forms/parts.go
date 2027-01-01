package forms

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
)

var (
	twoColumns   = s.Of(kit.Wide, s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(8))
	threeColumns = s.Of(kit.Wide, s.Columns(s.Repeat(3, s.Fr(1))), s.Gap(6))
	chosen       = s.Of(s.BorderColor(s.Hex("#0ea5e9b3")), s.Background(s.Hex("#0ea5e91a")))
	chosenWarn   = s.Of(s.BorderColor(s.Hex("#f59e0bb3")), s.Background(s.Hex("#f59e0b1a")))
	// box is a thing to choose, or one of a list.
	box = s.Of(kit.Wide, s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10))
)

// Now runs fn as a view is made, which may start a read; the view's own body
// may write no signal.
func Now(fn func()) { ui.Watch(ui.NewSignal(true).Get, func(bool, bool) { fn() }) }

// Upper is t with a capital first, unless it begins with a name that's
// written without one.
func Upper(t string) string {
	for _, name := range []string{"macOS", "smolvm", "agentyard", "gVisor"} {
		if strings.HasPrefix(t, name) {
			return t
		}
	}
	r, n := utf8.DecodeRuneInString(t)
	if n == 0 {
		return t
	}
	return string(unicode.ToUpper(r)) + t[n:]
}

// card is a choice among a few that need a sentence each. The radio button's
// signal is choice; it goes in a ui.RadioGroup.
type card struct {
	value, label, badge string
	icon                *ui.SVG
	detail              string
	warning             string // a line more, in amber
	off, warn           bool   // can't be chosen; choosing it is a risk
	row                 bool   // the full width, its words beside the icon
}

func (c card) show(choice *ui.Signal[string]) ui.Element {
	look := chosen
	if c.warn {
		look = chosenWarn
	}
	pad := s.Padding(12)
	if c.row {
		pad = s.Padding(8, 12)
	}
	head := func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(c.label).Style(s.FontSize(14), s.FontWeight(s.Medium))
			if c.badge != "" {
				ui.Text(c.badge).Style(s.FontSize(11), kit.Muted, s.Padding(1, 6), s.Radius(999), s.Background(kit.Accent), kit.One)
			}
		})
	}
	words := func() {
		if c.detail != "" {
			ui.Text(c.detail).Style(kit.Small, s.LineHeight(1.35))
		}
		if c.warning != "" {
			ui.Text(c.warning).Style(s.FontSize(12), s.LineHeight(1.35), s.TextColor(kit.Amber))
		}
	}
	mark := func() {
		look := s.Of(kit.I16, kit.Muted, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
		if c.warn {
			look = s.Of(look, s.TextColor(kit.Amber))
		}
		ui.Icon(c.icon).Style(look)
	}
	return ui.RadioBase(choice, c.value).Label(c.label).Description(c.detail+" "+c.warning).Disabled(c.off).
		Style(box, pad, s.Direction(s.Horizontal), s.Align(s.Start), s.Justify(s.Start), s.Gap(8), s.Height(s.Auto), s.Shrink(1), s.MinWidth(0), s.Hover(s.Background(kit.AccentHalf)), s.Checked(look)).
		Children(func() {
			mark()
			ui.Column().Style(kit.Grow, s.Gap(3)).Children(func() { head(); words() })
			on := func() bool { return choice.Get() == c.value }
			ui.Row().Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.Radius(8), s.NoShrink(true), s.Margin(2, 0, 0, 0), s.BorderWidth(1), s.Dynamic(func() s.Attr {
				if on() {
					return s.Of(s.BorderColor(s.Hex("#0ea5e9")), s.Background(s.Hex("#0ea5e9")))
				}
				return s.BorderColor(kit.InputRing)
			})).Children(func() { ui.Show(on, func() { kit.Dot(6, s.Hex("#ffffff")) }) })
		})
}

// section is kit.Section with an amber outline while it needs an answer.
func section(ic *ui.SVG, title, hint string, asks func() bool, fn func()) ui.Element {
	return ui.Column().Style(kit.Wide, s.Radius(12), s.Dynamic(func() s.Attr {
		if asks != nil && asks() {
			return s.Of(s.Padding(8), s.Margin(0, -8), s.Width(s.Auto), s.BorderWidth(1), s.BorderColor(s.Hex("#f59e0b80")), s.Background(s.Hex("#f59e0b0d")))
		}
		return s.Of()
	})).Children(func() { kit.Section(ic, title, hint, fn) })
}

// loading is what a part shows until a machine answers.
func loading(m *Machine) {
	ui.Row().Style(kit.Row, s.Gap(8), kit.Small).Children(func() {
		kit.Spinner(16)
		ui.Text(func() string { return "Asking " + Where(m.Host()) + " what it offers…" })
	})
}

// line is an icon and a sentence.
func line(ic *ui.SVG, colour s.Color, text string) {
	ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(6)).Children(func() {
		ui.Icon(ic).Style(kit.I14, s.TextColor(colour), s.AlignSelf(s.Start), s.Margin(1, 0, 0, 0))
		ui.Text(text).Style(kit.Grow, kit.Small).Selectable()
	})
}

// LinkButton is a text that does something, in a sentence's place.
func LinkButton(label string, fn func()) ui.Element {
	return ui.ButtonBase().Label(label).OnClick(fn).Style(s.FontSize(12), s.AlignSelf(s.Start), s.TextColor(kit.Sky), s.Radius(4), s.Hover(s.Underline(true))).
		Children(func() { ui.Text(label) })
}

// Facts are names with what they are, in two columns.
func Facts(width float32, fn func()) ui.Element {
	return ui.Box().Style(kit.Wide, s.Columns(s.Tracks(s.Fixed(width), s.Fr(1))), s.GapX(12), s.GapY(6), s.FontSize(14)).Children(fn)
}

// Fact is one of them.
func Fact(name string, fn func()) {
	ui.Text(name).Style(kit.Muted)
	ui.Column().Style(kit.Wide, s.MinWidth(0), s.Align(s.Start), s.Gap(4)).Children(fn)
}

// Keep guards a dialog's work: closing it by Escape or beside it asks first
// while changed says there's something to lose. Give the first function to
// kit.Dialog.Keep; the second closes the dialog without asking, for its own
// buttons.
func Keep(a *app.App, open *ui.Signal[bool], title, body string, changed func() bool) (keep func() bool, shut func()) {
	sure := false
	shut = func() { sure = true; open.Set(false) }
	keep = func() bool {
		if sure || !changed() {
			sure = false
			return false
		}
		a.Confirm(app.Confirm{Title: title, Body: body, Action: "Discard", Danger: true, Run: shut})
		return true
	}
	return keep, shut
}

// ---- steps

// Step is one step of a long job, as last heard of.
type Step struct {
	progress.Event
	Bytes *progress.Bytes // a download's, while it goes on
	Rate  float64         // its bytes a second, 0 unknown

	rate progress.Rate
}

// Steps are a job's, in the order they began.
type Steps []Step

// With is them after another event: a step's news takes its place, and a
// download's ticks go beside it.
func (l Steps) With(e progress.Event) Steps {
	out := append(Steps(nil), l...)
	at := -1
	for i := range out {
		if out[i].Step == e.Step {
			at = i
		}
	}
	if at < 0 {
		out, at = append(out, Step{Event: e}), len(out)
		if e.Tick() {
			out[at].Status = progress.Start
		}
	}
	x := &out[at]
	if e.Tick() {
		b := *e.Bytes
		x.Bytes, x.Rate, x.Msg = &b, x.rate.Add(e.Time, b.Done), cmpOr(e.Msg, x.Msg)
	} else {
		x.Event, x.Bytes, x.Rate, x.rate = e, nil, 0, progress.Rate{}
	}
	return out
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// SetupSteps are the steps of this computer's own setup, of the last run of
// it. Read it in a binding.
func SetupSteps(a *app.App) Steps {
	var out Steps
	for _, e := range a.Progress.Get() {
		if e.Agent != core.SetupAgent {
			continue
		}
		// The first step again: setup ran anew.
		if len(out) > 0 && e.Status == progress.Start && e.Step == out[0].Step {
			out = nil
		}
		out = out.With(e)
	}
	return out
}

// Show lists the steps, in a view; live says the job goes on.
func (l Steps) Show(live bool) {
	ui.Column().Role(ui.RoleList).Label("Steps").Style(kit.Wide, s.Gap(6)).Children(func() {
		for _, x := range l {
			x.show(live)
		}
	})
}

func (x Step) show(live bool) {
	ui.Column().Role(ui.RoleListItem).Style(kit.Wide, s.Gap(6)).Children(func() {
		ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(8)).Children(func() {
			mark := s.Of(kit.I16, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
			colour := s.Palette.Text
			switch x.Status {
			case progress.Start:
				if live {
					kit.Spinner(16).Style(s.Margin(2, 0, 0, 0))
				} else {
					ui.Icon(icon.CircleDashed).Style(mark, kit.Muted)
				}
			case progress.OK:
				ui.Icon(icon.Check).Style(mark, s.TextColor(kit.Green))
			case progress.Fail:
				colour = kit.Red
				ui.Icon(icon.CircleAlert).Style(mark, s.TextColor(kit.Red))
			case progress.Warn:
				ui.Icon(icon.TriangleAlert).Style(mark, s.TextColor(kit.Amber))
			case progress.Skip:
				ui.Icon(icon.MinusCircle).Style(mark, kit.Muted)
			default:
				ui.Icon(icon.CircleDashed).Style(mark, kit.Muted)
			}
			ui.Text(Upper(x.Msg)).Style(kit.Grow, s.FontSize(14), s.TextColor(colour)).Selectable()
			if x.Elapsed > 900*time.Millisecond {
				ui.Text(Took(x.Elapsed)).Style(kit.Small, s.SingleLine(true), s.NoShrink(true), s.Margin(2, 0, 0, 0))
			}
		})
		if live && x.Bytes != nil {
			ui.Column().Style(kit.Wide, s.Gap(4), s.PaddingLeft(24)).Children(func() { download(x) })
		}
	})
}

// download is the bar of a download: its bytes when its size is known.
func download(x Step) {
	done := -1.0
	if x.Bytes.Total > 0 {
		done = min(1, float64(x.Bytes.Done)/float64(x.Bytes.Total))
	}
	kit.Progress(x.Msg, func() float64 { return done })
	ui.Text(progress.BytesLine(*x.Bytes, x.Rate)).Style(kit.Small)
}

// Took is a time for people: 4 s, 2 min 5 s.
func Took(d time.Duration) string {
	n := int(d.Round(time.Second) / time.Second)
	if n < 60 {
		return strconv.Itoa(n) + " s"
	}
	return strconv.Itoa(n/60) + " min " + strconv.Itoa(n%60) + " s"
}

// The problems below say
// what's wrong with a text typed, or "".
func durationProblem(t string) string {
	if d, err := time.ParseDuration(t); t != "" && t != "off" && (err != nil || d <= 0) {
		return "A duration such as 45m or 2h."
	}
	return ""
}

func countProblem(t string) string {
	if n, err := strconv.Atoi(t); t != "" && (err != nil || n < 1) {
		return "A whole number, such as 3."
	}
	return ""
}

func hostProblem(t string) string {
	if !config.ValidHost(t) {
		return t + ": a host name only, such as github.com (no scheme or path)."
	}
	return ""
}

func portProblem(t string) string {
	a, b, two := strings.Cut(t, ":")
	port := func(x string) bool { n, err := strconv.Atoi(x); return err == nil && n > 0 && n < 65536 }
	if !port(a) || two && !port(b) {
		return t + ": a port such as 8080, or host:guest such as 5433:5432."
	}
	return ""
}

func numberProblem(why string) func(string) string {
	return func(t string) string {
		if n, err := strconv.Atoi(t); t != "" && (err != nil || n < 1) {
			return why
		}
		return ""
	}
}

// RadioCard is a choice of a ui.RadioGroup, the full width: v is the group's.
func RadioCard(v *ui.Signal[string], value string, ic *ui.SVG, label, detail string, off func() bool) {
	c := card{value: value, icon: ic, label: label, detail: detail, row: true}
	ui.Column().Style(kit.Wide).Disabled(off).Children(func() { c.show(v) })
}
