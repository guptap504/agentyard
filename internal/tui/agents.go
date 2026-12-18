package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/state"
)

// attachNotice is how long the "ctrl-\ comes back" screen shows before an
// attach takes the terminal: once Claude draws, nothing says how to leave.
const attachNotice = 1500 * time.Millisecond

// attachNowMsg ends the notice: the attach starts.
type attachNowMsg struct{ agent string }

func (m *Model) attachNow(a string) tea.Cmd {
	m.attaching = ""
	cmd := m.b.AttachCommand(a)
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return attachedMsg{agent: a, err: err} })
}

func (m *Model) attachScreen() string {
	box := sTitle.Render("Attaching to "+m.attaching) + "\n\n" +
		"Its Claude takes over this terminal: type to it as in Rex.app.\n\n" +
		"Press " + sKey.Render("ctrl-\\") + " to come back here. The agent keeps running.\n\n" +
		sFaint.Render("(the window title says so too)")
	return overlay(strings.Repeat("\n", m.h), sModal.Render(box), m.w, m.h)
}

// agentsView is the Agents tab: every agent on the left, the selected
// one's details on the right.
type agentsView struct {
	sel int
}

func (v *agentsView) clamp(n int) {
	v.sel = max(0, min(v.sel, n-1))
}

func (m *Model) selected() (registry.Card, bool) {
	if len(m.snap.Cards) == 0 {
		return registry.Card{}, false
	}
	return m.snap.Cards[m.agents.sel], true
}

// running reports whether the agent has something running to stop. An
// agent whose start failed (error, start_failed) has nothing: s starts it.
func running(c registry.Card) bool {
	switch c.State {
	case state.Stopped, state.Unknown:
		return false
	case state.Error:
		return c.StateReason == nil || !state.Reason(*c.StateReason).StartFailed()
	}
	return true
}

// cardState is the state cell: the state, or for an error what kind.
func cardState(c registry.Card) string {
	if c.State == state.Error && c.StateReason != nil {
		switch state.Reason(*c.StateReason) {
		case state.ReasonStartFailed:
			return sErr.Render("✗ failed")
		case state.ReasonNoDiskSpace:
			return sErr.Render("✗ no disk")
		case state.ReasonStartTimeout:
			return sErr.Render("✗ timeout")
		}
	}
	return stateText(c.State)
}

func (v *agentsView) key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "up", "k":
		v.sel = max(0, v.sel-1)
		return nil
	case "down", "j":
		v.sel = min(len(m.snap.Cards)-1, v.sel+1)
		return nil
	case "home", "g":
		v.sel = 0
		return nil
	case "end", "G":
		v.sel = max(0, len(m.snap.Cards)-1)
		return nil
	}
	c, ok := m.selected()
	if !ok {
		return nil
	}
	a := c.Address
	worker := c.Kind == "worker"
	switch k.String() {
	case "enter":
		if worker {
			m.say("workers have no session of their own to attach to; their window is in the project's session", true)
			return nil
		}
		m.attaching = a
		return tea.Tick(attachNotice, func(time.Time) tea.Msg { return attachNowMsg{a} })
	case "s":
		if worker {
			m.say("an ephemeral worker ends with its task (smolmesh discard removes one now)", true)
			return nil
		}
		if running(c) {
			return m.run(a, "stopping", func() (string, error) { return a + " stopped", m.b.Stop(m.ctx, a) })
		}
		return m.run(a, "starting", func() (string, error) {
			res, err := m.b.Start(m.ctx, []string{a})
			return summarize(res), err
		})
	case "r":
		if worker {
			return nil
		}
		return m.run(a, "restarting", func() (string, error) { return a + " restarted", m.b.Restart(m.ctx, a) })
	case "o":
		return m.run(a, "opening", func() (string, error) {
			note, err := m.b.ShowInRex(m.ctx, a)
			if note == "" {
				note = "shown in Rex.app"
			}
			return note, err
		})
	case "e":
		if worker {
			return nil
		}
		md, err := newEditForm(m, a)
		if err != nil {
			m.say(err.Error(), true)
			return nil
		}
		m.modal = md
		return md.form.focusField(0)
	case "x", "delete":
		if worker {
			return nil
		}
		m.modal = confirm("Remove "+a+" from the mesh?",
			"Its mesh.yaml entry and peerings go; the project folder, its VM and its state stay (smolmesh remove --purge deletes those). A running agent is stopped first.",
			func() tea.Cmd {
				return m.run(a, "removing", func() (string, error) { return a + " removed from the mesh", m.b.Remove(m.ctx, a) })
			})
		return nil
	}
	return nil
}

func (v *agentsView) view(m *Model, w, h int) string {
	cards := m.snap.Cards
	if len(cards) == 0 {
		return "\n" + sBold.Render("  No agents yet.") + "\n\n" +
			"  Press " + sKey.Render("a") + " to add a project folder: smolmesh detects its toolchain and writes its entry in " + m.snap.MeshFile + ".\n" +
			sFaint.Render("  No project needs a .smolmesh.yaml of its own; you can configure everything from here.")
	}
	listW := min(64, max(44, w*11/20))
	detailW := w - listW - 1
	stacked := detailW < 36
	if stacked {
		listW, detailW = w, w
	}
	nameW := 8
	for _, c := range cards {
		nameW = max(nameW, lipgloss.Width(c.Address))
	}
	nameW = min(nameW, 24)
	var b strings.Builder
	b.WriteString(sLabel.Render(fit("  AGENT", nameW+2)+"  "+fit("STATE", 11)+" "+fit("LIFE", 9)+" "+fit("INBOX", 5)+" TASK") + "\n")
	top := max(0, v.sel-(h-3))
	for i := top; i < len(cards) && i-top < h-2; i++ {
		c := cards[i]
		name := c.Address
		if c.Kind == "orchestrator" {
			name += sFaint.Render(" ⌘")
		}
		st := cardState(c)
		if busy, ok := m.busy[c.Address]; ok {
			st = sAccent.Render("◌ " + busy)
		}
		life := c.Lifecycle
		if c.Kind == "worker" {
			life = "worker"
		}
		inbox := "-"
		if c.Inbox != nil {
			if n := c.Inbox.Queued + c.Inbox.AwaitingAccept + c.Inbox.AwaitingApproval; n > 0 {
				inbox = fmt.Sprint(n)
				if c.Inbox.AwaitingAccept+c.Inbox.AwaitingApproval > 0 {
					inbox = sBlocked.Render(inbox + "!")
				}
			}
		}
		task := ""
		if c.Task != nil {
			task = *c.Task
		}
		row := fit(name, nameW) + "  " + fit(st, 11) + " " + fit(sFaint.Render(life), 9) + " " + fit(inbox, 5) + " " + task
		if i == v.sel {
			row = sKey.Render("› ") + row
		} else {
			row = "  " + row
		}
		b.WriteString(fit(row, listW) + "\n")
	}
	list := b.String()
	c := cards[v.sel]
	detail := sPanel.Width(detailW).Render(m.agentDetail(c, detailW-4))
	if stacked {
		return list + "\n" + detail
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, list, " ", detail)
}

func (m *Model) agentDetail(c registry.Card, w int) string {
	var b strings.Builder
	line := func(label, value string) {
		if value == "" {
			return
		}
		b.WriteString(sLabel.Render(fit(label, 10)) + " " + truncate(value, max(10, w-11)) + "\n")
	}
	title := sBold.Render(c.Address) + "  " + stateText(c.State)
	if c.StateReason != nil && *c.StateReason != "" {
		title += sFaint.Render(" (" + strings.ReplaceAll(*c.StateReason, "_", " ") + ")")
	}
	b.WriteString(title + "\n")
	if why := m.whyFailed(c); why != "" {
		b.WriteString("\n" + sErr.Render(wrap("✗ "+why, w)) + "\n")
		var next []string
		switch {
		case c.State == state.Error && c.StateReason != nil && state.Reason(*c.StateReason) == state.ReasonStartTimeout:
			next = append(next, sKey.Render("r")+" restarts it")
		case strings.Contains(why, "template"):
			next = append(next, sKey.Render("e")+" fixes its setup", sKey.Render("s")+" tries again")
		default:
			next = append(next, sKey.Render("s")+" tries again")
		}
		next = append(next, sKey.Render("o")+" shows its window in Rex.app", sKey.Render("4")+" has every step")
		b.WriteString(sFaint.Render(strings.Join(next, " · ")) + "\n")
	}
	if c.Description != nil && *c.Description != "" {
		b.WriteString(sFaint.Render(wrap(*c.Description, w)) + "\n")
	}
	b.WriteString("\n")
	kind := string(c.Kind)
	if c.Kind != "worker" {
		kind += " · " + c.Lifecycle
	}
	line("kind", kind)
	model := c.Harness
	if c.Model != nil && *c.Model != "" {
		model += " · " + *c.Model
	}
	line("agent", model)
	if c.Path != nil {
		line("folder", *c.Path)
	}
	if c.Host != nil {
		line("host", *c.Host)
	}
	inbound := c.Inbound
	if c.ApprovalRequired {
		inbound += " · tasks need your approval"
	}
	line("inbound", inbound)
	line("session", c.RexSession)
	if c.Stale != nil && *c.Stale && running(c) {
		line("config", sWarn.Render("changed since it started: r restarts it"))
	}

	out := m.snap.Peers[c.Address]
	var in []string
	for from, to := range m.snap.Peers {
		if slices.Contains(to, c.Address) {
			in = append(in, from)
		}
	}
	sort.Strings(in)
	b.WriteString("\n")
	line("messages", orNone(out))
	line("hears from", orNone(in))
	if c.Inbox != nil {
		var parts []string
		if c.Inbox.Queued > 0 {
			parts = append(parts, fmt.Sprintf("%d queued", c.Inbox.Queued))
		}
		if c.Inbox.AwaitingAccept > 0 {
			parts = append(parts, sBlocked.Render(fmt.Sprintf("%d waiting for you to accept (Messages tab, y)", c.Inbox.AwaitingAccept)))
		}
		if c.Inbox.AwaitingApproval > 0 {
			parts = append(parts, sBlocked.Render(fmt.Sprintf("%d waiting for approval (Messages tab, y)", c.Inbox.AwaitingApproval)))
		}
		line("inbox", strings.Join(parts, ", "))
	}
	if c.Task != nil {
		t := *c.Task
		if c.Trace != nil {
			t += sFaint.Render(" in " + *c.Trace)
		}
		line("working on", t)
	}
	for _, g := range m.snap.Git {
		if g.Agent == c.Address {
			line(".git", sWarn.Render("changed: smolmesh git review "+c.Address))
		}
	}

	if evs := m.events.forAgent(c.Address, 6); len(evs) > 0 {
		b.WriteString("\n" + sLabel.Render("recent") + "\n")
		for _, e := range evs {
			b.WriteString(eventLine(e, w, false) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// whyFailed is why the agent's start failed or it's in error: the
// daemon's reason, else its last failed progress event with the hint.
func (m *Model) whyFailed(c registry.Card) string {
	why := ""
	if l, ok := m.snap.Live[c.Address]; ok && l.StartError != "" {
		why = l.StartError
	} else if c.State != state.Error && c.State != state.Blocked {
		return ""
	}
	// The start's own failure event has the hint, and a build's output
	// the command that failed.
	lastCmd := ""
	for i := len(m.events.list) - 1; i >= 0; i-- {
		e := m.events.list[i]
		if e.Agent != c.Address {
			continue
		}
		if e.Status == progress.Fail && why == "" {
			why = e.Msg
		}
		if e.Status == progress.Fail && !strings.Contains(why, "→") {
			if h := e.Str(progress.DetailHint); h != "" {
				why += " → " + h
			}
			for j := i - 1; j >= 0 && j > i-40; j-- {
				if p := m.events.list[j]; p.Agent == c.Address && strings.HasPrefix(p.Msg, "+ ") {
					lastCmd = strings.TrimPrefix(p.Msg, "+ ")
					break
				}
			}
			break
		}
		if e.Status == progress.Start && e.Step == progress.StepSpec {
			break // a newer start: its failure isn't in yet
		}
	}
	if lastCmd != "" && strings.Contains(why, "init") {
		why += " (the last setup command was: " + lastCmd + ")"
	}
	if why != "" {
		return why
	}
	if c.StateReason != nil && *c.StateReason != "" {
		return "it's in error (" + strings.ReplaceAll(string(*c.StateReason), "_", " ") + "); smolmesh log --agent " + c.Address + " has more"
	}
	return ""
}

func orNone(xs []string) string {
	if len(xs) == 0 {
		return sFaint.Render("nobody (Peers tab)")
	}
	return strings.Join(xs, ", ")
}

// wrap breaks s into lines of at most w cells at spaces.
func wrap(s string, w int) string {
	if w <= 10 {
		return s
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			if line != "" && lipgloss.Width(line+" "+word) > w {
				out = append(out, line)
				line = word
				continue
			}
			if line == "" {
				line = word
			} else {
				line += " " + word
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
