package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/state"
)

// ANSI colours, so the user's terminal theme decides the actual shades.
var (
	cRed     = lipgloss.Color("1")
	cGreen   = lipgloss.Color("2")
	cYellow  = lipgloss.Color("3")
	cBlue    = lipgloss.Color("4")
	cMagenta = lipgloss.Color("5")
	cCyan    = lipgloss.Color("6")
	cGrey    = lipgloss.Color("8")
	cFaint   = lipgloss.Color("245")
)

var (
	sBold    = lipgloss.NewStyle().Bold(true)
	sFaint   = lipgloss.NewStyle().Foreground(cFaint)
	sGrey    = lipgloss.NewStyle().Foreground(cGrey)
	sErr     = lipgloss.NewStyle().Foreground(cRed)
	sOK      = lipgloss.NewStyle().Foreground(cGreen)
	sWarn    = lipgloss.NewStyle().Foreground(cYellow)
	sAccent  = lipgloss.NewStyle().Foreground(cCyan)
	sKey     = lipgloss.NewStyle().Foreground(cCyan).Bold(true)
	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(cCyan)
	sSel     = lipgloss.NewStyle().Reverse(true)
	sTabOn   = lipgloss.NewStyle().Bold(true).Foreground(cCyan).Underline(true)
	sTabOff  = lipgloss.NewStyle().Foreground(cFaint)
	sPanel   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cGrey).Padding(0, 1)
	sModal   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cCyan).Padding(1, 2)
	sLabel   = lipgloss.NewStyle().Foreground(cFaint)
	sPaused  = lipgloss.NewStyle().Bold(true).Foreground(cYellow)
	sBlocked = lipgloss.NewStyle().Bold(true).Foreground(cRed)
)

var stateStyles = map[state.State]lipgloss.Style{
	state.Idle:     lipgloss.NewStyle().Foreground(cGreen),
	state.Waiting:  lipgloss.NewStyle().Foreground(cCyan),
	state.Working:  lipgloss.NewStyle().Foreground(cYellow),
	state.Blocked:  lipgloss.NewStyle().Foreground(cRed).Bold(true),
	state.Error:    lipgloss.NewStyle().Foreground(cRed),
	state.Starting: lipgloss.NewStyle().Foreground(cBlue),
	state.Building: lipgloss.NewStyle().Foreground(cBlue),
	state.Stopped:  lipgloss.NewStyle().Foreground(cFaint),
	state.Unknown:  lipgloss.NewStyle().Foreground(cGrey),
}

var stateDots = map[state.State]string{
	state.Idle: "●", state.Waiting: "◐", state.Working: "◉", state.Blocked: "▲",
	state.Error: "✖", state.Starting: "◌", state.Building: "◌", state.Stopped: "○", state.Unknown: "?",
}

func stateText(s state.State) string {
	st, ok := stateStyles[s]
	if !ok {
		return string(s)
	}
	return st.Render(stateDots[s] + " " + string(s))
}

func statusColor(s progress.Status) color.Color {
	switch s {
	case progress.OK:
		return cGreen
	case progress.Fail:
		return cRed
	case progress.Start:
		return cBlue
	case progress.Skip:
		return cGrey
	}
	return cFaint
}

var statusMarks = map[progress.Status]string{progress.OK: "✓", progress.Fail: "✗", progress.Start: "→", progress.Info: "·", progress.Skip: "–"}

// taskStatusStyle colours a task status as status and list do.
func taskStatusStyle(s string) lipgloss.Style {
	switch s {
	case "completed":
		return sOK
	case "failed", "canceled":
		return sErr
	case "working", "submitted":
		return sWarn
	case "awaiting_approval":
		return sBlocked
	}
	return sFaint
}

// fit pads or cuts s (plain or styled) to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	n := lipgloss.Width(s)
	if n > w {
		return truncate(s, w)
	}
	return s + strings.Repeat(" ", w-n)
}

// truncate cuts s to w cells, ending in … when it had to cut.
func truncate(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	if w <= 1 {
		return "…"
	}
	r := []rune(stripANSI(s))
	out := ""
	for _, c := range r {
		if lipgloss.Width(out+string(c)) > w-1 {
			break
		}
		out += string(c)
	}
	return out + "…"
}

// stripANSI drops SGR sequences: a cut through a styled string loses its
// style rather than leaving a sequence half-written.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
