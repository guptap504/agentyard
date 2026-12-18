package tui

import (
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// fieldKind is how a form field takes its value.
type fieldKind int

const (
	fText   fieldKind = iota // one line
	fChoice                  // one of options: ←/→
	fMulti                   // any of options: space toggles
	fArea                    // several lines
)

// field is one row of a form.
type field struct {
	key     string
	label   string
	hint    string // shown under the field while it's focused
	kind    fieldKind
	options []string // fChoice, fMulti; for fChoice "" shows as optionDefault
	choice  int
	picked  map[string]bool
	cursor  int // fMulti: the option under the cursor
	input   textinput.Model
	area    textarea.Model
}

// optionDefault is how a choice of "" (key not set) reads.
const optionDefault = "(default)"

func textField(key, label, value, placeholder, hint string) *field {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.SetValue(value)
	in.SetWidth(48)
	return &field{key: key, label: label, hint: hint, kind: fText, input: in}
}

func choiceField(key, label string, options []string, value, hint string) *field {
	f := &field{key: key, label: label, hint: hint, kind: fChoice, options: options}
	for i, o := range options {
		if o == value {
			f.choice = i
		}
	}
	return f
}

func multiField(key, label string, options, picked []string, hint string) *field {
	f := &field{key: key, label: label, hint: hint, kind: fMulti, options: options, picked: map[string]bool{}}
	for _, p := range picked {
		f.picked[p] = true
	}
	return f
}

func areaField(key, label string, lines []string, placeholder, hint string) *field {
	a := textarea.New()
	a.Placeholder = placeholder
	a.ShowLineNumbers = false
	a.Prompt = ""
	a.SetWidth(80)
	a.SetHeight(max(3, min(len(lines)+1, 8)))
	a.SetValue(strings.Join(lines, "\n"))
	return &field{key: key, label: label, hint: hint, kind: fArea, area: a}
}

func (f *field) value() string {
	switch f.kind {
	case fText:
		return strings.TrimSpace(f.input.Value())
	case fChoice:
		if len(f.options) == 0 {
			return ""
		}
		return f.options[f.choice]
	case fArea:
		return f.area.Value()
	}
	return ""
}

// list is a field's value as a list: the picked options (fMulti), the
// non-blank lines (fArea) or the comma-separated items (fText).
func (f *field) list() []string {
	var out []string
	switch f.kind {
	case fMulti:
		for _, o := range f.options {
			if f.picked[o] {
				out = append(out, o)
			}
		}
	case fArea:
		for _, l := range strings.Split(f.area.Value(), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, l)
			}
		}
	default:
		for _, l := range strings.Split(f.value(), ",") {
			if l = strings.TrimSpace(l); l != "" {
				out = append(out, l)
			}
		}
	}
	return out
}

// form is a column of fields with one focused.
type form struct {
	title  string
	intro  string
	fields []*field
	focus  int
	err    string
	submit string // the submit key's label, e.g. "check"
}

func (fm *form) get(key string) *field {
	for _, f := range fm.fields {
		if f.key == key {
			return f
		}
	}
	return nil
}

func (fm *form) focusField(i int) tea.Cmd {
	for _, f := range fm.fields {
		f.input.Blur()
		f.area.Blur()
	}
	fm.focus = (i + len(fm.fields)) % len(fm.fields)
	switch f := fm.fields[fm.focus]; f.kind {
	case fText:
		return f.input.Focus()
	case fArea:
		return f.area.Focus()
	}
	return nil
}

// update handles a key. submit is true for ctrl+s, or enter on the last
// field; cancel for esc.
func (fm *form) update(msg tea.Msg) (cmd tea.Cmd, submit, cancel bool) {
	f := fm.fields[fm.focus]
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			return nil, false, true
		case "ctrl+s":
			return nil, true, false
		case "tab", "down":
			if f.kind == fArea && k.String() == "down" && f.area.Line() < f.area.LineCount()-1 {
				break
			}
			return fm.focusField(fm.focus + 1), false, false
		case "shift+tab", "up":
			if f.kind == fArea && k.String() == "up" && f.area.Line() > 0 {
				break
			}
			return fm.focusField(fm.focus - 1), false, false
		case "enter":
			if f.kind == fArea {
				break // a new line
			}
			if fm.focus == len(fm.fields)-1 {
				return nil, true, false
			}
			return fm.focusField(fm.focus + 1), false, false
		}
		switch f.kind {
		case fChoice:
			switch k.String() {
			case "left", "h":
				f.choice = (f.choice - 1 + len(f.options)) % len(f.options)
			case "right", "l", "space":
				f.choice = (f.choice + 1) % len(f.options)
			}
			return nil, false, false
		case fMulti:
			switch k.String() {
			case "left", "h":
				f.cursor = max(0, f.cursor-1)
			case "right", "l":
				f.cursor = min(len(f.options)-1, f.cursor+1)
			case "space", "x":
				if len(f.options) > 0 {
					o := f.options[f.cursor]
					f.picked[o] = !f.picked[o]
				}
			}
			return nil, false, false
		}
	}
	switch f.kind {
	case fText:
		f.input, cmd = f.input.Update(msg)
	case fArea:
		f.area, cmd = f.area.Update(msg)
	}
	return cmd, false, false
}

func (fm *form) view(width int) string {
	var b strings.Builder
	b.WriteString(sTitle.Render(fm.title) + "\n")
	if fm.intro != "" {
		b.WriteString(sFaint.Render(fm.intro) + "\n")
	}
	b.WriteString("\n")
	lw := 0
	for _, f := range fm.fields {
		lw = max(lw, lipgloss.Width(f.label))
	}
	for i, f := range fm.fields {
		focused := i == fm.focus
		label := fit(f.label, lw)
		if focused {
			label = sKey.Render(label)
		} else {
			label = sLabel.Render(label)
		}
		var val string
		switch f.kind {
		case fText:
			val = f.input.View()
		case fChoice:
			var parts []string
			for j, o := range f.options {
				shown := o
				if o == "" {
					shown = optionDefault
				}
				if j == f.choice {
					shown = sSel.Render(" " + shown + " ")
				} else {
					shown = sFaint.Render(" " + shown + " ")
				}
				parts = append(parts, shown)
			}
			val = strings.Join(parts, "")
		case fMulti:
			if len(f.options) == 0 {
				val = sFaint.Render("(no other agents yet)")
				break
			}
			var parts []string
			for j, o := range f.options {
				box := "[ ]"
				if f.picked[o] {
					box = sOK.Render("[x]")
				}
				s := box + " " + o
				if focused && j == f.cursor {
					s = sSel.Render(stripANSI(s))
				}
				parts = append(parts, s)
			}
			val = strings.Join(parts, "  ")
		case fArea:
			val = "\n" + f.area.View()
		}
		mark := "  "
		if focused {
			mark = sKey.Render("› ")
		}
		b.WriteString(mark + label + "  " + val + "\n")
		if focused && f.hint != "" {
			b.WriteString(strings.Repeat(" ", lw+4) + sFaint.Render(truncate(f.hint, max(20, width-lw-8))) + "\n")
		}
	}
	if fm.err != "" {
		b.WriteString("\n" + sErr.Render(fm.err) + "\n")
	}
	sub := fm.submit
	if sub == "" {
		sub = "save"
	}
	b.WriteString("\n" + sFaint.Render("tab/↑↓ move · ←/→ choose · space toggle · ") + sKey.Render("ctrl+s") + sFaint.Render(" "+sub+" · ") + sKey.Render("esc") + sFaint.Render(" cancel"))
	return b.String()
}
