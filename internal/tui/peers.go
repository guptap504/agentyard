package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// peersView is the Peers tab: a grid of who may message whom. A row is the
// sender, a column the receiver.
type peersView struct {
	r, c int
}

// names are the agents that can be peered: projects and orchestrators,
// not workers.
func peerNames(s Snapshot) []string {
	var out []string
	for _, c := range s.Cards {
		if c.Kind != "worker" {
			out = append(out, c.Address)
		}
	}
	return out
}

func (v *peersView) clamp(s Snapshot) {
	n := len(peerNames(s))
	v.r, v.c = max(0, min(v.r, n-1)), max(0, min(v.c, n-1))
}

func (v *peersView) key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	names := peerNames(m.snap)
	n := len(names)
	if n == 0 {
		return nil
	}
	switch k.String() {
	case "up", "k":
		v.r = max(0, v.r-1)
	case "down", "j":
		v.r = min(n-1, v.r+1)
	case "left", "h":
		v.c = max(0, v.c-1)
	case "right", "l":
		v.c = min(n-1, v.c+1)
	case "space", "enter", "b":
		from, to := names[v.r], names[v.c]
		if from == to {
			m.say("an agent doesn't need permission to talk to itself", true)
			return nil
		}
		both := k.String() == "b"
		on := slices.Contains(m.snap.Peers[from], to)
		back := slices.Contains(m.snap.Peers[to], from)
		switch {
		case both && on && back:
			return m.run("", "unpeering", func() (string, error) {
				return from + " and " + to + " can no longer message each other", m.b.Unpeer(from, to, false)
			})
		case both:
			return m.run("", "peering", func() (string, error) {
				return from + " and " + to + " can message each other", m.b.Peer(from, to, false)
			})
		case on:
			return m.run("", "unpeering", func() (string, error) {
				return from + " can no longer message " + to, m.b.Unpeer(from, to, true)
			})
		default:
			return m.run("", "peering", func() (string, error) {
				return from + " can message " + to + " now", m.b.Peer(from, to, true)
			})
		}
	}
	return nil
}

func (v *peersView) view(m *Model, w, h int) string {
	names := peerNames(m.snap)
	if len(names) < 2 {
		return "\n  " + sFaint.Render("Peering needs two agents: press ") + sKey.Render("a") + sFaint.Render(" to add another project.")
	}
	rowW := 13 // "from ↓  to →"
	for _, n := range names {
		rowW = max(rowW, lipgloss.Width(n))
	}
	rowW = min(rowW, 22)
	colW := max(5, min(14, (w-rowW-6)/len(names)))
	var b strings.Builder
	b.WriteString(sFaint.Render(wrap("A row may message a column. space toggles one way; b toggles both ways. It is stored in mesh.yaml peers:, which the daemon reloads by itself.", w-2)) + "\n\n")
	b.WriteString(fit(sLabel.Render("from ↓  to →"), rowW+2))
	for j, n := range names {
		label := truncate(n, colW-1)
		if j == v.c {
			label = sKey.Render(label)
		} else {
			label = sLabel.Render(label)
		}
		b.WriteString(fit(label, colW))
	}
	b.WriteString("\n")
	for i, from := range names {
		label := truncate(from, rowW)
		if i == v.r {
			label = sKey.Render(label)
		}
		b.WriteString(fit(label, rowW+2))
		for j, to := range names {
			var cell string
			switch {
			case i == j:
				cell = sGrey.Render("·")
			case slices.Contains(m.snap.Peers[from], to):
				cell = sOK.Render("✓")
				if slices.Contains(m.snap.Peers[to], from) {
					cell = sOK.Render("⇄")
				}
			default:
				cell = sFaint.Render("–")
			}
			if i == v.r && j == v.c {
				cell = sSel.Render(" " + stripANSI(cell) + " ")
			} else {
				cell = " " + cell + " "
			}
			b.WriteString(fit(cell, colW))
		}
		b.WriteString("\n")
	}
	if v.r < len(names) && v.c < len(names) && v.r != v.c {
		from, to := names[v.r], names[v.c]
		on := slices.Contains(m.snap.Peers[from], to)
		back := slices.Contains(m.snap.Peers[to], from)
		var s string
		switch {
		case on && back:
			s = fmt.Sprintf("%s and %s message each other.", from, to)
		case on:
			s = fmt.Sprintf("%s may message %s; %s can't message back.", from, to, to)
		case back:
			s = fmt.Sprintf("%s may message %s, not the other way.", to, from)
		default:
			s = fmt.Sprintf("%s and %s can't message each other.", from, to)
		}
		b.WriteString("\n" + s + "\n")
	}
	b.WriteString("\n" + sFaint.Render("✓ one way   ⇄ both ways   – not allowed"))
	return b.String()
}
