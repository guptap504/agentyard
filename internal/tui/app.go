package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/progress"
)

// Run shows the UI on this terminal until the user quits.
func Run(ctx context.Context, b Backend) error {
	p := tea.NewProgram(New(ctx, b), tea.WithContext(ctx))
	_, err := p.Run()
	return err
}

type tab int

const (
	tabAgents tab = iota
	tabMessages
	tabPeers
	tabEvents
)

var tabNames = []string{"Agents", "Messages", "Peers", "Events"}

// pollEvery is how often the snapshot and the log are read again.
const pollEvery = time.Second

// Model is the whole UI.
type Model struct {
	ctx context.Context
	b   Backend

	snap   Snapshot
	loaded bool
	w, h   int
	tab    tab

	agents   agentsView
	messages messagesView
	peers    peersView
	events   eventsView

	modal     modal         // nil: none
	attaching string        // the agent the attach notice is for
	attachReq AttachRequest // what it attaches to
	help      bool

	toast      string
	toastErr   bool
	toastUntil time.Time
	toastAt    time.Time
	busy       map[string]string // agent (or "" for the mesh) → what's being done

	evStop   context.CancelFunc // the events subscription, while there's one
	evActive bool
}

// New is the UI's model, for tea.NewProgram (and tests).
func New(ctx context.Context, b Backend) *Model {
	return &Model{ctx: ctx, b: b, busy: map[string]string{}, w: 100, h: 30}
}

// --- messages ---

type snapMsg Snapshot
type tickMsg time.Time
type logMsg struct {
	lines []LogLine
	err   error
}
type eventMsg progress.Event
type eventsEndMsg struct{ err error }

// doneMsg ends an action: its key in busy, and what to tell the user.
type doneMsg struct {
	key  string
	text string
	err  error
}

// attachedMsg is the end of an attach (the UI is back on screen).
type attachedMsg struct {
	agent string
	err   error
	at    Spot // where the user left (they may have switched while attached)
}

// --- commands ---

func (m *Model) snapshot() tea.Cmd {
	return func() tea.Msg { return snapMsg(m.b.Snapshot(m.ctx)) }
}

func tick() tea.Cmd {
	return tea.Tick(pollEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *Model) readLog() tea.Cmd {
	after, first := m.messages.after, !m.messages.loaded
	return func() tea.Msg {
		limit := 0
		if first {
			limit = logBacklog
		}
		lines, err := m.b.Log(m.ctx, after, limit)
		return logMsg{lines, err}
	}
}

// subscribe starts following the daemon's progress events.
func (m *Model) subscribe() tea.Cmd {
	if m.evActive {
		return nil
	}
	m.evActive = true
	ctx, stop := context.WithCancel(m.ctx)
	m.evStop = stop
	return func() tea.Msg {
		ch, err := m.b.Events(ctx)
		if err != nil {
			stop()
			return eventsEndMsg{err}
		}
		return subscribedMsg{ch}
	}
}

// subscribedMsg hands the events channel to Update, which owns the model.
type subscribedMsg struct{ ch <-chan progress.Event }

func waitEvent(ch <-chan progress.Event) tea.Cmd {
	return func() tea.Msg {
		e, ok := <-ch
		if !ok {
			return eventsEndMsg{}
		}
		return eventMsg(e)
	}
}

// run does an action in the background and reports how it went.
func (m *Model) run(key, doing string, fn func() (string, error)) tea.Cmd {
	m.busy[key] = doing
	return func() tea.Msg {
		text, err := fn()
		return doneMsg{key: key, text: text, err: err}
	}
}

// say shows text in the footer: for 4 s, or an error until a key is
// pressed (at least 2 s after it came).
func (m *Model) say(text string, isErr bool) {
	m.toast, m.toastErr, m.toastAt = text, isErr, time.Now()
	m.toastUntil = m.toastAt.Add(4 * time.Second)
	if isErr {
		m.toastUntil = m.toastAt.Add(24 * time.Hour)
	}
}

// --- tea.Model ---

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.snapshot(), m.readLog(), tick())
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case snapMsg:
		m.snap, m.loaded = Snapshot(msg), true
		m.agents.clamp(len(m.snap.Cards))
		m.messages.clamp(m.snap)
		m.peers.clamp(m.snap)
		look := m.refreshLook()
		if m.snap.Daemon != nil {
			return m, tea.Batch(m.subscribe(), look)
		}
		return m, look
	case tickMsg:
		return m, tea.Batch(m.snapshot(), m.readLog(), tick(), m.refreshLook())
	case lookMsg:
		m.agents.gotLook(msg)
		if msg.window != m.agents.winID {
			return m, m.refreshLook() // the user picked another window meanwhile
		}
		return m, nil
	case logMsg:
		if msg.err == nil {
			m.messages.add(msg.lines)
		}
		return m, nil
	case subscribedMsg:
		m.events.ch = msg.ch
		return m, waitEvent(msg.ch)
	case eventMsg:
		e := progress.Event(msg)
		m.events.add(e)
		if e.Final() && e.Agent != "" {
			// A start or a restart ended: say how, wherever the user is.
			if e.Status == progress.Fail {
				s := e.Agent + ": " + e.Msg
				if h := e.Str(progress.DetailHint); h != "" {
					s += " → " + h
				}
				m.say(s, true)
			} else if e.Op == progress.OpUp || e.Op == progress.OpOpen || e.Op == progress.OpRestart {
				m.say(e.Agent+": "+e.Msg, false)
			}
		}
		return m, tea.Batch(waitEvent(m.events.ch), m.snapshot())
	case eventsEndMsg:
		m.evActive = false
		if m.evStop != nil {
			m.evStop()
		}
		return m, nil
	case doneMsg:
		delete(m.busy, msg.key)
		if msg.err != nil {
			m.say(msg.err.Error(), true)
		} else if msg.text != "" {
			m.say(msg.text, false)
		}
		return m, m.snapshot()
	case attachedMsg:
		from := msg.agent
		if msg.at.Agent != "" {
			from = msg.at.Agent
			m.selectSpot(msg.at)
		}
		if msg.err != nil {
			m.say(fmt.Sprintf("attach %s: %v", msg.agent, msg.err), true)
		} else {
			m.say("back from "+from+"; it keeps running", false)
		}
		return m, tea.Batch(m.snapshot(), m.refreshLook())
	case attachNowMsg:
		if m.attaching == msg.agent {
			return m, m.attachNow(msg.agent)
		}
		return m, nil
	case planMsg, addedMsg:
		if m.modal != nil {
			md, cmd := m.modal.update(m, msg)
			m.modal = md
			return m, cmd
		}
		return m, nil
	}

	if m.modal != nil {
		md, cmd := m.modal.update(m, msg)
		m.modal = md
		return m, cmd
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if m.toastErr && m.toast != "" && time.Since(m.toastAt) > 2*time.Second {
		m.toast = "" // read: the key does what it does too
	}
	if m.help {
		m.help = false
		return m, nil
	}
	switch k.String() {
	case "ctrl+c", "q":
		if m.evStop != nil {
			m.evStop()
		}
		return m, tea.Quit
	case "?":
		m.help = true
		return m, nil
	case "tab":
		m.tab = (m.tab + 1) % tab(len(tabNames))
		return m, m.refreshLook()
	case "shift+tab":
		m.tab = (m.tab + tab(len(tabNames)) - 1) % tab(len(tabNames))
		return m, m.refreshLook()
	case "1", "2", "3", "4":
		m.tab = tab(k.String()[0] - '1')
		return m, m.refreshLook()
	case "ctrl+r":
		return m, m.snapshot()
	case "P":
		return m, m.togglePauseAll()
	case "K":
		m.modal = confirm("Kill every open task?", "Every open task in every trace is cancelled and nothing more is typed for it. Agents keep running.", func() tea.Cmd {
			return m.run("", "killing", func() (string, error) {
				t, err := m.b.Kill(m.ctx, "")
				return fmt.Sprintf("killed %d task(s)", len(t)), err
			})
		})
		return m, nil
	case "U":
		return m, m.run("", "starting", func() (string, error) {
			res, err := m.b.Start(m.ctx, nil)
			return summarize(res), err
		})
	case "D":
		m.modal = confirm("Stop everything?", "Every agent stops, then the daemon exits (smolmesh down).", func() tea.Cmd {
			return m.run("", "stopping all", func() (string, error) { return "everything stopped", m.b.Down(m.ctx) })
		})
		return m, nil
	case "R":
		if m.snap.Daemon == nil {
			m.say("no daemon runs: U starts it with the resident agents", true)
			return m, nil
		}
		return m, m.run("", "restarting the daemon", func() (string, error) { return m.b.RestartDaemon(m.ctx) })
	case "a":
		md, cmd := newAddWizard(m)
		m.modal = md
		return m, cmd
	}
	switch m.tab {
	case tabAgents:
		return m, m.agents.key(m, k)
	case tabMessages:
		return m, m.messages.key(m, k)
	case tabPeers:
		return m, m.peers.key(m, k)
	case tabEvents:
		return m, m.events.key(m, k)
	}
	return m, nil
}

// selectSpot selects an agent (and its window) in the Agents tab.
func (m *Model) selectSpot(at Spot) {
	for i, c := range m.snap.Cards {
		if c.Address == at.Agent {
			if m.agents.sel != i || m.agents.lookAgent != at.Agent {
				m.agents.look, m.agents.lookAgent = Look{}, at.Agent
			}
			m.agents.sel, m.agents.winID = i, at.Window
			m.tab = tabAgents
			return
		}
	}
}

func (m *Model) togglePauseAll() tea.Cmd {
	if p := m.snap.Paused; p != nil && p.All {
		return m.run("", "resuming", func() (string, error) {
			t, err := m.b.Resume(m.ctx, "")
			return fmt.Sprintf("delivery resumed (%d held task(s) released)", len(t)), err
		})
	}
	return m.run("", "pausing", func() (string, error) {
		_, err := m.b.Pause(m.ctx, "")
		return "delivery paused: nothing is typed or started until you resume (P)", err
	})
}

func summarize(res map[string]string) string {
	if len(res) == 0 {
		return "nothing to start"
	}
	var parts []string
	for _, a := range sortedKeys(res) {
		parts = append(parts, a+": "+res[a])
	}
	return strings.Join(parts, " · ")
}

// --- view ---

func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "smolmesh"
	return v
}

func (m *Model) render() string {
	header := m.header()
	footer := m.footer()
	bodyH := max(5, m.h-lipgloss.Height(header)-lipgloss.Height(footer))
	var body string
	switch {
	case !m.loaded:
		body = sFaint.Render("\n  reading the mesh…")
	case m.tab == tabAgents:
		body = m.agents.view(m, m.w, bodyH)
	case m.tab == tabMessages:
		body = m.messages.view(m, m.w, bodyH)
	case m.tab == tabPeers:
		body = m.peers.view(m, m.w, bodyH)
	case m.tab == tabEvents:
		body = m.events.view(m, m.w, bodyH)
	}
	body = lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).Render(body)
	screen := header + "\n" + body + "\n" + footer
	switch {
	case m.attaching != "":
		return m.attachScreen()
	case m.help:
		return overlay(screen, m.helpView(), m.w, m.h)
	case m.modal != nil:
		return overlay(screen, m.modal.view(m, min(m.w-4, 100)), m.w, m.h)
	}
	return screen
}

func (m *Model) header() string {
	left := sTitle.Render("smolmesh")
	var parts []string
	if d := m.snap.Daemon; d != nil {
		parts = append(parts, sOK.Render("● daemon")+sFaint.Render(fmt.Sprintf(" pid %d, up %s", d.PID, short(time.Since(d.Started)))))
		if !d.Login.IsZero() {
			left := time.Until(d.Login)
			s := "login " + short(left)
			switch {
			case left <= 0:
				parts = append(parts, sErr.Render("login expired: run claude on the host"))
			case left < time.Hour:
				parts = append(parts, sWarn.Render(s))
			default:
				parts = append(parts, sFaint.Render(s))
			}
		}
		if m.snap.DaemonOlder {
			parts = append(parts, sErr.Render("⚠ the daemon is an older smolmesh build: R restarts it (agents keep running)"))
		}
		if d.MeshError != "" {
			parts = append(parts, sErr.Render("mesh.yaml has errors: the daemon runs the last good one (4 shows them)"))
		}
		if d.Notice != "" {
			parts = append(parts, sWarn.Render("⚠ "+d.Notice))
		} else if d.LastError != "" {
			parts = append(parts, sErr.Render("✗ login: "+d.LastError))
		}
	} else if m.loaded {
		parts = append(parts, sGrey.Render("○ no daemon")+sFaint.Render(" (U starts the resident agents)"))
	}
	if p := m.snap.Paused; p != nil && (p.All || len(p.Traces) > 0) {
		if p.All {
			parts = append(parts, sPaused.Render("⏸ PAUSED (P resumes)"))
		} else {
			parts = append(parts, sPaused.Render(fmt.Sprintf("⏸ %d trace(s) paused", len(p.Traces))))
		}
	}
	for _, l := range m.snap.Links {
		if l.Up {
			parts = append(parts, sOK.Render("⇄ "+l.Host))
		} else if l.Dials {
			parts = append(parts, sErr.Render("⇄ "+l.Host+" down"))
		}
	}
	if n := len(m.snap.Warnings); n > 0 {
		parts = append(parts, sWarn.Render(fmt.Sprintf("⚠ %d config warning(s) (4 shows them)", n)))
	}
	if n := len(m.snap.Git); n > 0 {
		parts = append(parts, sWarn.Render(fmt.Sprintf("⚠ .git changed in %d project(s)", n)))
	}
	// As many items per line as fit: none is cut off.
	sep := sFaint.Render("  ·  ")
	line1, cur := "", left
	for _, p := range parts {
		if lipgloss.Width(cur+sep+p) > m.w && cur != left {
			line1 += cur + "\n"
			cur = "  " + p
			continue
		}
		if cur == left {
			cur += "  " + p
		} else {
			cur += sep + p
		}
	}
	line1 += cur
	var tabs []string
	for i, n := range tabNames {
		label := fmt.Sprintf("%d %s", i+1, n)
		if i == int(tabMessages) {
			if c := m.messages.attention(m.snap); c > 0 {
				label += sBlocked.Render(fmt.Sprintf(" %d", c))
			}
		}
		if tab(i) == m.tab {
			tabs = append(tabs, sTabOn.Render(label))
		} else {
			tabs = append(tabs, sTabOff.Render(label))
		}
	}
	return line1 + "\n" + strings.Join(tabs, "   ")
}

func (m *Model) footer() string {
	var line string
	switch {
	case m.toast != "" && time.Now().Before(m.toastUntil):
		if m.toastErr {
			// The whole error, up to 4 lines: it is what to do next.
			lines := strings.Split(wrap("✗ "+m.toast, max(20, m.w-2)), "\n")
			if len(lines) > 4 {
				lines = append(lines[:3], truncate(strings.Join(lines[3:], " "), m.w-2))
			}
			for i := range lines {
				lines[i] = sErr.Render(lines[i])
			}
			return strings.Join(lines, "\n")
		}
		line = sOK.Render("✓ ") + m.toast
	case len(m.busy) > 0:
		var parts []string
		for _, k := range sortedKeys(m.busy) {
			if k == "" {
				parts = append(parts, m.busy[k]+"…")
			} else {
				parts = append(parts, k+": "+m.busy[k]+"…")
			}
		}
		line = sAccent.Render("◌ " + strings.Join(parts, " · "))
	case m.snap.Err != nil:
		return sErr.Render(wrap("✗ "+m.snap.Err.Error(), max(20, m.w-2)))
	default:
		line = m.hints()
	}
	return truncate(line, m.w)
}

func (m *Model) hints() string {
	var h [][2]string
	switch m.tab {
	case tabAgents:
		h = [][2]string{{"enter", "attach (ctrl-\\ back)"}, {"←→", "window"}, {"c", "shell"}, {"s", "start/stop"}, {"r", "restart"}, {"e", "edit"}, {"o", "Rex.app"}, {"a", "add"}, {"x", "remove"}}
	case tabMessages:
		h = [][2]string{{"↑↓", "task"}, {"enter", "details"}, {"y", "accept/approve"}, {"n", "deny/defer"}, {"x", "kill trace"}, {"p", "pause trace"}}
	case tabPeers:
		h = [][2]string{{"←↑↓→", "move"}, {"space", "allow/forbid"}, {"b", "both ways"}}
	case tabEvents:
		h = [][2]string{{"↑↓", "scroll"}, {"f", "follow"}, {"c", "clear"}}
	}
	h = append(h, [2]string{"P", "pause all"}, [2]string{"?", "help"}, [2]string{"q", "quit"})
	var parts []string
	for _, x := range h {
		parts = append(parts, sKey.Render(x[0])+" "+sFaint.Render(x[1]))
	}
	return strings.Join(parts, "  ")
}

func (m *Model) helpView() string {
	rows := [][2]string{
		{"1–4, tab", "switch tabs"},
		{"a", "add a project folder (detects its toolchain, writes mesh.yaml)"},
		{"U", "start every resident agent (smolmesh up)"},
		{"D / R", "stop everything and the daemon (smolmesh down) / restart the daemon only"},
		{"P", "pause / resume all delivery"},
		{"K", "kill every open task"},
		{"ctrl+r", "refresh now"},
		{"", ""},
		{"Agents", ""},
		{"enter", "attach: the agent's Claude (or the window picked) in this terminal; ctrl-\\ comes back here"},
		{"← →", "pick one of the agent's windows (claude, shells, nvim…): the preview shows it"},
		{"c", "a new shell in the agent's VM, attached"},
		{"v", "the preview fills the panel / back"},
		{"s / r", "start or stop / restart (picks up config changes)"},
		{"e", "edit the project's settings in mesh.yaml"},
		{"o", "show its session in Rex.app"},
		{"x", "remove the project from the mesh"},
		{"", ""},
		{"Messages", ""},
		{"enter", "a task's full message and reply"},
		{"y / n", "accept or approve a held task / defer or deny it"},
		{"x / p", "kill / pause (or resume) the selected task's trace"},
		{"", ""},
		{"Peers", ""},
		{"space / b", "allow or forbid row → column / both ways"},
	}
	attached := [][2]string{{"While attached: ctrl-] then", ""}}
	for _, k := range AttachKeys {
		attached = append(attached, [2]string{keyLabel(k.Keys), k.Doc})
	}
	attached = append(attached, [2]string{"ctrl-]", "types ctrl-] itself; esc cancels"}, [2]string{"ctrl-\\", "alone: back here"})
	col := func(rows [][2]string) string {
		var b strings.Builder
		for _, r := range rows {
			switch {
			case r[0] == "" && r[1] == "":
				b.WriteString("\n")
			case r[1] == "":
				b.WriteString(sBold.Render(r[0]) + "\n")
			default:
				b.WriteString(sKey.Render(fit(r[0], 10)) + " " + r[1] + "\n")
			}
		}
		return strings.TrimRight(b.String(), "\n")
	}
	var b strings.Builder
	b.WriteString(sTitle.Render("Keys") + "\n\n")
	if two := lipgloss.JoinHorizontal(lipgloss.Top, col(rows), "    ", col(attached)); lipgloss.Width(two)+6 <= m.w {
		b.WriteString(two + "\n")
	} else {
		b.WriteString(col(append(append(rows, [2]string{"", ""}), attached...)) + "\n")
	}
	b.WriteString("\n" + sFaint.Render("any key closes this"))
	return sModal.Render(b.String())
}

// overlay centres box over the screen.
func overlay(screen, box string, w, h int) string {
	bw, bh := lipgloss.Width(box), lipgloss.Height(box)
	x, y := max(0, (w-bw)/2), max(0, (h-bh)/3)
	lines := strings.Split(screen, "\n")
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i, bl := range strings.Split(box, "\n") {
		if y+i >= len(lines) {
			break
		}
		bg := []rune(stripANSI(lines[y+i]))
		if len(bg) > x {
			bg = bg[:x]
		}
		left := string(bg) + strings.Repeat(" ", x-len(bg))
		lines[y+i] = sFaint.Render(left) + bl
	}
	return strings.Join(lines, "\n")
}

// short is a duration for people: 45s, 12m, 3h 5m, 2d.
func short(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
