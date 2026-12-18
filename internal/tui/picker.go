package tui

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/rexattach"
	"github.com/smolmesh/smolmesh/internal/state"
)

// PickAgent is one agent in the go-to picker, with its windows (none when
// it isn't running).
type PickAgent struct {
	Card    registry.Card
	Windows []Window
}

// PickRequest is what the go-to picker shows.
type PickRequest struct {
	Agents []PickAgent
	Here   Spot   // where the user is (Window by ID)
	Prefix string // the attach prefix, for the key help
	Detach string // the detach key
	// Peek reads the last lines of a window for the preview (nil: none).
	Peek func(ctx context.Context, s Spot, lines int) ([]string, error)
}

// PickResult is what the user chose.
type PickResult struct {
	Spot
	Shell  bool // a new shell in Spot.Agent's VM
	Detach bool // back to the dashboard
	Cancel bool // stay where they were
}

// Pick shows the go-to picker on the terminal until the user picks a
// window, asks for a shell or detaches. smolmesh attach runs it between two
// attaches, with the terminal in raw mode, so it owns the whole screen.
//
// It reads keys itself, one read at a time, and sends the terminal no
// queries: nothing is left reading in, and no late reply is typed into
// the next window.
func Pick(ctx context.Context, req PickRequest, in io.Reader, out io.Writer, size func() (int, int, error)) (PickResult, error) {
	p := newPicker(ctx, req)
	var mu sync.Mutex
	draw := func() {
		if size != nil {
			if w, h, err := size(); err == nil && w > 0 && h > 0 {
				p.w, p.h = w, h
			}
		}
		screen := strings.ReplaceAll(p.render(), "\n", "\r\n")
		io.WriteString(out, "\x1b[H\x1b[2J\x1b]2;smolmesh: go to\x07"+screen)
	}
	peek := func() {
		cmd := p.peekCmd()
		if cmd == nil {
			return
		}
		go func() {
			msg, _ := cmd().(peekMsg)
			mu.Lock()
			defer mu.Unlock()
			if !p.done && p.gotPeek(msg) {
				draw()
			}
		}()
	}
	io.WriteString(out, "\x1b[?1049h\x1b[?25l")
	defer io.WriteString(out, "\x1b[?25h\x1b[?1049l")
	mu.Lock()
	draw()
	peek()
	mu.Unlock()
	buf := make([]byte, 256)
	var pend []byte
	for {
		n, err := in.Read(buf)
		pend = append(pend, buf[:n]...)
		mu.Lock()
		for len(pend) > 0 && !p.done {
			name, used, release := rexattach.DecodeKey(pend)
			if used == 0 {
				break
			}
			pend = pend[used:]
			if !release {
				p.press(name)
			}
		}
		if p.done {
			mu.Unlock()
			return p.res, nil
		}
		draw()
		peek()
		mu.Unlock()
		if err != nil {
			return PickResult{Cancel: true}, nil
		}
		if ctx.Err() != nil {
			return PickResult{Cancel: true}, ctx.Err()
		}
	}
}

// pickRow is one line of the picker: an agent's window, or an agent with
// none (stopped: picking it starts it).
type pickRow struct {
	agent int
	win   int // -1: the agent's header line
	pick  bool
}

type picker struct {
	ctx  context.Context
	req  PickRequest
	rows []pickRow
	sel  int
	w, h int
	res  PickResult
	done bool
	peek []string
	at   Spot // the spot peek is of
	help bool
}

type peekMsg struct {
	at    Spot
	lines []string
	err   error
}

func newPicker(ctx context.Context, req PickRequest) *picker {
	if req.Prefix == "" {
		req.Prefix = "ctrl-]"
	}
	if req.Detach == "" {
		req.Detach = `ctrl-\`
	}
	p := &picker{ctx: ctx, req: req, w: 100, h: 30, res: PickResult{Cancel: true}}
	for i, a := range req.Agents {
		if len(a.Windows) == 0 {
			p.rows = append(p.rows, pickRow{agent: i, win: -1, pick: true})
			continue
		}
		p.rows = append(p.rows, pickRow{agent: i, win: -1})
		for j, w := range a.Windows {
			if a.Card.Address == req.Here.Agent && (w.ID == req.Here.Window || w.Label == req.Here.Window) {
				p.sel = len(p.rows)
			}
			p.rows = append(p.rows, pickRow{agent: i, win: j, pick: true})
		}
	}
	if len(p.rows) > 0 && !p.rows[p.sel].pick {
		p.move(1)
	}
	return p
}

func (p *picker) spot() (Spot, bool) {
	if len(p.rows) == 0 {
		return Spot{}, false
	}
	r := p.rows[p.sel]
	a := p.req.Agents[r.agent]
	s := Spot{Agent: a.Card.Address}
	if r.win >= 0 {
		s.Window = a.Windows[r.win].ID
	}
	return s, true
}

// move goes d rows, skipping headers, staying in the list.
func (p *picker) move(d int) {
	for i := p.sel + d; i >= 0 && i < len(p.rows); i += d {
		if p.rows[i].pick {
			p.sel = i
			return
		}
	}
}

func (p *picker) peekCmd() func() any {
	s, ok := p.spot()
	if !ok || p.req.Peek == nil || s.Window == "" {
		p.peek, p.at = nil, s
		return nil
	}
	if s == p.at {
		return nil
	}
	p.at = s
	lines := max(3, p.h-len(p.rows)-8)
	return func() any {
		ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
		defer cancel()
		l, err := p.req.Peek(ctx, s, lines)
		return peekMsg{s, l, err}
	}
}

// gotPeek takes a preview read; it reports whether it's for the row the
// cursor is on.
func (p *picker) gotPeek(msg peekMsg) bool {
	if msg.at != p.at {
		return false
	}
	p.peek = msg.lines
	if msg.err != nil {
		p.peek = []string{"(" + msg.err.Error() + ")"}
	}
	return true
}

func (p *picker) finish(r PickResult) {
	p.res, p.done = r, true
}

// press handles one key, by name (as rexattach.DecodeKey and Bubble Tea
// name them).
func (p *picker) press(name string) {
	if p.help {
		p.help = false
		return
	}
	s, ok := p.spot()
	switch name {
	case "up", "k":
		p.move(-1)
	case "down", "j":
		p.move(1)
	case "g":
		p.sel = 0
		if len(p.rows) > 0 && !p.rows[0].pick {
			p.move(1)
		}
	case "G":
		p.sel = len(p.rows) - 1
		if p.sel >= 0 && !p.rows[p.sel].pick {
			p.move(-1)
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		// window N of the agent under the cursor
		if !ok {
			return
		}
		n := int(name[0] - '1')
		a := p.rows[p.sel].agent
		for i, r := range p.rows {
			if r.agent == a && r.win == n {
				p.sel = i
				s, _ = p.spot()
				p.finish(PickResult{Spot: s})
				return
			}
		}
	case "enter", "l", "right", "space":
		if ok {
			p.finish(PickResult{Spot: s})
		}
	case "c":
		if ok {
			p.finish(PickResult{Spot: Spot{Agent: s.Agent}, Shell: true})
		}
	case "ctrl+\\", "d":
		p.finish(PickResult{Detach: true})
	case "?":
		p.help = true
	case "esc", "q", "ctrl+c", "ctrl+]", "tab":
		p.finish(PickResult{Cancel: true})
	}
}

func (p *picker) render() string {
	if p.done {
		return ""
	}
	var b strings.Builder
	b.WriteString(sTitle.Render("Go to") + sFaint.Render("  an agent's window: enter shows it here") + "\n\n")
	if p.help {
		for _, l := range AttachHelp(p.req.Prefix, p.req.Detach) {
			b.WriteString(l + "\n")
		}
		b.WriteString("\n" + sFaint.Render("any key closes this"))
		return b.String()
	}
	nameW := 8
	for _, a := range p.req.Agents {
		nameW = max(nameW, lipgloss.Width(a.Card.Address))
	}
	if len(p.rows) == 0 {
		b.WriteString(sFaint.Render("  no agents in the mesh") + "\n")
	}
	for i, r := range p.rows {
		a := p.req.Agents[r.agent]
		mark := "  "
		if i == p.sel {
			mark = sKey.Render("› ")
		}
		var line string
		if r.win < 0 {
			line = sBold.Render(fit(a.Card.Address, nameW)) + "  " + cardState(a.Card)
			if a.Card.Kind == "worker" {
				line += sFaint.Render("  worker")
			}
			if len(a.Windows) == 0 && r.pick {
				switch {
				case a.Card.Host != nil && *a.Card.Host != "":
					line += sFaint.Render("  on " + *a.Card.Host + ": enter attaches over ssh")
				case !running(a.Card):
					line += sFaint.Render("  enter starts it")
				}
			}
			if needsYou(a.Card) {
				line += "  " + sBlocked.Render("needs you")
			}
		} else {
			w := a.Windows[r.win]
			line = "  " + sFaint.Render(fmt.Sprintf("%d ", r.win+1)) + w.Label
			if a.Card.Address == p.req.Here.Agent && (w.ID == p.req.Here.Window || w.Label == p.req.Here.Window) {
				line += sFaint.Render("  ← you were here")
			}
		}
		b.WriteString(truncate(mark+line, p.w) + "\n")
	}
	if s, ok := p.spot(); ok && s.Window != "" && len(p.peek) > 0 {
		title := s.Agent
		for _, a := range p.req.Agents {
			for _, w := range a.Windows {
				if a.Card.Address == s.Agent && w.ID == s.Window {
					title += " · " + w.Label
				}
			}
		}
		b.WriteString("\n" + sLabel.Render("── "+title+" "+strings.Repeat("─", max(0, p.w-lipgloss.Width(title)-5))) + "\n")
		for _, l := range p.peek {
			b.WriteString(truncate(l, p.w) + "\n")
		}
	}
	keys := [][2]string{{"enter", "go"}, {"↑↓ jk", "move"}, {"1–9", "window"}, {"c", "new shell"}, {"esc", "stay"}, {p.req.Detach, "dashboard"}, {"?", "keys while attached"}}
	var parts []string
	for _, x := range keys {
		parts = append(parts, sKey.Render(x[0])+" "+sFaint.Render(x[1]))
	}
	body := b.String()
	pad := max(0, p.h-lipgloss.Height(body)-1)
	return body + strings.Repeat("\n", pad) + truncate(strings.Join(parts, "  "), p.w)
}

// NeedsYou reports whether the agent waits for a person: at a prompt or
// dialog, or holding a task for your accept or approval.
func NeedsYou(c registry.Card) bool { return needsYou(c) }

func needsYou(c registry.Card) bool {
	if c.State == state.Blocked {
		return true
	}
	return c.Inbox != nil && c.Inbox.AwaitingAccept+c.Inbox.AwaitingApproval > 0
}
