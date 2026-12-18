package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/wire"
)

// logBacklog is how many past log entries the board starts with.
const logBacklog = 400

// maxLog bounds the board's memory.
const maxLog = 2000

// messagesView is the Messages tab: the tasks agents sent each other, held
// ones first, over the board of everything that happened to them.
type messagesView struct {
	sel    int
	lines  []LogLine
	after  int64
	loaded bool
	scroll int // board lines scrolled back from the newest (0: follow)
}

func (v *messagesView) add(lines []LogLine) {
	v.loaded = true
	if len(lines) == 0 {
		return
	}
	v.lines = append(v.lines, lines...)
	if len(v.lines) > maxLog {
		v.lines = slices.Clone(v.lines[len(v.lines)-maxLog:])
	}
	v.after = lines[len(lines)-1].ID
	if v.scroll > 0 {
		v.scroll += len(lines) // stay on what the user is reading
	}
}

// tasks is the task list in the order shown: held, then open, then done,
// newest first within each.
func (v *messagesView) tasks(s Snapshot) []wire.Task {
	ts := slices.Clone(s.Tasks)
	rank := func(t wire.Task) int {
		switch {
		case t.Held == "approval" || t.Held == "accept" || t.Held == "deferred":
			return 0
		case t.Held != "":
			return 1
		case !terminal(t.Status):
			return 2
		}
		return 3
	}
	slices.SortStableFunc(ts, func(a, b wire.Task) int {
		if r := rank(a) - rank(b); r != 0 {
			return r
		}
		return strings.Compare(taskNum(b.TaskID), taskNum(a.TaskID))
	})
	return ts
}

// taskNum makes t-12 sort after t-9.
func taskNum(id string) string { return fmt.Sprintf("%12s", id) }

func terminal(status string) bool {
	switch status {
	case wire.TaskCompleted, wire.TaskFailed, wire.TaskCanceled:
		return true
	}
	return false
}

func (v *messagesView) clamp(s Snapshot) { v.sel = max(0, min(v.sel, len(s.Tasks)-1)) }

// attention is how many tasks wait for the user.
func (v *messagesView) attention(s Snapshot) int {
	n := 0
	for _, t := range s.Tasks {
		if t.Held == "approval" || t.Held == "accept" {
			n++
		}
	}
	return n
}

func (m *Model) selectedTask() (wire.Task, bool) {
	ts := m.messages.tasks(m.snap)
	if len(ts) == 0 {
		return wire.Task{}, false
	}
	return ts[min(m.messages.sel, len(ts)-1)], true
}

func (v *messagesView) key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	n := len(m.snap.Tasks)
	switch k.String() {
	case "up", "k":
		v.sel = max(0, v.sel-1)
		return nil
	case "down", "j":
		v.sel = min(n-1, v.sel+1)
		return nil
	case "pgup", "ctrl+u":
		v.scroll = min(max(0, len(v.lines)-1), v.scroll+10)
		return nil
	case "pgdown", "ctrl+d":
		v.scroll = max(0, v.scroll-10)
		return nil
	case "end", "G":
		v.scroll = 0
		return nil
	}
	t, ok := m.selectedTask()
	if !ok {
		return nil
	}
	switch k.String() {
	case "enter":
		m.modal = &taskModal{id: t.TaskID}
		return nil
	}
	return m.taskKey(t, k.String())
}

// taskKey is what y, n, k (kill) and p do to a task, from the list or its
// details.
func (m *Model) taskKey(t wire.Task, key string) tea.Cmd {
	id := t.TaskID
	switch key {
	case "y":
		switch t.Held {
		case "approval":
			return m.run("", "approving "+id, func() (string, error) { return id + " approved", m.b.Approve(m.ctx, id) })
		case "accept", "deferred":
			return m.run("", "handing "+id+" over", func() (string, error) { return id + " handed to " + t.To + " now", m.b.Accept(m.ctx, id) })
		}
		m.say(id+" isn't waiting for you", true)
	case "n":
		switch t.Held {
		case "approval":
			return m.run("", "denying "+id, func() (string, error) { return id + " denied", m.b.Deny(m.ctx, id) })
		case "accept":
			return m.run("", "deferring "+id, func() (string, error) {
				return id + " deferred: it goes in once nobody is at " + t.To + "'s pane", m.b.Defer(m.ctx, id)
			})
		}
		m.say(id+" isn't waiting for you", true)
	case "x":
		if t.Trace == "" {
			return nil
		}
		tr := t.Trace
		m.modal = confirm("Kill trace "+tr+"?", "Every open task in it is cancelled and nothing more is typed for it. The agents keep running.", func() tea.Cmd {
			return m.run("", "killing "+tr, func() (string, error) {
				ts, err := m.b.Kill(m.ctx, tr)
				return fmt.Sprintf("killed %d task(s) in %s", len(ts), tr), err
			})
		})
	case "p":
		if t.Trace == "" {
			return nil
		}
		tr := t.Trace
		if m.snap.Paused != nil && slices.Contains(m.snap.Paused.Traces, tr) {
			return m.run("", "resuming "+tr, func() (string, error) { _, err := m.b.Resume(m.ctx, tr); return tr + " resumed", err })
		}
		return m.run("", "pausing "+tr, func() (string, error) { _, err := m.b.Pause(m.ctx, tr); return tr + " paused", err })
	}
	return nil
}

func (v *messagesView) view(m *Model, w, h int) string {
	ts := v.tasks(m.snap)
	taskH := min(len(ts)+2, max(4, h*2/5))
	if len(ts) == 0 {
		taskH = 3
	}
	var b strings.Builder
	b.WriteString(sBold.Render("Tasks") + sFaint.Render(fmt.Sprintf("  %d", len(ts))) + "\n")
	if len(ts) == 0 {
		b.WriteString(sFaint.Render("  none yet: agents create tasks with a2a_send_task (or an outside tool over the A2A endpoint)") + "\n")
	}
	fromW := 8
	for _, t := range ts {
		fromW = max(fromW, lipgloss.Width(t.From+" → "+t.To))
	}
	fromW = min(fromW, 30)
	top := max(0, v.sel-(taskH-3))
	for i := top; i < len(ts) && i-top < taskH-1; i++ {
		t := ts[i]
		status := taskStatusStyle(t.Status).Render(t.Status)
		switch t.Held {
		case "approval":
			status = sBlocked.Render("needs approval")
		case "accept":
			status = sBlocked.Render("waiting for you")
		case "":
		default:
			status = sPaused.Render("held: " + t.Held)
		}
		what := t.Message
		if terminal(t.Status) && t.Summary != "" {
			what = "↩ " + t.Summary
		}
		what = strings.Join(strings.Fields(what), " ")
		row := fit(t.TaskID, 7) + " " + fit(t.From+" → "+t.To, fromW) + "  " + fit(status, 16) + " " + sFaint.Render(what)
		if i == min(v.sel, len(ts)-1) {
			row = sKey.Render("› ") + row
		} else {
			row = "  " + row
		}
		b.WriteString(fit(row, w) + "\n")
	}
	tasks := lipgloss.NewStyle().Height(taskH).MaxHeight(taskH).Render(strings.TrimRight(b.String(), "\n"))

	boardH := max(3, h-taskH-1)
	var bb strings.Builder
	title := sBold.Render("Board")
	if v.scroll > 0 {
		title += sWarn.Render(fmt.Sprintf("  scrolled back %d (G follows)", v.scroll))
	} else {
		title += sFaint.Render("  live")
	}
	bb.WriteString(title + "\n")
	end := max(0, len(v.lines)-v.scroll)
	start := max(0, end-(boardH-1))
	if len(v.lines) == 0 {
		bb.WriteString(sFaint.Render("  nothing has happened yet"))
	}
	whoW := 10
	for _, l := range v.lines[start:end] {
		whoW = max(whoW, min(28, lipgloss.Width(l.Who)))
	}
	for _, l := range v.lines[start:end] {
		bb.WriteString(fit(boardLine(l, whoW), w) + "\n")
	}
	return tasks + "\n" + strings.TrimRight(bb.String(), "\n")
}

func boardLine(l LogLine, whoW int) string {
	at := sFaint.Render(l.At.Local().Format("15:04:05"))
	task := l.Task
	what := l.What
	switch {
	case strings.Contains(l.Kind, "fail") || strings.Contains(l.Kind, "denied") || strings.Contains(l.Kind, "killed") || strings.Contains(l.Kind, "canceled"):
		what = sErr.Render(what)
	case l.Kind == "replied" || l.Kind == "landed" || l.Kind == "completed":
		what = sOK.Render(what)
	case l.Kind == "task_created":
		what = sAccent.Render(what)
	case strings.Contains(l.Kind, "held") || strings.Contains(l.Kind, "paused") || strings.Contains(l.Kind, "approval"):
		what = sWarn.Render(what)
	}
	return at + "  " + fit(l.Who, whoW) + "  " + fit(sFaint.Render(task), 6) + " " + what
}

// taskModal shows one task in full.
type taskModal struct{ id string }

func (t *taskModal) find(m *Model) (wire.Task, bool) {
	for _, x := range m.snap.Tasks {
		if x.TaskID == t.id {
			return x, true
		}
	}
	return wire.Task{}, false
}

func (t *taskModal) update(m *Model, msg tea.Msg) (modal, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return t, nil
	}
	switch k.String() {
	case "esc", "q", "enter":
		return nil, nil
	}
	task, ok := t.find(m)
	if !ok {
		return nil, nil
	}
	cmd := m.taskKey(task, k.String())
	if m.modal != t { // taskKey opened a confirm
		return m.modal, cmd
	}
	return t, cmd
}

func (t *taskModal) view(m *Model, w int) string {
	task, ok := t.find(m)
	if !ok {
		return sModal.Render(t.id + " is gone (esc)")
	}
	inner := w - 6
	var b strings.Builder
	b.WriteString(sTitle.Render(task.TaskID) + "  " + sBold.Render(task.From+" → "+task.To) + "  " + taskStatusStyle(task.Status).Render(task.Status) + "\n")
	var meta []string
	if task.Trace != "" {
		meta = append(meta, "trace "+task.Trace)
	}
	if task.Hop > 0 {
		meta = append(meta, fmt.Sprintf("hop %d", task.Hop))
	}
	if task.ElapsedS > 0 {
		meta = append(meta, "for "+short(time.Duration(task.ElapsedS)*time.Second))
	}
	if task.PeerState != "" {
		meta = append(meta, task.PeerState)
	}
	if len(meta) > 0 {
		b.WriteString(sFaint.Render(strings.Join(meta, " · ")) + "\n")
	}
	if task.Held != "" {
		why := map[string]string{
			"approval": task.To + " needs your approval for every task: y approves, n denies",
			"accept":   "held because someone is at " + task.To + "'s pane (or its inbound is ask): y hands it over now, n defers it",
			"deferred": "deferred: it goes in once nobody is at " + task.To + "'s pane (y hands it over now)",
			"paused":   "paused: P (all) or p (this trace) resumes",
			"workers":  "waiting for a free ephemeral worker",
		}[task.Held]
		b.WriteString("\n" + sBlocked.Render(wrap(why, inner)) + "\n")
	}
	section := func(name, text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		lines := strings.Split(wrap(text, inner), "\n")
		if len(lines) > 14 {
			lines = append(lines[:14], sFaint.Render(fmt.Sprintf("… %d more lines (smolmesh log --task %s)", len(lines)-14, task.TaskID)))
		}
		b.WriteString("\n" + sLabel.Render(name) + "\n" + strings.Join(lines, "\n") + "\n")
	}
	section("message", task.Message)
	section("reply", task.Summary)
	if task.Error != "" {
		b.WriteString("\n" + sErr.Render(wrap(task.Error, inner)) + "\n")
	}
	if a := task.Artifacts; a != nil {
		var parts []string
		if a.Branch != "" {
			parts = append(parts, "branch "+a.Branch)
		}
		if a.Commit != "" {
			parts = append(parts, "commit "+a.Commit[:min(len(a.Commit), 10)])
		}
		if a.Tests != "" {
			parts = append(parts, "tests: "+a.Tests)
		}
		if len(a.Files) > 0 {
			parts = append(parts, fmt.Sprintf("%d file(s)", len(a.Files)))
		}
		if len(parts) > 0 {
			b.WriteString("\n" + sLabel.Render("artifacts") + " " + strings.Join(parts, " · ") + "\n")
		}
		if a.Breaking != "" {
			b.WriteString(sWarn.Render("breaking: "+a.Breaking) + "\n")
		}
	}
	var hist []string
	for _, l := range m.messages.lines {
		if l.Task == task.TaskID {
			hist = append(hist, sFaint.Render(l.At.Local().Format("15:04:05"))+"  "+truncate(l.Who+"  "+l.What, inner-10))
		}
	}
	if len(hist) > 0 {
		if len(hist) > 10 {
			hist = hist[len(hist)-10:]
		}
		b.WriteString("\n" + sLabel.Render("history") + "\n" + strings.Join(hist, "\n") + "\n")
	}
	keys := []string{}
	if task.Held == "approval" {
		keys = append(keys, sKey.Render("y")+" approve", sKey.Render("n")+" deny")
	} else if task.Held == "accept" || task.Held == "deferred" {
		keys = append(keys, sKey.Render("y")+" hand over now")
		if task.Held == "accept" {
			keys = append(keys, sKey.Render("n")+" defer")
		}
	}
	if task.Trace != "" && !terminal(task.Status) {
		keys = append(keys, sKey.Render("x")+" kill trace", sKey.Render("p")+" pause/resume trace")
	}
	keys = append(keys, sKey.Render("esc")+" close")
	b.WriteString("\n" + strings.Join(keys, sFaint.Render(" · ")))
	return sModal.Width(w).Render(b.String())
}
