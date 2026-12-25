package attachui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
)

// ANSI colours, so the user's terminal theme decides the actual shades.
var (
	cRed    = lipgloss.Color("1")
	cGreen  = lipgloss.Color("2")
	cYellow = lipgloss.Color("3")
	cBlue   = lipgloss.Color("4")
	cCyan   = lipgloss.Color("6")
	cGrey   = lipgloss.Color("8")
	cFaint  = lipgloss.Color("245")
)

var (
	sBold    = lipgloss.NewStyle().Bold(true)
	sFaint   = lipgloss.NewStyle().Foreground(cFaint)
	sErr     = lipgloss.NewStyle().Foreground(cRed)
	sKey     = lipgloss.NewStyle().Foreground(cCyan).Bold(true)
	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(cCyan)
	sLabel   = lipgloss.NewStyle().Foreground(cFaint)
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

// cardState is the state cell: the state, or for an error what kind.
func cardState(c registry.Card) string {
	if c.State == state.Error && c.StateReason != nil {
		switch state.Reason(*c.StateReason) {
		case state.ReasonStartFailed:
			return sErr.Render("✗ failed")
		case state.ReasonNoLogin:
			return sErr.Render("✗ no login")
		case state.ReasonNoFolder:
			return sErr.Render("✗ no folder")
		case state.ReasonNoDiskSpace:
			return sErr.Render("✗ no disk")
		case state.ReasonStartTimeout:
			return sErr.Render("✗ timeout")
		}
	}
	return stateText(c.State)
}

func running(c registry.Card) bool  { return ui.Running(c) }
func needsYou(c registry.Card) bool { return ui.NeedsYou(c) }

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
	out := ""
	for _, c := range stripANSI(s) {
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
