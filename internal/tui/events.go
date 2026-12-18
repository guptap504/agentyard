package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/progress"
)

// maxEvents bounds the Events tab's memory.
const maxEvents = 1000

// eventsView is the Events tab: the daemon's progress, as smolmesh events
// shows it.
type eventsView struct {
	list   []progress.Event
	scroll int
	ch     <-chan progress.Event
}

func (v *eventsView) add(e progress.Event) {
	e.Msg = cleanLine(e.Msg)
	v.list = append(v.list, e)
	if len(v.list) > maxEvents {
		v.list = v.list[len(v.list)-maxEvents:]
	}
	if v.scroll > 0 {
		v.scroll++
	}
}

// forAgent is the agent's last n events.
func (v *eventsView) forAgent(agent string, n int) []progress.Event {
	var out []progress.Event
	for i := len(v.list) - 1; i >= 0 && len(out) < n; i-- {
		if v.list[i].Agent == agent {
			out = append(out, v.list[i])
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (v *eventsView) key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "up", "k":
		v.scroll = min(max(0, len(v.list)-1), v.scroll+1)
	case "down", "j":
		v.scroll = max(0, v.scroll-1)
	case "pgup", "ctrl+u":
		v.scroll = min(max(0, len(v.list)-1), v.scroll+10)
	case "pgdown", "ctrl+d":
		v.scroll = max(0, v.scroll-10)
	case "f", "G", "end":
		v.scroll = 0
	case "c":
		v.list, v.scroll = nil, 0
	}
	return nil
}

func (v *eventsView) view(m *Model, w, h int) string {
	var b strings.Builder
	title := sBold.Render("Progress")
	switch {
	case m.snap.Daemon == nil:
		title += sFaint.Render("  no daemon: events show once it runs")
	case v.scroll > 0:
		title += sWarn.Render(fmt.Sprintf("  scrolled back %d (f follows)", v.scroll))
	default:
		title += sFaint.Render("  live")
	}
	b.WriteString(title + "\n")
	var top []string
	if d := m.snap.Daemon; d != nil && d.MeshError != "" {
		msg := "✗ mesh.yaml didn't load (the daemon runs the last good one): " + d.MeshError
		if m.snap.DaemonOlder {
			msg += " (the daemon is an older smolmesh build, which may not know this key: R restarts it, agents keep running)"
		}
		top = append(top, sErr.Render(wrap(msg, w-2)))
	}
	for _, x := range m.snap.Warnings {
		top = append(top, sWarn.Render(wrap("⚠ "+x, w-2)))
	}
	if len(top) > 0 {
		s := strings.Join(top, "\n")
		b.WriteString(s + "\n\n")
		h -= lipgloss.Height(s) + 1
	}
	end := max(0, len(v.list)-v.scroll)
	start := max(0, end-max(1, h-1))
	if len(v.list) == 0 {
		b.WriteString(sFaint.Render("  nothing yet: starts, builds and recovery show here as they happen"))
	}
	for _, e := range v.list[start:end] {
		b.WriteString(eventLine(e, w, true) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// eventLine is one progress event: [time] agent mark step message.
func eventLine(e progress.Event, w int, withAgent bool) string {
	mark := lipgloss.NewStyle().Foreground(statusColor(e.Status)).Render(statusMarks[e.Status])
	if e.Status == progress.Warn {
		mark = sWarn.Render("⚠")
	}
	msg := e.Msg
	if e.Elapsed > 0 {
		msg += sFaint.Render(fmt.Sprintf("  %.1fs", e.Elapsed.Seconds()))
	}
	if e.Status == progress.Fail {
		msg = sErr.Render(e.Msg)
		if hint, _ := e.Detail["hint"].(string); hint != "" {
			msg += sFaint.Render(" · " + hint)
		}
	}
	line := mark + " " + fit(sFaint.Render(stepName(e.Step)), 9) + " " + msg
	if withAgent {
		line = sFaint.Render(e.Time.Local().Format("15:04:05")) + " " + fit(e.Agent, 12) + " " + line
	}
	return truncate(line, w)
}

// stepName is a step as the Events tab shows it: the template build's
// sub-steps as build.
func stepName(step string) string {
	if strings.HasPrefix(step, progress.StepTemplate) && step != progress.StepTemplate {
		return "build"
	}
	return step
}

// cleanLine is a line of program output as plain text: what a terminal
// would leave of it (after the last carriage return), without escape
// sequences or other control characters (spinners, progress bars).
func cleanLine(s string) string {
	s = stripANSI(s)
	if i := strings.LastIndex(strings.TrimRight(s, "\r"), "\r"); i >= 0 {
		s = s[i+1:]
	}
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}
