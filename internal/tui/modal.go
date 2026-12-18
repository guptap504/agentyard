package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// modal is a box over the screen that takes every key until it closes.
type modal interface {
	// update returns the modal to show next: itself, another, or nil to
	// close.
	update(m *Model, msg tea.Msg) (modal, tea.Cmd)
	view(m *Model, width int) string
}

// confirmModal asks yes or no.
type confirmModal struct {
	title, body string
	yes         func() tea.Cmd
}

func confirm(title, body string, yes func() tea.Cmd) modal {
	return &confirmModal{title: title, body: body, yes: yes}
}

func (c *confirmModal) update(m *Model, msg tea.Msg) (modal, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return c, nil
	}
	switch strings.ToLower(k.String()) {
	case "y", "enter":
		return nil, c.yes()
	case "n", "esc", "q":
		return nil, nil
	}
	return c, nil
}

func (c *confirmModal) view(m *Model, w int) string {
	return sModal.Width(min(w, 70)).Render(sTitle.Render(c.title) + "\n\n" + wrap(c.body, min(w, 70)-6) + "\n\n" +
		sKey.Render("y") + " yes   " + sKey.Render("n") + " no")
}
