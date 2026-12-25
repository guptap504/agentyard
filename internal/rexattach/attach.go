package rexattach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/ttyfilter"
)

// Options says what to attach to and how.
type Options struct {
	Addr      string // the Rex server (unix:///path, /path or host:port)
	SessionID string // the session's Rex ID; or Session, its label
	Session   string
	Window    string // the window's label ("" = the session's active window)
	Block     string // a block ID; wins over Window
	ReadOnly  bool   // watch only: no ownership, no input but the detach key
	Detach    DetachKey
	// NoDetach turns the detach key off: every key is typed, and the
	// attach ends only when ctx ends or the block's program does. For a
	// GUI, which detaches by closing the view (spike P15).
	NoDetach bool
	Version  string // agentyard's version, shown to Rex
	Title    string // the terminal's title while attached ("" leaves it)
	// Prefix, when it has a Name, is a key whose next key is looked up in
	// Bind instead of typed: a bound key ends the attach with that
	// Result.Action, so the caller can switch to another window or agent.
	// The prefix pressed twice types it once; Esc or an unbound key
	// cancels it. The detach key detaches after the prefix too.
	Prefix      DetachKey
	Bind        map[string]string // key name ("n", "N", "1", "tab", "left"…) → action
	PrefixTitle string            // the title while a key after the prefix is awaited
	// Clear paints the block over what's on screen, for a switch from
	// another attach, instead of scrolling the screen into the scrollback.
	Clear bool
	// Replace paints the block in place of everything Out holds, its
	// scrollback too: for a view that only ever shows this block (a GUI
	// pane, attached again after its last attach ended), where what it
	// holds is an older copy of the same history. When the block is on
	// the alternate screen, which Rex sends without the history, the
	// history Out holds is kept.
	Replace bool
	// History is how many lines of scrollback are painted (0: History).
	History int
	// Theme, when set, is the user's terminal colors, given to Rex while
	// the attach holds the block. Rex answers programs' color queries
	// (OSC 10, 11 and 4, and the light or dark scheme) from it at once, on
	// the program's machine, as it answers DA1: a program such as bat,
	// which stops waiting at DA1's answer, gets them from no round trip to
	// the user's terminal.
	Theme *Theme
	// Retheme, when set, sends new colors whenever the user's terminal
	// changes them (the app switching light and dark): Rex gets them at
	// once while the attach holds the block, and when it takes it back.
	Retheme <-chan *Theme

	// Own, when set, says whether the attach holds the block: true takes
	// it (and sets its size again), false lets it go while output and
	// input go on. Holding the block is what tells agentyard a person is
	// at the pane, so a GUI that keeps terminals alive while they're off
	// screen lets go of those (inbound: auto unless active). It starts
	// held, unless Unheld.
	Own    <-chan bool
	Unheld bool

	In      io.Reader                          // the user's keys (a terminal in raw mode)
	Out     io.Writer                          // the user's terminal
	Size    func() (cols, rows int, err error) // the user's terminal size
	Resized <-chan struct{}                    // a value whenever Size changes (SIGWINCH)
	// CellSize is a character cell's size in pixels, or 0, 0 when it's
	// unknown. Sent with each resize, so Rex can answer programs that ask
	// for the window's pixel size (CSI 14 t, 16 t: image programs).
	CellSize func() (w, h int)
	// Typed, when set, sees what's typed into the block, the detach and
	// prefix keys taken out (a Typing reports it to the daemon).
	Typed func(b []byte)
	// Unsent, when set, gets what was typed and Rex hadn't confirmed when the
	// attach ended, in order: the connection was gone, or the attach is being
	// closed. The first of it may have arrived. It may be called a moment
	// after Attach has returned, from another goroutine.
	Unsent func(b []byte)

	// Snapshot and Resize are for a terminal on Ghostty's own library
	// (desktop/term). Both are called in order with what Out is written,
	// from the goroutine that writes it.
	//
	// Snapshot takes the Ghostty snapshot the stream begins with, the first
	// time and whenever the stream starts over: the whole terminal, with
	// its scrollback, modes and images, in place of what the terminal
	// showed. It reports whether the program is on the alternate screen.
	// On an error the screen is painted as VT instead, as without Snapshot.
	Snapshot func(snap []byte) (alt bool, err error)
	// Resize says the block's grid took a size: what's written next was
	// laid out at it.
	Resize func(cols, rows int)
	// Keep leaves Out as it is when the attach ends, its modes and its
	// alternate screen too, for a caller that attaches again: what shows
	// stays until the next first screen.
	Keep bool
}

// Theme is a terminal's default colors, as hex #RRGGBB.
type Theme struct {
	Background, Foreground, Cursor string
	Scheme                         string   // "dark" or "light" ("": from the background)
	Palette                        []string // index=#RRGGBB, such as 1=#f2777a
}

// Result is how an attach ended.
type Result struct {
	Detached bool   // the user pressed the detach key
	Reason   string // for people: "detached", "the program exited (code 0)", …
	Action   string // the bound action the user chose after the prefix
	Closed   bool   // the program exited or its terminal closed: there's nothing to attach to again
}

// Attach shows the block's terminal in Out and types In into it until the
// user detaches, the block's program exits or the block closes. The caller
// puts the terminal in raw mode first and restores it after.
func Attach(ctx context.Context, o Options) (Result, error) {
	if o.NoDetach {
		o.Detach = DetachKey{}
	} else if o.Detach.Name == "" {
		o.Detach, _ = ParseDetachKey(`ctrl-\`)
	}
	ep, err := parseAddr(o.Addr)
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ct, err := dialControl(ctx, ep, ClientName, o.Version)
	if err != nil {
		return Result{}, err
	}
	defer ct.close()
	sid, bid, err := resolve(ctx, ct, o)
	if err != nil {
		return Result{}, err
	}
	a := &attacher{o: o, ep: ep, ct: ct, sid: sid, bid: bid, held: !o.ReadOnly && !o.Unheld}
	if a.held {
		if err := ct.call(ctx, "session.own_block", map[string]any{"session_id": sid, "block_ids": []string{bid}, "mode": "take"}, nil); err != nil {
			return Result{}, err
		}
	}
	if !o.ReadOnly {
		defer func() {
			c, stop := context.WithTimeout(context.Background(), 2*time.Second)
			ct.call(c, "session.disown_block", map[string]any{"session_id": sid, "block_ids": []string{bid}}, nil)
			stop()
		}()
	}
	if a.held {
		a.resize(ctx)
		a.theme(ctx)
	}
	if err := a.open(ctx, true); err != nil {
		return Result{}, err
	}
	defer func() { a.s.close() }()
	defer a.restore()
	if testHookPainted != nil {
		testHookPainted(a)
	}
	defer a.unsent()
	return a.run(ctx)
}

// replaceLead clears Out for a repaint that replaces it: the normal
// screen and its scrollback, which the repaint has again, or for a block
// on the alternate screen (sent without its history) only that screen.
func (a *attacher) replaceLead() string {
	if a.modes.alt {
		return "\x1b[?1049h\x1b[H\x1b[2J"
	}
	return "\x1b[?1049l\x1b[H\x1b[2J\x1b[3J"
}

// testHookPainted runs once the first screen is painted (tests only).
var testHookPainted func(a *attacher)

// resolve finds the session, attaches the control connection to it (data
// connections need that) and picks the block.
func resolve(ctx context.Context, ct *control, o Options) (sid, bid string, err error) {
	sid = o.SessionID
	if sid == "" {
		if sid, err = findSession(ctx, ct, o.Session); err != nil {
			return "", "", err
		}
	}
	var view json.RawMessage
	if err := ct.call(ctx, "session.attach", map[string]any{"session_id": sid}, &view); err != nil {
		return "", "", err
	}
	if o.Block != "" {
		return sid, o.Block, nil
	}
	bid, err = pickBlock(view, o.Window)
	return sid, bid, err
}

// pickBlock is the focused block of the window labelled w, or of the
// active window when w is "". It reads session.view's shape, at the top
// level or under "view".
func pickBlock(view json.RawMessage, w string) (string, error) {
	type win struct {
		ID      string `json:"window_id"`
		Label   string `json:"label"`
		Focused string `json:"focused_block_id"`
	}
	type sv struct {
		Active  string `json:"active_window_id"`
		Windows []win  `json:"windows"`
	}
	var top struct {
		sv
		View *sv `json:"view"`
	}
	if err := json.Unmarshal(view, &top); err != nil {
		return "", fmt.Errorf("reading the session view: %w", err)
	}
	v := top.sv
	if top.View != nil {
		v = *top.View
	}
	var labels []string
	for _, x := range v.Windows {
		if (w == "" && x.ID == v.Active) || (w != "" && (x.Label == w || x.ID == w)) {
			if x.Focused == "" {
				return "", GoneError(fmt.Sprintf("window %q has no focused block", x.Label))
			}
			return x.Focused, nil
		}
		labels = append(labels, x.Label)
	}
	if w == "" {
		return "", GoneError("the session has no active window")
	}
	return "", GoneError(fmt.Sprintf("the session has no window %q (it has %v)", w, labels))
}

// GoneError says that Rex has no such session or window (now).
type GoneError string

func (e GoneError) Error() string { return string(e) }

type attacher struct {
	o        Options
	ep       endpoint
	ct       *control
	sid, bid string
	held     bool // the attach holds the block (Own)
	s        *stream
	f        *msgFilter
	// media keeps image commands that name a file from Out: the user's
	// terminal would open it on this machine, whoever's output it is (a
	// remote host's, or that of a Rex server inside a VM). Rex sends a
	// file's image on as data, so none is lost.
	media       ttyfilter.Filter
	modes       screenModes
	mu          sync.Mutex // Out
	painted     bool
	restored    bool
	titlePushed bool
	resumes     int          // dropped streams resumed (tests)
	reopens     int          // streams started over and repainted (tests)
	sent        func([]byte) // tests: what would be typed into the block
	typing      sync.Mutex   // flying, over
	flying      []byte       // typed, and not confirmed yet
	over        bool         // the attach has ended
}

func (a *attacher) write(b []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.restored {
		a.o.Out.Write(b)
	}
}

func (a *attacher) resize(ctx context.Context) {
	if a.o.ReadOnly || a.o.Size == nil {
		return
	}
	if w, h, err := a.o.Size(); err == nil && w > 0 && h > 0 {
		args := map[string]int{"columns": w, "rows": h}
		if a.o.CellSize != nil {
			if cw, ch := a.o.CellSize(); cw > 0 && ch > 0 {
				args["cell_width_px"], args["cell_height_px"] = cw, ch
			}
		}
		a.ct.blockCall(ctx, "com.superlogical.terminal.resize", a.sid, a.bid, args, nil)
	}
}

// theme gives Rex the user's colors (Options.Theme). As with resize, Rex
// uses them while this attach holds the block. A Rex without set_theme
// is left be: programs' color queries then go unanswered, as before.
func (a *attacher) theme(ctx context.Context) {
	th := a.o.Theme
	if a.o.ReadOnly || th == nil {
		return
	}
	a.ct.blockCall(ctx, "com.superlogical.terminal.set_theme", a.sid, a.bid, map[string]any{
		"background": th.Background, "foreground": th.Foreground, "cursor": th.Cursor, "scheme": th.Scheme, "palette": th.Palette,
	}, nil)
}

// open starts a fresh stream: a ticket and a HELLO, the Ghostty snapshot
// skipped (it's for Ghostty-based clients), then the screen and the end of
// its scrollback painted from terminal.format (screenVT), which kitty and
// any VT terminal can play.
func (a *attacher) open(ctx context.Context, first bool) error {
	if a.s != nil {
		a.s.close()
	}
	s, err := openStream(ctx, a.ep, a.ct, a.sid, a.bid)
	if err != nil {
		return err
	}
	a.s = s
	a.f = newMsgFilter(s.nonce)
	sctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	var pre, snap, held []byte
	var size json.RawMessage
	for {
		b, err := s.read(sctx)
		if err != nil {
			return fmt.Errorf("reading the terminal snapshot: %w", err)
		}
		pre = append(pre, b...)
		var ok bool
		if snap, size, held, ok = splitSnapshot(pre, s.nonce); ok {
			break
		}
	}
	a.resizedTo(size)
	if a.o.Snapshot != nil {
		if alt, err := a.o.Snapshot(snap); err == nil {
			a.modes = screenModes{alt: alt}
			a.media = ttyfilter.Filter{}
			if !first {
				a.reopens++
			}
			a.painted = true
			a.emit(held)
			return nil
		}
	}
	hist := a.o.History
	if hist <= 0 {
		hist = History
	}
	rows := 0
	if a.o.Size != nil {
		if _, h, err := a.o.Size(); err == nil {
			rows = h
		}
	}
	screen, err := screenVT(ctx, blockVT(a.ct, a.sid, a.bid), hist+rows)
	if err != nil {
		return err
	}
	a.modes = screenModes{}
	a.modes.see([]byte(screen))
	var lead string
	if first {
		if a.o.Title != "" {
			lead = "\x1b[22;0t\x1b]2;" + a.o.Title + "\x07" // push the title, set ours
			a.titlePushed = true
		}
		if a.o.Replace {
			lead += a.replaceLead()
		} else if a.o.Clear {
			lead += "\x1b[2J"
		} else if a.o.Size != nil { // scroll the screen into the scrollback, not erase it
			if _, h, err := a.o.Size(); err == nil && h > 0 {
				lead += fmt.Sprintf("\x1b[%d;1H", h) + string(repeat('\n', h))
			}
		}
		lead += "\x1b[H"
	} else {
		lead = "\x1b[H\x1b[2J" // a repaint after the stream restarted
		if a.o.Replace {
			lead = a.replaceLead()
		}
		a.reopens++
	}
	a.media = ttyfilter.Filter{}
	a.write(a.media.Append([]byte(lead), []byte(screen)))
	a.emit(held)
	a.painted = true
	return nil
}

func repeat(c byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return b
}

// end is why the stream loop stopped.
type end struct {
	res Result
	err error
}

// emit writes the program's bytes and acts on Rex's messages. It returns
// an end when the program exited.
func (a *attacher) emit(b []byte) *end {
	out, msgs := a.f.feed(b)
	a.modes.see(out)
	if a.o.Resize != nil {
		at := 0
		for _, m := range msgs {
			a.write(a.media.Append(nil, out[at:m.at]))
			at = m.at
			a.resizedTo(m.json)
		}
		out = out[at:]
	}
	a.write(a.media.Append(nil, out))
	for _, m := range msgs {
		var mm struct {
			Type     string `json:"type"`
			ExitCode *int   `json:"exit_code"`
		}
		if json.Unmarshal(m.json, &mm) == nil && mm.Type == "child_exited" {
			r := "the program exited"
			if mm.ExitCode != nil {
				r = fmt.Sprintf("the program exited (code %d)", *mm.ExitCode)
			}
			return &end{res: Result{Reason: r, Closed: true}}
		}
	}
	return nil
}

// resizedTo tells Resize of the size a Rex message gives the grid.
func (a *attacher) resizedTo(m json.RawMessage) {
	var r struct {
		Type string `json:"type"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if a.o.Resize != nil && json.Unmarshal(m, &r) == nil && r.Type == "resize" && r.Cols > 0 && r.Rows > 0 {
		a.o.Resize(r.Cols, r.Rows)
	}
}

// eventLoop waits for the block to close.
func (a *attacher) eventLoop(ctx context.Context) end {
	for {
		select {
		case ev := <-a.ct.events:
			if ev.Name == "block_closed" && blockClosed(ev.Raw, a.bid) {
				return end{res: Result{Reason: "the terminal closed", Closed: true}}
			}
		case <-a.ct.done:
			return end{err: errors.New("lost the connection to Rex")}
		case <-ctx.Done():
			return end{Result{Reason: "interrupted"}, ctx.Err()}
		}
	}
}

func (a *attacher) run(ctx context.Context) (Result, error) {
	done := make(chan end, 4)
	loop := func(fn func(context.Context) end) {
		go func() {
			var e end
			if err := crash.Do(func() error { e = fn(ctx); return nil }); err != nil {
				e = end{err: err}
			}
			done <- e
		}()
	}
	loop(a.streamLoop)
	loop(a.inputLoop)
	loop(a.eventLoop)
	for {
		select {
		case <-a.o.Resized:
			a.resize(ctx)
		case own := <-a.o.Own:
			a.held = own
			a.own(ctx, own)
		case th := <-a.o.Retheme:
			a.o.Theme = th
			if a.held {
				a.theme(ctx)
			}
		case e := <-done:
			return e.res, e.err
		case <-ctx.Done():
			return Result{Reason: "interrupted"}, ctx.Err()
		}
	}
}

// own takes the block or lets it go (Options.Own). A failure is left be:
// the next change tries again, and the attach goes on either way.
func (a *attacher) own(ctx context.Context, own bool) {
	if a.o.ReadOnly {
		return
	}
	if own {
		a.ct.call(ctx, "session.own_block", map[string]any{"session_id": a.sid, "block_ids": []string{a.bid}, "mode": "take"}, nil)
		a.resize(ctx)
		a.theme(ctx)
		return
	}
	a.ct.call(ctx, "session.disown_block", map[string]any{"session_id": a.sid, "block_ids": []string{a.bid}}, nil)
}

func blockClosed(raw json.RawMessage, bid string) bool {
	var e struct {
		Payload struct {
			BlockID string `json:"block_id"`
		} `json:"payload"`
	}
	return json.Unmarshal(raw, &e) == nil && e.Payload.BlockID == bid
}

// streamLoop copies the stream to Out. A connection that drops is resumed
// from the first byte not yet shown; one Rex asks to restart is reopened
// and repainted.
func (a *attacher) streamLoop(ctx context.Context) end {
	for {
		b, err := a.s.read(ctx)
		if err == nil {
			if e := a.emit(b); e != nil {
				return *e
			}
			continue
		}
		if ctx.Err() != nil {
			return end{res: Result{Reason: "interrupted"}}
		}
		code, reason := closeStatus(err)
		switch code {
		case 1000:
			return end{res: Result{Reason: "the terminal stream ended"}}
		case blockClosedStatus:
			return end{res: Result{Reason: "the terminal closed", Closed: true}}
		case 1013: // more output piled up than Rex could keep: start over
			if err := a.open(ctx, false); err != nil {
				return end{err: err}
			}
			continue
		case 1001:
			if reason == "data provider canceled" {
				return end{res: Result{Reason: "Rex stopped the stream (is the server shutting down?)"}}
			}
		}
		if err := a.reconnect(ctx); err != nil {
			return end{err: err}
		}
	}
}

// reconnect resumes a dropped stream, retrying for as long as Rex keeps
// it; if Rex refuses the resume, it starts a new stream and repaints.
func (a *attacher) reconnect(ctx context.Context) error {
	deadline := time.Now().Add(max(a.s.keep, 5*time.Second))
	wait := 100 * time.Millisecond
	for {
		err := a.s.resume(ctx)
		if err == nil {
			a.resumes++
			return nil
		}
		if _, ok := errors.AsType[RejectError](err); ok {
			return a.open(ctx, false)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("lost the terminal stream: %w", err)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		wait = min(wait*2, 2*time.Second)
	}
}

// inputLoop types In into the block until the detach key, or a bound
// key after the prefix.
func (a *attacher) inputLoop(ctx context.Context) end {
	buf := make([]byte, 32<<10)
	var carry []byte
	pending := false // the prefix was pressed: the next key is ours
	var prefixRaw []byte
	for {
		n, err := a.o.In.Read(buf)
		if n > 0 {
			b := append(carry, buf[:n]...)
			carry = nil
			for len(b) > 0 {
				if pending {
					k, used := decodeKey(b)
					if used == 0 {
						carry = append([]byte(nil), b...)
						break
					}
					b = b[used:]
					if k.release {
						continue // a key release (kitty): still waiting for a press
					}
					pending = false
					a.setTitle(a.o.Title)
					switch {
					case a.o.Detach.is(k.name):
						return end{res: Result{Detached: true, Reason: "detached"}}
					case a.o.Prefix.is(k.name):
						if err := a.send(ctx, prefixRaw); err != nil {
							return end{err: err}
						}
					case a.o.Bind[k.name] != "":
						return end{res: Result{Reason: a.o.Bind[k.name], Action: a.o.Bind[k.name]}}
					}
					continue
				}
				di := -1
				if a.o.Detach.Name != "" {
					di, _ = a.o.Detach.match(b)
				}
				pi, pn := -1, 0
				if a.o.Prefix.Name != "" {
					pi, pn = a.o.Prefix.match(b)
				}
				switch {
				case di >= 0 && (pi < 0 || di < pi):
					if err := a.send(ctx, b[:di]); err != nil {
						return end{err: err}
					}
					return end{res: Result{Detached: true, Reason: "detached"}}
				case pi >= 0:
					if err := a.send(ctx, b[:pi]); err != nil {
						return end{err: err}
					}
					prefixRaw = append([]byte(nil), b[pi:pi+pn]...)
					b = b[pi+pn:]
					pending = true
					a.setTitle(a.o.PrefixTitle)
					continue
				}
				whole, tail := splitUTF8(b)
				carry = append([]byte(nil), tail...)
				if err := a.send(ctx, whole); err != nil {
					return end{err: err}
				}
				b = nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return end{res: Result{Detached: true, Reason: "input closed"}}
			}
			return end{err: err}
		}
	}
}

// setTitle changes the terminal's title while attached (not at all when
// attach was given none).
func (a *attacher) setTitle(t string) {
	if a.o.Title == "" || t == "" {
		return
	}
	a.write([]byte("\x1b]2;" + t + "\x07"))
}

func (a *attacher) send(ctx context.Context, b []byte) error {
	if len(b) == 0 || a.o.ReadOnly {
		return nil
	}
	if a.o.Typed != nil {
		a.o.Typed(b)
	}
	if a.sent != nil {
		a.sent(b)
		return nil
	}
	a.typing.Lock()
	over := a.over
	if !over {
		a.flying = append([]byte(nil), b...)
	}
	a.typing.Unlock()
	if over {
		if a.o.Unsent != nil {
			a.o.Unsent(b)
		}
		return errors.New("the attach has ended")
	}
	err := a.ct.blockCall(ctx, "com.superlogical.terminal.write", a.sid, a.bid, map[string]string{"data": string(b)}, nil)
	if err == nil {
		a.typing.Lock()
		a.flying = nil
		a.typing.Unlock()
	}
	return err
}

// unsent hands over what was typed and not confirmed (Options.Unsent), and
// has send do so from here on.
func (a *attacher) unsent() {
	a.typing.Lock()
	b := a.flying
	a.flying, a.over = nil, true
	a.typing.Unlock()
	if len(b) > 0 && a.o.Unsent != nil {
		a.o.Unsent(b)
	}
}

// restore leaves the user's terminal as attach found it: modes off, the
// alternate screen left if the program was in it, the title popped.
func (a *attacher) restore() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.restored || !a.painted || a.o.Keep {
		a.restored = true
		return
	}
	a.restored = true
	s := ResetModes
	if a.modes.alt {
		s += "\x1b[?1049l"
	}
	if a.titlePushed {
		s += "\x1b[23;0t"
	}
	a.o.Out.Write([]byte(s + "\r\n"))
}
